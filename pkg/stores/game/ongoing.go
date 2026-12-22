package game

// Keeping ongoing_games in step with a live game.
//
// The table exists so that "which games are in progress" is a scan of a few
// thousand rows rather than a filter over 12M. It holds no position: whose turn
// it is and what phase a game is in are functions of the event log, and the two
// columns here that name them are for finding rows, not for answering the
// question. See the migration.
//
// Written inside Set's transaction, with the games row, deliberately. A listing
// that disagrees with the game it names is worse than no listing, and the only
// way to be sure they agree is to write them together. The cost is that a
// failure here fails the move, which is why it is behind a flag until it has
// been watched.

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores/models"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// syncOngoingGame upserts or removes this game's ongoing_games row.
//
// A finished game is not ongoing, so ending one deletes the row -- in the same
// transaction that records the outcome, so a game can never be absent from
// `games` results and present in the listings at the same time. The same
// transaction queues it for what follows its end (pkg/finishedgames):
// archiving, its stats, freeing its turn rows. A game can't end without it.
func syncOngoingGame(ctx context.Context, q *models.Queries, g *entity.Game) error {
	if g.Playing() == macondopb.PlayState_GAME_OVER || g.GameEndReason != pb.GameEndReason_NONE {
		if err := q.DeleteOngoingGame(ctx, g.GameID()); err != nil {
			return err
		}
		return q.QueueFinishedGame(ctx, g.GameID())
	}
	params, err := ongoingParams(g)
	if err != nil {
		return err
	}
	return q.UpsertOngoingGame(ctx, params)
}

// ongoingParams projects a live game onto its row.
func ongoingParams(g *entity.Game) (models.UpsertOngoingGameParams, error) {
	var p models.UpsertOngoingGameParams

	// player0_id and player1_id are NOT NULL REFERENCES users(id). An unset id
	// would fail the foreign key, and because this runs inside Set's
	// transaction that would abort the whole save -- so refuse here, where it
	// is a returned error and not a poisoned transaction.
	if g.PlayerDBIDs[0] == 0 || g.PlayerDBIDs[1] == 0 {
		return p, fmt.Errorf("game: %s has no player database ids", g.GameID())
	}

	hist := g.History()
	req := g.GameReq

	lexicon := ""
	if hist != nil {
		lexicon = hist.Lexicon
	}
	boardLayout, letterDist, variant := entity.CrosswordGame, "english", "classic"
	var challengeRule int16
	gameMode, gameType := int16(0), int16(0)
	if req != nil && req.GameRequest != nil {
		if lexicon == "" {
			lexicon = req.Lexicon
		}
		if req.Rules != nil {
			if req.Rules.BoardLayoutName != "" {
				boardLayout = req.Rules.BoardLayoutName
			}
			if req.Rules.LetterDistributionName != "" {
				letterDist = req.Rules.LetterDistributionName
			}
			if req.Rules.VariantName != "" {
				variant = req.Rules.VariantName
			}
		}
		challengeRule = int16(req.ChallengeRule)
		gameMode = int16(req.GameMode)
	}
	if hist != nil {
		// The history's challenge rule is the one the game is actually being
		// played under; the request is only the opening ask.
		challengeRule = int16(hist.ChallengeRule)
	}
	if g.Type != pb.GameType_NATIVE {
		gameType = int16(g.Type)
	}

	timers, err := g.Timers.Value()
	if err != nil {
		return p, err
	}
	timersJSON, _ := timers.([]byte)

	var metaJSON []byte
	if g.MetaEvents != nil {
		if v, err := g.MetaEvents.Value(); err == nil {
			metaJSON, _ = v.([]byte)
		}
	}

	var tourneyID pgtype.Text
	if g.TournamentData != nil && g.TournamentData.Id != "" {
		tourneyID = pgtype.Text{String: g.TournamentData.Id, Valid: true}
	}
	var leagueID, seasonID, divisionID pgtype.UUID
	if g.LeagueID != nil {
		leagueID = pgtype.UUID{Bytes: *g.LeagueID, Valid: true}
	}
	if g.SeasonID != nil {
		seasonID = pgtype.UUID{Bytes: *g.SeasonID, Valid: true}
	}
	if g.LeagueDivisionID != nil {
		divisionID = pgtype.UUID{Bytes: *g.LeagueDivisionID, Valid: true}
	}

	// The game's progress, for the listings. A game always has a position
	// here (Get and creation build one); without it the columns stay NULL
	// and the listings read the turn rows.
	var score0, score1 pgtype.Int4
	var played0, played1, unplayed pgtype.Int2
	if g.Referee != nil && g.Referee.Rules != nil && g.Referee.Rules.LetterDistribution != nil && g.History() != nil {
		pr := ProgressFromEvents(g.History().Events, g.Referee.Rules.LetterDistribution)
		score0 = pgtype.Int4{Int32: pr.Scores[0], Valid: true}
		score1 = pgtype.Int4{Int32: pr.Scores[1], Valid: true}
		played0 = pgtype.Int2{Int16: int16(pr.TilesPlayed[0]), Valid: true}
		played1 = pgtype.Int2{Int16: int16(pr.TilesPlayed[1]), Valid: true}
		unplayed = pgtype.Int2{Int16: int16(pr.TilesUnplayed), Valid: true}
	}

	return models.UpsertOngoingGameParams{
		GameUuid: g.GameID(),

		// Derived from the game, and only so the listings can filter on them.
		// Nothing reads these back into a game; DBStore.Get rebuilds a position
		// by replaying the event log.
		PlayState: int16(g.Playing()),
		OnTurn:    pgtype.Int2{Int16: int16(g.PlayerOnTurn()), Valid: true},

		Lexicon:            lexicon,
		LetterDistribution: letterDist,
		BoardLayout:        boardLayout,
		Variant:            variant,
		ChallengeRule:      challengeRule,

		Player0ID: int32(g.PlayerDBIDs[0]),
		Player1ID: int32(g.PlayerDBIDs[1]),

		Timers:     timersJSON,
		MetaEvents: metaJSON,
		// No ready_flag: the insert copies it from the games row, and after
		// that SetReady owns it. The upsert never rewrites it.
		Started: g.Started,

		Score0:        score0,
		Score1:        score1,
		TilesPlayed0:  played0,
		TilesPlayed1:  played1,
		TilesUnplayed: unplayed,

		Player0Rating:      startRating(g.StartRatings[0]),
		Player0Provisional: provisional(g.StartRatings[0]),
		Player1Rating:      startRating(g.StartRatings[1]),
		Player1Provisional: provisional(g.StartRatings[1]),

		GameMode:         gameMode,
		GameType:         gameType,
		TournamentID:     tourneyID,
		LeagueID:         leagueID,
		SeasonID:         seasonID,
		LeagueDivisionID: divisionID,
	}, nil
}

