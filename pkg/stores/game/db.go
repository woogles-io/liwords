package game

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog/log"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores/common"
	"github.com/woogles-io/liwords/pkg/stores/models"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	pkguser "github.com/woogles-io/liwords/pkg/user"
	gs "github.com/woogles-io/liwords/rpc/api/proto/game_service"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

const (
	MaxRecentGames = 1000
)

// HistoryFetcher reads a game history from an external store (e.g. S3).
// Satisfied by *HistoryArchiver; nil-safe callers check before use.
type HistoryFetcher interface {
	Fetch(ctx context.Context, s3Key string) (*macondopb.GameHistory, error)
}

// DBStore is a postgres-backed store for games.
type DBStore struct {
	cfg     *config.Config
	dbPool  *pgxpool.Pool
	queries *models.Queries

	// Bounds how many game locks this process holds at once; see
	// lockSemaphore. Lazily built so a DBStore assembled without the
	// constructor is still bounded rather than unbounded.
	lockSlotsOnce sync.Once
	lockSlots     chan struct{}

	userStore pkguser.Store

	// This reference is here so we can copy it to every game we pull
	// from the database.
	// All game events go down the same channel.
	gameEventChan chan<- *entity.EventWrapper

	// timerModuleCreator creates timer modules for games loaded from the database
	timerModuleCreator TimerModuleCreator

	// historyFetcher reads archived game histories from S3.
	// keepTurnsForStats is set when the stats export runs (pkg/statsexport):
	// archival then leaves a finished game's turn rows for the export to read
	// and delete. See SetKeepTurnsForStats.
	keepTurnsForStats bool

	// Set via SetHistoryFetcher after construction (needs the S3 client from main).
	// Nil when running without S3 (tests, local dev without a bucket).
	historyFetcher HistoryFetcher
}

// ErrAnnotatedGame is returned by Get for annotated games, which are stored as
// GameDocuments and must be loaded via GetDocument instead.
var ErrAnnotatedGame = errors.New("annotated game should be accessed via GetDocument, not Get")

// SetKeepTurnsForStats says the stats export runs: a finished game's turn
// rows are then its stats' source, so archival leaves them, and the export
// deletes them once the game is archived and read (DeleteReadArchivedTurns).
// Without it archival deletes them, as it always did.
func (s *DBStore) SetKeepTurnsForStats(keep bool) {
	s.keepTurnsForStats = keep
}

// SetHistoryFetcher wires the S3-backed history reader into the store.
// Call once after NewDBStore, before any requests are served.
func (s *DBStore) SetHistoryFetcher(f HistoryFetcher) {
	s.historyFetcher = f
}

// NewDBStore creates a new DB store for games.
func NewDBStore(config *config.Config, userStore pkguser.Store, dbPool *pgxpool.Pool) (*DBStore, error) {
	return &DBStore{
		cfg:       config,
		dbPool:    dbPool,
		userStore: userStore,
		queries:   models.New(dbPool),
		// Default timer module creator
		timerModuleCreator: func() entity.Nower {
			return &entity.GameTimer{}
		},
	}, nil
}

// SetGameEventChan sets the game event channel to the passed in channel.
func (s *DBStore) SetGameEventChan(c chan<- *entity.EventWrapper) {
	s.gameEventChan = c
}

// GameEventChan returns the game event channel for all games.
func (s *DBStore) GameEventChan() chan<- *entity.EventWrapper {
	return s.gameEventChan
}

// SetTimerModuleCreator sets the function used to create timer modules for games.
func (s *DBStore) SetTimerModuleCreator(creator TimerModuleCreator) {
	s.timerModuleCreator = creator
}

// Get creates an instantiated entity.Game from the database.
// This function should almost never be called during a live game.
// The db store should be wrapped with a cache.
// Only API nodes that have this game in its cache should respond to requests.
// XXX: The above comment is obsolete and we will likely redo the way we do caches in the future.
func (s *DBStore) Get(ctx context.Context, id string) (*entity.Game, error) {
	tracer := otel.Tracer("game-store")
	ctx, span := tracer.Start(ctx, "game.Get",
		trace.WithAttributes(
			attribute.String("game.id", id),
		),
	)
	defer span.End()

	// One statement for the games row and, when anything needs it, the event
	// log with it. Two queries would be two snapshots on two connections, and a
	// load landing mid-move would read the row from before the move and the
	// turns from after it. See the comment on GetGameWithTurns.
	//
	// A live game's position is rebuilt from its turn rows, so they always
	// come with the row. A finished game has none: they are deleted when it is
	// archived.
	withTurns := true
	row, err := s.queries.GetGameWithTurns(ctx, models.GetGameWithTurnsParams{
		WithTurns: withTurns,
		Uuid:      common.ToPGTypeText(id),
	})
	g := gameFromRow(row)
	if err != nil {
		span.RecordError(err)
		log.Err(err).Str("gid", id).Msg("error-get-game")
		return nil, err
	}

	// A live game's meta events are kept in its ongoing row only; Set stopped
	// writing the games copy. A game without a row -- a finished one -- keeps
	// whatever the games column last held, which nothing reads.
	if row.OngoingMetaEvents != nil {
		var me entity.MetaEventData
		if err := me.Scan(row.OngoingMetaEvents); err != nil {
			span.RecordError(err)
			return nil, fmt.Errorf("game %s: ongoing meta events: %w", id, err)
		}
		g.MetaEvents = me
	}

	// Convert to an entity.Game
	gamereq := &g.GameRequest

	// Timers written before they carried the increment get it from the request,
	// so everything below can read g.Timers.IncrementSeconds; the next save
	// stores it.
	g.Timers.FillIncrement(gamereq.GameRequest)

	entGame := &entity.Game{
		Started:        g.Started.Bool,
		Timers:         g.Timers,
		GameEndReason:  pb.GameEndReason(g.GameEndReason.Int32),
		WinnerIdx:      int(g.WinnerIdx.Int32),
		LoserIdx:       int(g.LoserIdx.Int32),
		ChangeHook:     s.gameEventChan,
		PlayerDBIDs:    [2]uint{uint(g.Player0ID.Int32), uint(g.Player1ID.Int32)},
		Stats:          &g.Stats,
		MetaEvents:     &g.MetaEvents,
		Quickdata:      &g.Quickdata,
		CreatedAt:      g.CreatedAt.Time,
		Type:           pb.GameType(g.Type.Int32),
		DBID:           uint(g.ID),
		TournamentData: &g.TournamentData,
		GameReq:        gamereq,
	}
	if s.timerModuleCreator != nil {
		entGame.SetTimerModule(s.timerModuleCreator())
		log.Info().Int64("Now", entGame.TimerModule().Now()).Msg("set timer module from creator")
	} else {
		// Fallback to default if creator is nil
		entGame.SetTimerModule(&entity.GameTimer{})
	}

	// Populate league-related fields if they exist
	if g.LeagueID.Valid {
		leagueID := uuid.UUID(g.LeagueID.Bytes)
		entGame.LeagueID = &leagueID
	}
	if g.SeasonID.Valid {
		seasonID := uuid.UUID(g.SeasonID.Bytes)
		entGame.SeasonID = &seasonID
	}
	if g.LeagueDivisionID.Valid {
		divisionID := uuid.UUID(g.LeagueDivisionID.Bytes)
		entGame.LeagueDivisionID = &divisionID
	}

	// Check if this is an annotated game first - they should not use this code path
	// Annotated games are stored as GameDocuments and should be accessed via GetDocument
	if entGame.Type == pb.GameType_ANNOTATED {
		return nil, fmt.Errorf("%w: %s", ErrAnnotatedGame, id)
	}

	// Load history: S3 for finished games → turns for active games → bytea fallback.
	var hist *macondopb.GameHistory
	loadSource := "bytea"
	s3Key := g.HistoryS3Key.String
	if s3Key != "" && s3Key != "0" && g.HistoryS3Key.Valid && s.historyFetcher != nil {
		hist, err = s.historyFetcher.Fetch(ctx, s3Key)
		if err != nil {
			log.Warn().Err(err).Str("gid", id).Str("s3key", s3Key).
				Msg("s3-fetch-failed, falling back to bytea")
			hist = nil
		} else {
			loadSource = "s3"
			log.Debug().Str("gid", id).Str("s3key", s3Key).Msg("game-loaded-from-s3")
		}
	}

	// Do not re-enable this yet. The race it was disabled for is fixed -- turn
	// rows and the games row now commit together, and a load reads both in one
	// statement -- so the blocker is no longer technical. What is missing is
	// evidence: nothing serves a reconstructed position until -shadow-turns-load
	// has been quiet on production traffic for a sustained period. Inferring a
	// position from an event log without verifying it is what corrupted 944
	// games in May 2026. See docs/mikado/xwordgame_remaining.md.
	//
	// The replacement is xwordbridge.StateFromTurns, not this; it states the
	// ending from game_end_reason rather than letting PlayState default to
	// proto3's zero value, which is what the code below did wrong.
	//
	// if hist == nil &&
	// 	pb.GameEndReason(g.GameEndReason.Int32) == pb.GameEndReason_NONE &&
	// 	len(g.LastKnownRacks) == 2 &&
	// 	(g.LastKnownRacks[0] != "" || g.LastKnownRacks[1] != "") {
	// 	turns, terr := s.queries.GetGameTurns(ctx, id)
	// 	if terr == nil && len(turns) > 0 {
	// 		hist, err = s.buildHistoryFromTurns(ctx, g, turns)
	// 		if err == nil {
	// 			loadSource = "turns"
	// 			log.Debug().Str("gid", id).Int("turns", len(turns)).Msg("game-loaded-from-turns")
	// 		} else {
	// 			log.Warn().Err(err).Str("gid", id).Msg("turns-build-failed, falling back to bytea")
	// 			hist = nil
	// 			err = nil
	// 		}
	// 	}
	// }

	if hist == nil {
		_, unmarshalSpan := tracer.Start(ctx, "game.unmarshal_history",
			trace.WithAttributes(
				attribute.Int("history.size_bytes", len(g.History)),
			),
		)
		hist = &macondopb.GameHistory{}
		err = proto.Unmarshal(g.History, hist)
		unmarshalSpan.End()
	}
	span.SetAttributes(attribute.String("game.load.source", loadSource))

	if err != nil {
		span.RecordError(err)
		return nil, err
	}
	log.Debug().Interface("hist", hist).Msg("hist-unmarshal")

	span.SetAttributes(attribute.Int("history.events_count", len(hist.Events)))

	// Check if history has no players. This can indicate a null history, like
	// for an annotated game, which should not be handled by this code path.
	if len(hist.Players) == 0 {
		return nil, fmt.Errorf("game %s has no players", id)
	}

	// What macondo filled in for a history that left it out, when it rebuilt
	// a game from one: an ID (the row's, where macondo made one up) and a
	// slot per player for their rack.
	if hist.Uid == "" {
		hist.Uid = id
	}
	if hist.LastKnownRacks == nil {
		hist.LastKnownRacks = make([]string, len(hist.Players))
	}
	entGame.SetHistory(hist)
	entGame.SetStoredOnTurn(int(g.PlayerOnTurn.Int32))
	if err := s.buildPosition(ctx, g, row.TurnEvents, entGame); err != nil {
		span.RecordError(err)
		log.Err(err).Str("gid", id).Msg("game-position-failed")
		return nil, err
	}
	if entGame.GameEndReason == pb.GameEndReason_NONE {
		shadowLiveHistory(ctx, row, entGame)
	}
	span.SetAttributes(attribute.Bool("game.started", entGame.Started))

	return entGame, nil
}

// GetMetadata gets metadata about the game, but does not actually play the game.
func (s *DBStore) GetMetadata(ctx context.Context, id string) (*pb.GameInfoResponse, error) {
	log.Debug().Str("id", id).Msg("get-metadata-dbstore")
	g, err := s.queries.GetGameMetadata(ctx, common.ToPGTypeText(id))
	if err != nil {
		return nil, err
	}

	mdata := g.Quickdata

	gamereq := &g.GameRequest

	timefmt := safeTimeControlFromGameReq(gamereq, id)

	trdata := g.TournamentData
	tDiv := trdata.Division
	tRound := trdata.Round
	tGameIndex := trdata.GameIndex
	tid := trdata.Id

	winner := int32(-1)
	if g.WinnerIdx.Valid {
		winner = g.WinnerIdx.Int32
	}

	gameEndReason := pb.GameEndReason_NONE
	if g.GameEndReason.Valid {
		gameEndReason = pb.GameEndReason(g.GameEndReason.Int32)
	}

	gameType := pb.GameType_NATIVE
	if g.Type.Valid {
		gameType = pb.GameType(g.Type.Int32)
	}

	info := &pb.GameInfoResponse{
		Players:             mdata.PlayerInfo,
		GameEndReason:       gameEndReason,
		Scores:              mdata.FinalScores,
		Winner:              winner,
		TimeControlName:     string(timefmt),
		CreatedAt:           timestamppb.New(g.CreatedAt.Time),
		LastUpdate:          timestamppb.New(g.UpdatedAt.Time),
		GameId:              g.Uuid.String,
		TournamentId:        tid,
		GameRequest:         gamereq.GameRequest,
		TournamentDivision:  tDiv,
		TournamentRound:     int32(tRound),
		TournamentGameIndex: int32(tGameIndex),
		Type:                gameType,
		TimeStarted:         g.Timers.TimeStarted,
	}

	// Populate league fields if present
	if g.LeagueID.Valid {
		leagueUUID := uuid.UUID(g.LeagueID.Bytes)
		info.LeagueId = leagueUUID.String()

		// Fetch league slug from database
		league, err := s.queries.GetLeagueByUUID(ctx, leagueUUID)
		if err == nil {
			info.LeagueSlug = league.Slug
		} else {
			log.Warn().Err(err).Str("league_id", leagueUUID.String()).Msg("failed to fetch league slug")
		}
	}

	return info, nil
}