// setOngoingReady mirrors one player's ready bit into the ongoing row. No row
// yet is fine: the insert that creates it copies games.ready_flag. Neither is
// a bit that is already set, which the query reports as no rows.
func setOngoingReady(ctx context.Context, q *models.Queries, gid string, pidx int) error {
	_, err := q.SetOngoingGameReady(ctx, models.SetOngoingGameReadyParams{
		GameUuid:  gid,
		PlayerIdx: int32(pidx),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	return err
}

// BackfillOngoingGame writes the ongoing_games row for a live game that does
// not have one, and reports whether it did.
//
// Saves create rows from the moment WRITE_ONGOING_GAMES is on, so this is only
// for games that were live before then and have not been saved since. Run it
// after the flag is on in the API, never before: a game that ends in between
// would keep its row, because the save that ended it did not know to delete
// it.
//
// It takes the game's lock, the same one every move holds, so no move, ready
// or ending can land between reading the game and writing its row. If the game
// ended, or a save wrote the row first, there is nothing to do.
func (s *DBStore) BackfillOngoingGame(ctx context.Context, gid string) (bool, error) {
	lock, err := s.LockGame(ctx, gid)
	if err != nil {
		return false, err
	}
	defer lock.Unlock(ctx)

	g, err := s.Get(ctx, gid)
	if err != nil {
		return false, err
	}
	if g.Playing() == macondopb.PlayState_GAME_OVER || g.GameEndReason != pb.GameEndReason_NONE {
		return false, nil
	}
	params, err := ongoingParams(g)
	if err != nil {
		return false, err
	}

	wrote := false
	err = withGameTx(ctx, s.dbPool, func(ctx context.Context, q *models.Queries) error {
		if _, err := q.GetOngoingGame(ctx, gid); err == nil {
			return nil // a save got there first; its row is current
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		wrote = true
		return q.UpsertOngoingGame(ctx, params)
	})
	if err != nil {
		return false, err
	}
	return wrote, nil
}

// ListLiveGamesWithoutOngoingRow lists the games BackfillOngoingGame is for.
func (s *DBStore) ListLiveGamesWithoutOngoingRow(ctx context.Context) ([]string, error) {
	return s.queries.ListLiveGamesWithoutOngoingRow(ctx)
}

// startRating is the number in a rating as a game shows it ("1650", "1650?",
// "-40?"), or none for one without ("UnratedAnon", "").
func startRating(shown string) pgtype.Int2 {
	digits := strings.TrimSuffix(shown, "?")
	n, err := strconv.ParseInt(digits, 10, 16)
	if err != nil {
		return pgtype.Int2{}
	}
	return pgtype.Int2{Int16: int16(n), Valid: true}
}

// provisional is whether a rating as a game shows it is provisional ("?").
func provisional(shown string) pgtype.Bool {
	if !startRating(shown).Valid {
		return pgtype.Bool{}
	}
	return pgtype.Bool{Bool: strings.HasSuffix(shown, "?"), Valid: true}
}