// GetLatestRematchGame returns the id of the most recent finished game in a
// rematch streak, or "" if there is none. Unlike GetRematchStreak it reads one
// row, which matters for long streaks: StartGame calls it with the game lock
// held.
func (s *DBStore) GetLatestRematchGame(ctx context.Context, originalRequestId string) (string, error) {
	id, err := s.queries.GetLatestRematchGame(ctx, originalRequestId)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func (s *DBStore) GetRematchStreak(ctx context.Context, originalRequestId string) (*gs.StreakInfoResponse, error) {
	rows, err := s.queries.GetRematchStreak(ctx, originalRequestId)
	if err != nil {
		return nil, err
	}

	resp := &gs.StreakInfoResponse{
		Streak: make([]*gs.StreakInfoResponse_SingleGameInfo, 0, len(rows)/2),
	}

	// Rows come two per game, newest game first. The players are taken from
	// the newest game and sorted by username descending; each game's winner
	// is an index into that order, or -1 for a tie.
	for i := 0; i < len(rows); {
		j := i
		for j < len(rows) && rows[j].GameUuid == rows[i].GameUuid {
			j++
		}
		game := rows[i:j]
		i = j

		if resp.PlayersInfo == nil {
			for _, r := range game {
				resp.PlayersInfo = append(resp.PlayersInfo, &gs.StreakInfoResponse_PlayerInfo{
					Nickname: r.Username,
					Uuid:     r.UserUuid,
				})
			}
			sort.Slice(resp.PlayersInfo, func(a, b int) bool {
				return resp.PlayersInfo[a].Nickname > resp.PlayersInfo[b].Nickname
			})
		}

		winner := int32(-1)
		for _, r := range game {
			if !r.Won.Valid || !r.Won.Bool {
				continue
			}
			for idx, p := range resp.PlayersInfo {
				if p.Uuid == r.UserUuid {
					winner = int32(idx)
				}
			}
		}

		resp.Streak = append(resp.Streak, &gs.StreakInfoResponse_SingleGameInfo{
			GameId: game[0].GameUuid,
			Winner: winner,
		})
	}

	return resp, nil
}

func (s *DBStore) GetRecentGames(ctx context.Context, username string, numGames int, offset int) (*pb.GameInfoResponses, error) {
	if numGames > MaxRecentGames {
		return nil, errors.New("too many games")
	}

	tx, err := s.dbPool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	qtx := s.queries.WithTx(tx)

	userID, err := qtx.GetUserId(ctx, username)
	if err != nil {
		return nil, err
	}

	games, err := qtx.GetRecentGamesByUserId(ctx, models.GetRecentGamesByUserIdParams{
		UserID:      userID,
		NumGames:    int32(numGames),
		OffsetGames: int32(offset),
	})
	if err != nil {
		return nil, err
	}

	return recentGameInfos(games), nil
}

// recentGameInfos turns rows of the recent-games queries into responses.
func recentGameInfos(games []models.GetRecentGamesByUserIdRow) *pb.GameInfoResponses {
	responses := []*pb.GameInfoResponse{}
	for _, g := range games {
		// Convert directly from GetRecentGamesRow
		mdata := g.Quickdata

		gamereq := &g.GameRequest

		timefmt := safeTimeControlFromGameReq(gamereq, g.Uuid.String)

		trdata := g.TournamentData
		tDiv := trdata.Division
		tRound := trdata.Round
		tGameIndex := trdata.GameIndex
		tid := trdata.Id

		winner := int32(-1)
		if g.WinnerIdx.Valid {
			winner = g.WinnerIdx.Int32
		}

		endReason := pb.GameEndReason_NONE
		if g.GameEndReason.Valid {
			endReason = pb.GameEndReason(g.GameEndReason.Int32)
		}

		gType := pb.GameType_NATIVE
		if g.Type.Valid {
			gType = pb.GameType(g.Type.Int32)
		}

		info := &pb.GameInfoResponse{
			Players:             mdata.PlayerInfo,
			GameEndReason:       endReason,
			Scores:              mdata.FinalScores,
			Winner:              winner,
			TimeControlName:     string(timefmt),
			CreatedAt:           timestamppb.New(g.CreatedAt.Time),
			LastUpdate:          timestamppb.New(g.UpdatedAt.Time),
			GameId:              g.Uuid.String,
			TournamentId:        tid,
			GameRequest:         gamereq.GameRequest,
			TournamentDivision:  tDiv,
			TournamentRound:     int32(tRound),
			TournamentGameIndex: int32(tGameIndex),
			Type:                gType,
			// Empty unless the game's tournament still exists.
			TournamentName: g.TournamentName,
			TournamentSlug: g.TournamentSlug,
		}

		// Populate league fields if present
		if g.LeagueID.Valid {
			leagueUUID := uuid.UUID(g.LeagueID.Bytes)
			info.LeagueId = leagueUUID.String()
			info.LeagueSlug = g.LeagueSlug
			info.LeagueName = g.LeagueName
		}

		responses = append(responses, info)
	}

	return &pb.GameInfoResponses{GameInfo: responses}
}

// GetRecentGamesPage is GetRecentGames paged by position: each page is a
// short walk of the (player_id, updated_at) index from its starting point,
// however far back it is. Games come newest first either way.
func (s *DBStore) GetRecentGamesPage(ctx context.Context, username string, numGames int, page entity.RecentGamesPage) (*pb.GameInfoResponses, error) {
	if numGames > MaxRecentGames {
		return nil, errors.New("too many games")
	}

	tx, err := s.dbPool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	qtx := s.queries.WithTx(tx)

	userID, err := qtx.GetUserId(ctx, username)
	if err != nil {
		return nil, err
	}

	// A game's place in the history is its game_players updated_at with its
	// id as the tiebreak; the client only names the game.
	place := func(gameID string) (pgtype.Timestamptz, error) {
		return qtx.GetGamePlayerUpdatedAt(ctx, models.GetGamePlayerUpdatedAtParams{
			GameUuid: gameID,
			UserID:   userID,
		})
	}

	var rows []models.GetRecentGamesByUserIdRow
	switch {
	case page.AfterGameID != "" || !page.After.IsZero():
		at := pgtype.Timestamptz{Time: page.After, Valid: true}
		if page.AfterGameID != "" {
			if at, err = place(page.AfterGameID); err != nil {
				return nil, err
			}
		}
		newer, err := qtx.GetRecentGamesAfter(ctx, models.GetRecentGamesAfterParams{
			UserID:    userID,
			AfterTime: at,
			AfterUuid: page.AfterGameID,
			NumGames:  int32(numGames),
		})
		if err != nil {
			return nil, err
		}
		for i := len(newer) - 1; i >= 0; i-- {
			rows = append(rows, models.GetRecentGamesByUserIdRow(newer[i]))
		}
	default:
		at := pgtype.Timestamptz{Time: page.Before, Valid: true}
		id := ""
		if page.BeforeGameID != "" {
			if at, err = place(page.BeforeGameID); err != nil {
				return nil, err
			}
			id = page.BeforeGameID
		}
		older, err := qtx.GetRecentGamesBefore(ctx, models.GetRecentGamesBeforeParams{
			UserID:     userID,
			BeforeTime: at,
			BeforeUuid: id,
			NumGames:   int32(numGames),
		})
		if err != nil {
			return nil, err
		}
		for _, r := range older {
			rows = append(rows, models.GetRecentGamesByUserIdRow(r))
		}
	}
	return recentGameInfos(rows), nil
}

func (s *DBStore) GetRecentTourneyGames(ctx context.Context, tourneyID string, numGames int, offset int) (*pb.GameInfoResponses, error) {
	if numGames > MaxRecentGames {
		return nil, errors.New("too many games")
	}

	games, err := s.queries.GetRecentTourneyGames(ctx, models.GetRecentTourneyGamesParams{
		TourneyID:   tourneyID,
		NumGames:    int32(numGames),
		OffsetGames: int32(offset),
	})
	if err != nil {
		return nil, err
	}

	responses := []*pb.GameInfoResponse{}
	for _, g := range games {
		// Convert directly from GetRecentTourneyGamesRow
		mdata := g.Quickdata

		gamereq := &g.GameRequest

		timefmt := safeTimeControlFromGameReq(gamereq, g.Uuid.String)

		trdata := g.TournamentData
		tDiv := trdata.Division
		tRound := trdata.Round
		tGameIndex := trdata.GameIndex
		tid := trdata.Id

		winner := int32(-1)
		if g.WinnerIdx.Valid {
			winner = g.WinnerIdx.Int32
		}

		endReason := pb.GameEndReason_NONE
		if g.GameEndReason.Valid {
			endReason = pb.GameEndReason(g.GameEndReason.Int32)
		}

		gType := pb.GameType_NATIVE
		if g.Type.Valid {
			gType = pb.GameType(g.Type.Int32)
		}

		info := &pb.GameInfoResponse{
			Players:             mdata.PlayerInfo,
			GameEndReason:       endReason,
			Scores:              mdata.FinalScores,
			Winner:              winner,
			TimeControlName:     string(timefmt),
			CreatedAt:           timestamppb.New(g.CreatedAt.Time),
			LastUpdate:          timestamppb.New(g.UpdatedAt.Time),
			GameId:              g.Uuid.String,
			TournamentId:        tid,
			GameRequest:         gamereq.GameRequest,
			TournamentDivision:  tDiv,
			TournamentRound:     int32(tRound),
			TournamentGameIndex: int32(tGameIndex),
			Type:                gType,
		}
		responses = append(responses, info)
	}

	return &pb.GameInfoResponses{GameInfo: responses}, nil
}

func (s *DBStore) GetRecentCorrespondenceGames(ctx context.Context, username string, numGames int) (*pb.GameInfoResponses, error) {
	if numGames > MaxRecentGames {
		return nil, errors.New("too many games")
	}

	tx, err := s.dbPool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	qtx := s.queries.WithTx(tx)

	userID, err := qtx.GetUserId(ctx, username)
	if err != nil {
		return nil, err
	}

	games, err := qtx.GetRecentCorrespondenceGamesByUserId(ctx, models.GetRecentCorrespondenceGamesByUserIdParams{
		UserID:   userID,
		NumGames: int32(numGames),
	})
	if err != nil {
		return nil, err
	}

	responses := []*pb.GameInfoResponse{}
	for _, g := range games {
		// Convert directly from GetRecentCorrespondenceGamesRow
		mdata := g.Quickdata

		gamereq := &g.GameRequest

		timefmt := safeTimeControlFromGameReq(gamereq, g.Uuid.String)

		trdata := g.TournamentData
		tDiv := trdata.Division
		tRound := trdata.Round
		tGameIndex := trdata.GameIndex
		tid := trdata.Id

		winner := int32(-1)
		if g.WinnerIdx.Valid {
			winner = g.WinnerIdx.Int32
		}

		endReason := pb.GameEndReason_NONE
		if g.GameEndReason.Valid {
			endReason = pb.GameEndReason(g.GameEndReason.Int32)
		}

		gType := pb.GameType_NATIVE
		if g.Type.Valid {
			gType = pb.GameType(g.Type.Int32)
		}

		// Get league info if this is a league game
		leagueID := ""
		leagueSlug := ""
		if g.LeagueID.Valid {
			leagueUUID, err := uuid.FromBytes(g.LeagueID.Bytes[:])
			if err == nil {
				leagueID = leagueUUID.String()
			}
		}
		if g.LeagueSlug.Valid {
			leagueSlug = g.LeagueSlug.String
		}

		info := &pb.GameInfoResponse{
			Players:             mdata.PlayerInfo,
			GameEndReason:       endReason,
			Scores:              mdata.FinalScores,
			Winner:              winner,
			TimeControlName:     string(timefmt),
			CreatedAt:           timestamppb.New(g.CreatedAt.Time),
			LastUpdate:          timestamppb.New(g.UpdatedAt.Time),
			GameId:              g.Uuid.String,
			TournamentId:        tid,
			GameRequest:         gamereq.GameRequest,
			TournamentDivision:  tDiv,
			TournamentRound:     int32(tRound),
			TournamentGameIndex: int32(tGameIndex),
			Type:                gType,
			LeagueId:            leagueID,
			LeagueSlug:          leagueSlug,
		}
		responses = append(responses, info)
	}

	return &pb.GameInfoResponses{GameInfo: responses}, nil
}

// gameFromRow projects a GetGameWithTurns row onto the plain games row.
//
// GetGameWithTurnsRow is GetGame's columns plus turn_events, so this is a total
// mapping and exists only because sqlc emits a separate struct per query. It is
// generated from models.Game's field list rather than typed out; if a column is
// added to games, this stops compiling, which is the intended failure.
func gameFromRow(r models.GetGameWithTurnsRow) models.Game {
	return models.Game{
		ID:               r.ID,
		CreatedAt:        r.CreatedAt,
		UpdatedAt:        r.UpdatedAt,
		DeletedAt:        r.DeletedAt,
		Uuid:             r.Uuid,
		Player0ID:        r.Player0ID,
		Player1ID:        r.Player1ID,
		Timers:           r.Timers,
		Started:          r.Started,
		GameEndReason:    r.GameEndReason,
		WinnerIdx:        r.WinnerIdx,
		LoserIdx:         r.LoserIdx,
		History:          r.History,
		Stats:            r.Stats,
		Quickdata:        r.Quickdata,
		TournamentData:   r.TournamentData,
		TournamentID:     r.TournamentID,
		ReadyFlag:        r.ReadyFlag,
		MetaEvents:       r.MetaEvents,
		Type:             r.Type,
		GameRequest:      r.GameRequest,
		PlayerOnTurn:     r.PlayerOnTurn,
		LeagueID:         r.LeagueID,
		SeasonID:         r.SeasonID,
		LeagueDivisionID: r.LeagueDivisionID,
		HistoryS3Key:     r.HistoryS3Key,
		LastKnownRacks:   r.LastKnownRacks,
	}
}

// Set takes in a game entity that _already exists_ in the DB, and writes it to
// the database.
func (s *DBStore) Set(ctx context.Context, g *entity.Game) error {
	hist, err := proto.Marshal(g.History())
	if err != nil {
		return err
	}

	var tourneyID pgtype.Text
	if g.TournamentData != nil && g.TournamentData.Id != "" {
		tourneyID = pgtype.Text{String: g.TournamentData.Id, Valid: true}
	}

	var leagueID pgtype.UUID
	if g.LeagueID != nil {
		leagueID = pgtype.UUID{Bytes: *g.LeagueID, Valid: true}
	}

	var seasonID pgtype.UUID
	if g.SeasonID != nil {
		seasonID = pgtype.UUID{Bytes: *g.SeasonID, Valid: true}
	}

	var leagueDivisionID pgtype.UUID
	if g.LeagueDivisionID != nil {
		leagueDivisionID = pgtype.UUID{Bytes: *g.LeagueDivisionID, Valid: true}
	}

	g.LastUpdatedAt = time.UnixMilli(g.TimerModule().Now())

	pending := g.PendingTurns()
	params := models.UpdateGameParams{
		UpdatedAt:        pgtype.Timestamptz{Time: g.LastUpdatedAt, Valid: true},
		Player0ID:        pgtype.Int4{Int32: int32(g.PlayerDBIDs[0]), Valid: true},
		Player1ID:        pgtype.Int4{Int32: int32(g.PlayerDBIDs[1]), Valid: true},
		Timers:           g.Timers,
		Started:          pgtype.Bool{Bool: g.Started, Valid: true},
		GameEndReason:    pgtype.Int4{Int32: int32(g.GameEndReason), Valid: true},
		WinnerIdx:        pgtype.Int4{Int32: int32(g.WinnerIdx), Valid: true},
		LoserIdx:         pgtype.Int4{Int32: int32(g.LoserIdx), Valid: true},
		History:          hist,
		Stats:            safeDerefStats(g.Stats),
		Quickdata:        safeDerefQuickdata(g.Quickdata),
		TournamentData:   safeDerefTournamentData(g.TournamentData),
		TournamentID:     tourneyID,
		Uuid:             common.ToPGTypeText(g.GameID()),
		GameRequest:      safeDerefGameRequest(g.GameReq),
		PlayerOnTurn:     pgtype.Int4{Int32: int32(g.PlayerOnTurn()), Valid: true},
		LeagueID:         leagueID,
		SeasonID:         seasonID,
		LeagueDivisionID: leagueDivisionID,
		LastKnownRacks:   g.History().LastKnownRacks,
	}

	// One transaction containing both the event rows and the games row.
	//
	// Splitting them is what made the turns read path unusable: the rows landed
	// hundreds of milliseconds before game_end_reason did -- the end-of-game
	// path acquires two user mutexes, computes ratings and publishes to NATS in
	// between -- so a load in that window saw a finished event log next to a row
	// saying the game was still being played, and reconstructed a game that had
	// ended as one in progress. Which is the May 2026 corruption reached by a
	// different route.
	//
	// Serialization between writers is a separate concern and lives a level up:
	// every move path holds the game's session lock across load, move and save.
	// Taking an advisory lock here as well would deadlock against it -- this transaction
	// runs on a different pooled connection, so a different session. See lock.go.
	if err := withGameTx(ctx, s.dbPool, func(ctx context.Context, q *models.Queries) error {
		if len(pending) > 0 {
			raw := make([][]byte, len(pending))
			bins := make([][]byte, len(pending))
			for i, t := range pending {
				// AppendGameTurns derives each index as start_idx + ordinal, so
				// it cannot express a gap -- it would write the wrong indices
				// rather than refuse. Staged rows are consecutive by
				// construction; say so loudly if that ever stops being true.
				if want := pending[0].Idx + int32(i); t.Idx != want {
					return fmt.Errorf("staged turns are not consecutive: row %d has index %d, expected %d", i, t.Idx, want)
				}
				raw[i] = t.Event
				bins[i] = t.EventBin
			}
			if err := q.AppendGameTurns(ctx, models.AppendGameTurnsParams{
				GameUuid:  g.GameID(),
				StartIdx:  pending[0].Idx,
				Events:    raw,
				EventBins: bins,
			}); err != nil {
				return fmt.Errorf("appending %d turns from %d: %w", len(raw), pending[0].Idx, err)
			}
		}
		if err := q.UpdateGame(ctx, params); err != nil {
			return err
		}
		// In the same transaction, so the listings can never name a game whose
		// row says something else, and a live game's meta events (kept only in
		// its ongoing row) are saved with the rest of it.
		return syncOngoingGame(ctx, q, g)
	}); err != nil {
		return err
	}
	// Only now, and only the rows this transaction wrote. A rollback leaves them
	// staged, so the next save retries them rather than losing the move.
	g.ClearPendingTurns(len(pending))

	return nil
}

// AppendTurns marshals each GameEvent and appends them to game_turns starting at startIdx.
// Errors are best-effort logged by callers; this does not roll back the game save.
func (s *DBStore) StageTurns(g *entity.Game, startIdx int, events []*macondopb.GameEvent) error {
	if len(events) == 0 {
		return nil
	}
	staged := make([]entity.PendingTurn, len(events))
	for i, evt := range events {
		js, bin, err := encodeTurn(evt)
		if err != nil {
			return err
		}
		staged[i] = entity.PendingTurn{Idx: int32(startIdx + i), Event: js, EventBin: bin}
	}
	g.StageTurns(staged)
	return nil
}

// AppendTurns writes events to game_turns immediately, outside any save.
//
// Only for callers that own a game outright and will not call Set -- repair
// tools and the like. The move path must use StageTurns, so that the rows and
// the games row commit together.
func (s *DBStore) AppendTurns(ctx context.Context, gameUUID string, startIdx int, events []*macondopb.GameEvent) error {
	if len(events) == 0 {
		return nil
	}
	raw := make([][]byte, len(events))
	bins := make([][]byte, len(events))
	for i, evt := range events {
		js, bin, err := encodeTurn(evt)
		if err != nil {
			return err
		}
		raw[i], bins[i] = js, bin
	}
	return s.queries.AppendGameTurns(ctx, models.AppendGameTurnsParams{
		GameUuid:  gameUUID,
		StartIdx:  int32(startIdx),
		Events:    raw,
		EventBins: bins,
	})
}

// encodeTurn gives the two encodings a game_turns row is written in: protojson
// for `event`, which the previous release reads, and binary proto for
// `event_bin`, which this one reads. Once no release that reads `event` can be
// rolled back to, only the binary one is needed.
func encodeTurn(evt *macondopb.GameEvent) (js, bin []byte, err error) {
	if js, err = protojson.Marshal(evt); err != nil {
		return nil, nil, err
	}
	if bin, err = proto.Marshal(evt); err != nil {
		return nil, nil, err
	}
	return js, bin, nil
}

// AppendTurn appends one proto-marshaled event to game_turns.
func (s *DBStore) AppendTurn(ctx context.Context, gameUUID string, turnIdx int32, event []byte) error {
	return s.queries.AppendGameTurn(ctx, models.AppendGameTurnParams{
		GameUuid: gameUUID,
		TurnIdx:  turnIdx,
		Event:    event,
	})
}

// GetTurns returns all turns for a game in order.
func (s *DBStore) GetTurns(ctx context.Context, gameUUID string) ([]models.GetGameTurnsRow, error) {
	return s.queries.GetGameTurns(ctx, gameUUID)
}

// GetLastTurn returns the most recent turn for a game.
func (s *DBStore) GetLastTurn(ctx context.Context, gameUUID string) (models.GetLastGameTurnRow, error) {
	return s.queries.GetLastGameTurn(ctx, gameUUID)
}

// DeleteTurns removes all game_turns rows for a game (called after S3 archival).
func (s *DBStore) DeleteTurns(ctx context.Context, gameUUID string) error {
	return s.queries.DeleteGameTurns(ctx, gameUUID)
}

// CommitArchival atomically sets history_s3_key on the games row and deletes
// all game_turns rows for the game -- unless the stats export is on
// (SetKeepTurnsForStats), which deletes them once it has read them. Must only
// be called after a confirmed S3 upload.
func (s *DBStore) CommitArchival(ctx context.Context, gameUUID string, s3Key string, archivedTurns int) error {
	return withGameTx(ctx, s.dbPool, func(ctx context.Context, q *models.Queries) error {
		// The rows were read, assembled and uploaded before this ran, and the
		// upload is far too slow to hold a lock across. So check that the log is
		// still the one that was archived. A move landing in that window would
		// otherwise be deleted here, and the S3 object, written before it, would
		// not have it either. Failing leaves the rows and the bytea history in
		// place, and the game unarchived.
		n, err := q.CountGameTurns(ctx, gameUUID)
		if err != nil {
			return err
		}
		if int(n) != archivedTurns {
			return fmt.Errorf("archive-commit: game_turns changed under the archive: %d rows now, %d were uploaded", n, archivedTurns)
		}
		if err := q.SetGameHistoryS3Key(ctx, models.SetGameHistoryS3KeyParams{
			Uuid:         common.ToPGTypeText(gameUUID),
			HistoryS3Key: common.ToPGTypeText(s3Key),
		}); err != nil {
			return err
		}
		if s.keepTurnsForStats {
			return nil // the stats export deletes them once it has read them
		}
		return q.DeleteGameTurns(ctx, gameUUID)
	})
}

// SetHistoryS3Key sets history_s3_key on the games row without touching
// game_turns. Used by the bytea backfill path where there are no turn rows.
func (s *DBStore) SetHistoryS3Key(ctx context.Context, gameUUID string, s3Key string) error {
	return s.queries.SetGameHistoryS3Key(ctx, models.SetGameHistoryS3KeyParams{
		Uuid:         common.ToPGTypeText(gameUUID),
		HistoryS3Key: common.ToPGTypeText(s3Key),
	})
}

func (s *DBStore) Exists(ctx context.Context, id string) (bool, error) {
	exists, err := s.queries.GameExists(ctx, common.ToPGTypeText(id))
	if err != nil {
		log.Err(err).Msg("error-checking-game-exists")
		return false, err
	}
	return exists, nil
}

// Create saves a brand new entity to the database
func (s *DBStore) Create(ctx context.Context, g *entity.Game) error {
	hist, err := proto.Marshal(g.History())
	if err != nil {
		return err
	}

	var tourneyID pgtype.Text
	if g.TournamentData != nil && g.TournamentData.Id != "" {
		tourneyID = pgtype.Text{String: g.TournamentData.Id, Valid: true}
	}

	var leagueID pgtype.UUID
	if g.LeagueID != nil {
		leagueID = pgtype.UUID{Bytes: *g.LeagueID, Valid: true}
	}

	var seasonID pgtype.UUID
	if g.SeasonID != nil {
		seasonID = pgtype.UUID{Bytes: *g.SeasonID, Valid: true}
	}

	var leagueDivisionID pgtype.UUID
	if g.LeagueDivisionID != nil {
		leagueDivisionID = pgtype.UUID{Bytes: *g.LeagueDivisionID, Valid: true}
	}

	params := models.CreateGameParams{
		CreatedAt:        pgtype.Timestamptz{Time: g.CreatedAt, Valid: true},
		UpdatedAt:        pgtype.Timestamptz{Time: g.CreatedAt, Valid: true},
		Uuid:             common.ToPGTypeText(g.GameID()),
		Player0ID:        pgtype.Int4{Int32: int32(g.PlayerDBIDs[0]), Valid: true},
		Player1ID:        pgtype.Int4{Int32: int32(g.PlayerDBIDs[1]), Valid: true},
		Timers:           g.Timers,
		Started:          pgtype.Bool{Bool: g.Started, Valid: true},
		GameEndReason:    pgtype.Int4{Int32: int32(g.GameEndReason), Valid: true},
		WinnerIdx:        pgtype.Int4{Int32: int32(g.WinnerIdx), Valid: true},
		LoserIdx:         pgtype.Int4{Int32: int32(g.LoserIdx), Valid: true},
		History:          hist,
		Stats:            safeDerefStats(g.Stats),
		Quickdata:        safeDerefQuickdata(g.Quickdata),
		TournamentData:   safeDerefTournamentData(g.TournamentData),
		TournamentID:     tourneyID,
		ReadyFlag:        pgtype.Int8{Int64: 0, Valid: true}, // Default to 0
		MetaEvents:       safeDerefMetaEvents(g.MetaEvents),
		Type:             pgtype.Int4{Int32: int32(g.Type), Valid: true},
		GameRequest:      safeDerefGameRequest(g.GameReq),
		PlayerOnTurn:     pgtype.Int4{Int32: 0, Valid: true}, // First player starts
		LeagueID:         leagueID,
		SeasonID:         seasonID,
		LeagueDivisionID: leagueDivisionID,
		LastKnownRacks:   g.History().LastKnownRacks,
	}

	// A game is ongoing from the moment it exists, not from its first save:
	// that is StartGame, after both players have readied, so a game waiting
	// for its players -- or one that never starts and is aborted -- would
	// otherwise be missing from the listings for its whole life. Same
	// transaction as the games row, for the same reason as in Set.
	return withGameTx(ctx, s.dbPool, func(ctx context.Context, q *models.Queries) error {
		if err := q.CreateGame(ctx, params); err != nil {
			return err
		}
		return syncOngoingGame(ctx, q, g)
	})
}

func (s *DBStore) CreateRaw(ctx context.Context, g *entity.Game, gt pb.GameType) error {
	if gt == pb.GameType_NATIVE {
		return fmt.Errorf("this game already exists: %s", g.Uid())
	}

	hist, err := proto.Marshal(g.History())
	if err != nil {
		return err
	}

	return s.queries.CreateRawGame(ctx, models.CreateRawGameParams{
		Uuid:          common.ToPGTypeText(g.Uid()),
		History:       hist,
		Quickdata:     safeDerefQuickdata(g.Quickdata),
		Timers:        g.Timers,
		GameEndReason: pgtype.Int4{Int32: int32(g.GameEndReason), Valid: true},
		Type:          pgtype.Int4{Int32: int32(gt), Valid: true},
		GameRequest:   safeDerefGameRequest(g.GameReq),
	})
}

// ListActive lists all active games, except for correspondence games.
func (s *DBStore) ListActive(ctx context.Context, tourneyID string, bust bool) (*pb.GameInfoResponses, error) {
	var responses []*pb.GameInfoResponse

	if tourneyID != "" {
		games, err := s.queries.ListActiveTournamentGames(ctx, tourneyID)
		if err != nil {
			return nil, err
		}
		for _, g := range games {
			mdata := g.Quickdata
			trdata := g.TournamentData

			// Get the GameRequest from the entity
			gamereq := &g.GameRequest

			info := &pb.GameInfoResponse{
				Players:             mdata.PlayerInfo,
				GameId:              g.Uuid.String,
				GameRequest:         gamereq.GameRequest,
				Type:                pb.GameType_NATIVE, // Default type for active games
				TournamentId:        trdata.Id,
				TournamentDivision:  trdata.Division,
				TournamentRound:     int32(trdata.Round),
				TournamentGameIndex: int32(trdata.GameIndex),
			}
			responses = append(responses, info)
		}
	} else {
		games, err := s.queries.ListActiveGames(ctx)
		if err != nil {
			return nil, err
		}
		for _, g := range games {
			mdata := g.Quickdata
			trdata := g.TournamentData

			// Get the GameRequest from the entity
			gamereq := &g.GameRequest

			info := &pb.GameInfoResponse{
				Players:             mdata.PlayerInfo,
				GameId:              g.Uuid.String,
				GameRequest:         gamereq.GameRequest,
				Type:                pb.GameType_NATIVE, // Default type for active games
				TournamentId:        trdata.Id,
				TournamentDivision:  trdata.Division,
				TournamentRound:     int32(trdata.Round),
				TournamentGameIndex: int32(trdata.GameIndex),
			}
			responses = append(responses, info)
		}
	}
	log.Debug().Int("num-active", len(responses)).Msg("list-active")
	return &pb.GameInfoResponses{GameInfo: responses}, nil
}

// ListActiveCorrespondence lists all active correspondence games.
func (s *DBStore) ListActiveCorrespondence(ctx context.Context) (*pb.GameInfoResponses, error) {
	var responses []*pb.GameInfoResponse

	games, err := s.ListActiveCorrespondenceRaw(ctx)
	if err != nil {
		return nil, err
	}

	for _, g := range games {
		mdata := g.Quickdata
		trdata := g.TournamentData

		// Get the GameRequest from the entity
		gamereq := &g.GameRequest

		info := &pb.GameInfoResponse{
			Players:             mdata.PlayerInfo,
			GameId:              g.Uuid.String,
			GameRequest:         gamereq.GameRequest,
			Type:                pb.GameType_NATIVE,
			TournamentId:        trdata.Id,
			TournamentDivision:  trdata.Division,
			TournamentRound:     int32(trdata.Round),
			TournamentGameIndex: int32(trdata.GameIndex),
			LastUpdate:          timestamppb.New(g.UpdatedAt.Time),
			TimeBank:            g.Timers.TimeBank,
		}
		if g.PlayerOnTurn.Valid {
			playerOnTurn := uint32(g.PlayerOnTurn.Int32)
			info.PlayerOnTurn = &playerOnTurn
		}

		// Populate league fields if present
		if g.LeagueID.Valid {
			leagueUUID := uuid.UUID(g.LeagueID.Bytes)
			info.LeagueId = leagueUUID.String()
			info.LeagueSlug = g.LeagueSlug
		}

		responses = append(responses, info)
	}
	log.Debug().Int("num-correspondence", len(responses)).Msg("list-active-correspondence")
	return &pb.GameInfoResponses{GameInfo: responses}, nil
}

// ScoresFromHistory extracts current scores from a serialized GameHistory proto.
// Returns scores in order of player index [player0_score, player1_score].
// Searches backwards from the end of events to find each player's last cumulative score.
func ScoresFromHistory(historyBytes []byte) []int32 {
	if len(historyBytes) == 0 {
		return []int32{0, 0}
	}

	var history macondopb.GameHistory
	if err := proto.Unmarshal(historyBytes, &history); err != nil {
		log.Warn().Err(err).Msg("failed to unmarshal game history for scores")
		return []int32{0, 0}
	}

	scores := []int32{0, 0}
	found := [2]bool{false, false}

	// Search backwards to find each player's last cumulative score
	for i := len(history.Events) - 1; i >= 0; i-- {
		evt := history.Events[i]
		if evt.PlayerIndex < 2 && !found[evt.PlayerIndex] {
			scores[evt.PlayerIndex] = evt.Cumulative
			found[evt.PlayerIndex] = true
			if found[0] && found[1] {
				break
			}
		}
	}
	return scores
}

// ListActiveCorrespondenceForUser lists active correspondence games for a specific user.
func (s *DBStore) ListActiveCorrespondenceForUser(ctx context.Context, userID string) (*pb.GameInfoResponses, error) {
	var responses []*pb.GameInfoResponse

	games, err := s.queries.ListActiveCorrespondenceGamesForUser(ctx, userID)
	if err != nil {
		return nil, err
	}

	for _, g := range games {
		mdata := g.Quickdata
		trdata := g.TournamentData

		// Get the GameRequest from the entity
		gamereq := &g.GameRequest

		info := &pb.GameInfoResponse{
			Players:             mdata.PlayerInfo,
			GameId:              g.Uuid.String,
			GameRequest:         gamereq.GameRequest,
			Type:                pb.GameType_NATIVE,
			TournamentId:        trdata.Id,
			TournamentDivision:  trdata.Division,
			TournamentRound:     int32(trdata.Round),
			TournamentGameIndex: int32(trdata.GameIndex),
			LastUpdate:          timestamppb.New(g.UpdatedAt.Time),
			Scores:              ScoresFromHistory(g.History),
			TimeBank:            g.Timers.TimeBank,
		}
		if g.PlayerOnTurn.Valid {
			playerOnTurn := uint32(g.PlayerOnTurn.Int32)
			info.PlayerOnTurn = &playerOnTurn
		}

		// Populate league fields if present
		if g.LeagueID.Valid {
			leagueUUID := uuid.UUID(g.LeagueID.Bytes)
			info.LeagueId = leagueUUID.String()
			info.LeagueSlug = g.LeagueSlug
		}

		responses = append(responses, info)
	}
	log.Debug().Int("num-correspondence", len(responses)).Str("user", userID).Msg("list-active-correspondence-for-user")
	return &pb.GameInfoResponses{GameInfo: responses}, nil
}

// ListActiveCorrespondenceForUserAndLeague lists active correspondence games for a specific user in a specific league.
func (s *DBStore) ListActiveCorrespondenceForUserAndLeague(ctx context.Context, leagueID uuid.UUID, userID string) (*pb.GameInfoResponses, error) {
	var responses []*pb.GameInfoResponse

	params := models.ListActiveCorrespondenceGamesForUserAndLeagueParams{
		LeagueID: leagueID,
		UserUuid: userID,
	}

	games, err := s.queries.ListActiveCorrespondenceGamesForUserAndLeague(ctx, params)
	if err != nil {
		return nil, err
	}

	// Fetch league slug once
	league, err := s.queries.GetLeagueByUUID(ctx, leagueID)
	if err != nil {
		log.Warn().Err(err).Str("league_id", leagueID.String()).Msg("failed to fetch league slug")
		return nil, err
	}

	for _, g := range games {
		info := &pb.GameInfoResponse{
			Players:     g.Quickdata.PlayerInfo,
			GameId:      g.Uuid.String,
			GameRequest: g.GameRequest.GameRequest,
			Type:        pb.GameType_NATIVE,
			LastUpdate:  timestamppb.New(g.UpdatedAt.Time),
			LeagueId:    leagueID.String(),
			LeagueSlug:  league.Slug,
			Scores:      ScoresFromHistory(g.History),
			TimeBank:    g.Timers.TimeBank,
		}

		if g.PlayerOnTurn.Valid {
			playerOnTurn := uint32(g.PlayerOnTurn.Int32)
			info.PlayerOnTurn = &playerOnTurn
		}

		responses = append(responses, info)
	}
	log.Debug().Int("num-correspondence", len(responses)).Str("user", userID).Str("league", leagueID.String()).Msg("list-active-correspondence-for-user-and-league")
	return &pb.GameInfoResponses{GameInfo: responses}, nil
}

// ListActiveRealTimeRaw returns the columns the adjudicator needs for every
// ongoing real-time game, so it can find the games to act on without loading
// each one.
func (s *DBStore) ListActiveRealTimeRaw(ctx context.Context) ([]models.ListActiveRealTimeGamesForAdjudicationRow, error) {
	return s.queries.ListActiveRealTimeGamesForAdjudication(ctx)
}

// ListCorrespondenceTimeoutCandidates returns the correspondence games the
// adjudicator should check at nowMs: only those whose timers say the player on
// turn may have run out (see the query), which is normally none. The
// adjudicator decides each one with Timers.RanOut.
func (s *DBStore) ListCorrespondenceTimeoutCandidates(ctx context.Context, nowMs int64) ([]models.ListActiveCorrespondenceGamesRow, error) {
	rows, err := s.queries.ListCorrespondenceTimeoutCandidates(ctx, nowMs)
	if err != nil {
		return nil, err
	}
	// The query returns ListActiveCorrespondenceGames's columns, so the row
	// types are identical. If they ever drift apart, this stops compiling.
	out := make([]models.ListActiveCorrespondenceGamesRow, len(rows))
	for i, r := range rows {
		out[i] = models.ListActiveCorrespondenceGamesRow(r)
	}
	return out, nil
}

// ListActiveCorrespondenceRaw returns raw DB rows with timer data.
// This is used internally by ListActiveCorrespondence and the adjudication process.
func (s *DBStore) ListActiveCorrespondenceRaw(ctx context.Context) ([]models.ListActiveCorrespondenceGamesRow, error) {
	games, err := s.queries.ListActiveCorrespondenceGames(ctx)
	if err != nil {
		return nil, err
	}
	return games, nil
}

func (s *DBStore) Count(ctx context.Context) (int64, error) {
	count, err := s.queries.GameCount(ctx)
	if err != nil {
		return 0, err
	}
	return count, nil
}

// List all game IDs, ordered by date played. Should not be used by anything
// other than debug or migration code when the db is still small.
func (s *DBStore) ListAllIDs(ctx context.Context) ([]string, error) {
	ids, err := s.queries.ListAllIDs(ctx)
	if err != nil {
		log.Err(err).Msg("error-listing-all-ids")
		return nil, err
	}
	gameIDs := make([]string, len(ids))
	for i, id := range ids {
		gameIDs[i] = id.String
	}
	return gameIDs, nil
}

// SetReady sets player pidx's ready bit and returns the flag as it now stands
// (0 if there is no such game). The ongoing row is kept in step, in one
// transaction. The caller holds the game's lock (readyForGame does), and so
// does every save, so the row cannot be created between the two updates and
// miss the bit.
func (s *DBStore) SetReady(ctx context.Context, gid string, pidx int) (int, error) {
	var flag int
	err := withGameTx(ctx, s.dbPool, func(ctx context.Context, q *models.Queries) error {
		readyFlag, err := q.SetReady(ctx, models.SetReadyParams{
			PlayerIdx: int32(pidx),
			Uuid:      common.ToPGTypeText(gid),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // no such game
		}
		if err != nil {
			return err
		}
		flag = int(readyFlag.Int64)
		return setOngoingReady(ctx, q, gid, pidx)
	})
	if err != nil {
		log.Err(err).Int("playerIdx", pidx).Str("gid", gid).Msg("setting-ready")
		return 0, err
	}
	return flag, nil
}

func (s *DBStore) Disconnect() {
	// pgxpool handles connection pooling, just log that we're "disconnecting"
	log.Info().Msg("game-store-disconnect-called")
}

func (s *DBStore) CachedCount(ctx context.Context) int {
	return 0
}

func (s *DBStore) GetHistory(ctx context.Context, id string) (*macondopb.GameHistory, error) {
	tracer := otel.Tracer("game-store")
	ctx, span := tracer.Start(ctx, "game.GetHistory",
		trace.WithAttributes(attribute.String("game.id", id)),
	)
	defer span.End()

	row, err := s.queries.GetHistory(ctx, common.ToPGTypeText(id))
	if err != nil {
		span.RecordError(err)
		if errors.Is(err, pgx.ErrNoRows) {
			// Usually a request for a game that never existed or has been
			// deleted, not a database problem. The callers log who asked.
			log.Warn().Str("gameID", id).Msg("game-history-not-found")
			return nil, err
		}
		log.Err(err).Str("gameID", id).Msg("error-get-history")
		return nil, err
	}

	// Finished games → S3; bytea is the transition fallback.
	// Not yet -- see the note in Get(). The race is fixed; the evidence that a
	// reconstruction matches what is being served is what is still being
	// gathered, by -shadow-turns-load.
	//
	// if pb.GameEndReason(row.GameEndReason.Int32) == pb.GameEndReason_NONE {
	// 	// Active game: reconstruct from game_turns.
	// 	if len(row.LastKnownRacks) == 2 && (row.LastKnownRacks[0] != "" || row.LastKnownRacks[1] != "") {
	// 		turns, terr := s.queries.GetGameTurns(ctx, id)
	// 		if terr == nil && len(turns) > 0 {
	// 			g := models.Game{
	// 				GameEndReason:  row.GameEndReason,
	// 				LastKnownRacks: row.LastKnownRacks,
	// 				Quickdata:      row.Quickdata,
	// 				GameRequest:    row.GameRequest,
	// 				Uuid:           row.Uuid,
	// 			}
	// 			hist, err = s.buildHistoryFromTurns(ctx, g, turns)
	// 			if err == nil {
	// 				loadSource = "turns"
	// 				log.Debug().Str("gid", id).Int("turns", len(turns)).Msg("get-history-from-turns")
	// 			} else {
	// 				log.Warn().Err(err).Str("gid", id).Msg("get-history-turns-failed, falling back to bytea")
	// 				hist = nil
	// 				err = nil
	// 			}
	// 		}
	// 	}
	// } else { ... }

	loadSource := "bytea"
	var hist *macondopb.GameHistory

	s3Key := row.HistoryS3Key.String
	if s3Key != "" && row.HistoryS3Key.Valid && s.historyFetcher != nil {
		hist, err = s.historyFetcher.Fetch(ctx, s3Key)
		if err == nil {
			loadSource = "s3"
			log.Debug().Str("gid", id).Str("s3key", s3Key).Msg("get-history-from-s3")
		} else {
			log.Warn().Err(err).Str("gid", id).Str("s3key", s3Key).Msg("s3-fetch-failed, falling back to bytea")
			hist = nil
			err = nil
		}
	}

	if hist == nil {
		hist = &macondopb.GameHistory{}
		if err = proto.Unmarshal(row.History, hist); err != nil {
			span.RecordError(err)
			return nil, err
		}
	}

	span.SetAttributes(
		attribute.String("game.load.source", loadSource),
		attribute.Int("history.events_count", len(hist.Events)),
	)
	return hist, nil
}

// Helper function to safely get time control from GameRequest
func safeTimeControlFromGameReq(gamereq *entity.GameRequest, gameID string) entity.TimeControl {
	if gamereq.GameRequest == nil || gamereq.GameRequest.Rules == nil {
		log.Warn().Str("game_id", gameID).Msg("game has incomplete GameRequest data, using default time control")
		return "Unknown"
	}

	timefmt, _, err := entity.VariantFromGameReq(gamereq.GameRequest)
	if err != nil {
		log.Warn().Err(err).Str("game_id", gameID).Msg("error getting variant from GameRequest, using default")
		return "Unknown"
	}

	return timefmt
}

// Helper functions to safely dereference potentially nil entity pointers
func safeDerefStats(stats *entity.Stats) entity.Stats {
	if stats != nil {
		return *stats
	}
	return entity.Stats{} // Return zero value if nil
}

func safeDerefQuickdata(quickdata *entity.Quickdata) entity.Quickdata {
	if quickdata != nil {
		return *quickdata
	}
	return entity.Quickdata{} // Return zero value if nil
}

func safeDerefTournamentData(tournamentData *entity.TournamentData) entity.TournamentData {
	if tournamentData != nil {
		return *tournamentData
	}
	return entity.TournamentData{} // Return zero value if nil
}

func safeDerefMetaEvents(metaEvents *entity.MetaEventData) entity.MetaEventData {
	if metaEvents != nil {
		return *metaEvents
	}
	return entity.MetaEventData{} // Return zero value if nil
}

func safeDerefGameRequest(g *entity.GameRequest) entity.GameRequest {
	if g == nil {
		return entity.GameRequest{}
	}
	return *g
}

// InsertGamePlayers creates entries in the game_players table for a completed game
func (s *DBStore) InsertGamePlayers(ctx context.Context, g *entity.Game) error {
	// Only insert for completed games (not ongoing or cancelled)
	// CANCELLED games never started, so we don't track them
	// ABORTED games are tracked since they represent actual gameplay
	if g.GameEndReason == pb.GameEndReason_NONE || g.GameEndReason == pb.GameEndReason_CANCELLED {
		return nil
	}

	// Extract original request ID for rematch tracking
	var originalRequestID pgtype.Text
	if g.Quickdata != nil && g.Quickdata.OriginalRequestId != "" {
		originalRequestID = pgtype.Text{String: g.Quickdata.OriginalRequestId, Valid: true}
	}

	// Get scores directly from the game object
	player0Score := int32(g.PointsFor(0))
	player1Score := int32(g.PointsFor(1))

	// Determine win status for each player
	var player0Won, player1Won pgtype.Bool
	// For ABORTED games, don't set any winner regardless of WinnerIdx value
	if g.GameEndReason != pb.GameEndReason_ABORTED {
		switch g.WinnerIdx {
		case 0:
			player0Won = pgtype.Bool{Bool: true, Valid: true}
			player1Won = pgtype.Bool{Bool: false, Valid: true}
		case 1:
			player0Won = pgtype.Bool{Bool: false, Valid: true}
			player1Won = pgtype.Bool{Bool: true, Valid: true}
		}
	}
	// If WinnerIdx is -1 (tie) or game was ABORTED, both remain null

	// Extract league season ID for the new composite index
	var leagueSeasonID pgtype.UUID
	if g.SeasonID != nil {
		leagueSeasonID = pgtype.UUID{Bytes: *g.SeasonID, Valid: true}
	}

	var gameMode int16
	if g.GameReq != nil {
		gameMode = int16(g.GameReq.GameMode)
	}

	return s.queries.InsertGamePlayers(ctx, models.InsertGamePlayersParams{
		GameUuid:          g.GameID(),
		Player0ID:         int32(g.PlayerDBIDs[0]),
		Player1ID:         int32(g.PlayerDBIDs[1]),
		Player0Score:      player0Score,
		Player1Score:      player1Score,
		Player0Won:        player0Won,
		Player1Won:        player1Won,
		GameEndReason:     int16(g.GameEndReason),
		CreatedAt:         pgtype.Timestamptz{Time: g.CreatedAt, Valid: true},
		GameType:          int16(g.Type),
		OriginalRequestID: originalRequestID,
		LeagueSeasonID:    leagueSeasonID,
		UpdatedAt:         pgtype.Timestamptz{Time: g.LastUpdatedAt, Valid: true},
		GameMode:          gameMode,
	})
}
