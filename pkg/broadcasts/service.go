package broadcasts

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/hashicorp/golang-lru/v2/expirable"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
	"golang.org/x/sync/singleflight"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/auth/rbac"
	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/omgwords"
	omgstores "github.com/woogles-io/liwords/pkg/omgwords/stores"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/pkg/user"
	pb "github.com/woogles-io/liwords/rpc/api/proto/broadcast_service"
	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// Response caches absorb viewers' polling. They are keyed by the broadcast's
// version (see feed_store.go), so these TTLs only bound how stale the live
// scores of games in progress get.
const (
	rpcCacheTTLStats    = 8 * time.Second
	rpcCacheTTLAllGames = 10 * time.Second
	rpcCacheTTLGames    = 8 * time.Second
	rpcCacheTTLSlots    = 5 * time.Second
)

// BroadcastService implements the BroadcastService ConnectRPC service.
type BroadcastService struct {
	userStore     user.Store
	queries       *models.Queries
	cfg           *config.Config
	gameStore     *omgstores.GameDocumentStore
	metadataStore *omgstores.DBStore
	gameEventChan chan *entity.EventWrapper
	natsConn      *nats.Conn

	// Parsed stored feeds, by slug (feed_store.go).
	parsedFeeds *lru.Cache[string, *parsedFeed]
	feedSF      singleflight.Group

	// Short-TTL response caches: absorb viewer fan-out on polled read endpoints.
	cacheSF       singleflight.Group
	tournaments   TournamentGetter
	events        TournamentEvents
	statsCache    *expirable.LRU[rpcCacheKey, *pb.GetBroadcastGameStatsResponse]
	allGamesCache *expirable.LRU[rpcCacheKey, *pb.GetBroadcastAllGamesResponse]
	gamesCache    *expirable.LRU[rpcCacheKey, *pb.GetBroadcastGamesResponse]
	slotsCache    *expirable.LRU[rpcCacheKey, *pb.ListSlotsResponse]
}

func NewBroadcastService(
	u user.Store,
	q *models.Queries,
	cfg *config.Config,
	gameStore *omgstores.GameDocumentStore,
	metadataStore *omgstores.DBStore,
) *BroadcastService {
	return &BroadcastService{
		userStore:     u,
		queries:       q,
		cfg:           cfg,
		gameStore:     gameStore,
		metadataStore: metadataStore,
		parsedFeeds:   newParsedFeedCache(),
		statsCache:    expirable.NewLRU[rpcCacheKey, *pb.GetBroadcastGameStatsResponse](0, nil, rpcCacheTTLStats),
		allGamesCache: expirable.NewLRU[rpcCacheKey, *pb.GetBroadcastAllGamesResponse](0, nil, rpcCacheTTLAllGames),
		gamesCache:    expirable.NewLRU[rpcCacheKey, *pb.GetBroadcastGamesResponse](0, nil, rpcCacheTTLGames),
		slotsCache:    expirable.NewLRU[rpcCacheKey, *pb.ListSlotsResponse](0, nil, rpcCacheTTLSlots),
	}
}

func (bs *BroadcastService) SetEventChannel(c chan *entity.EventWrapper) {
	bs.gameEventChan = c
}

func (bs *BroadcastService) SetNatsConn(nc *nats.Conn) {
	bs.natsConn = nc
}

// requireDirector checks that the authenticated user is a director for the
// broadcast, or holds the can_manage_broadcasts permission (site-wide
// broadcast admins, who can administer any broadcast regardless of ownership).
func (bs *BroadcastService) requireDirector(ctx context.Context, broadcastID int32) (*entity.User, error) {
	u, err := apiserver.AuthUser(ctx, bs.userStore)
	if err != nil {
		return nil, err
	}
	ok, err := bs.canDirect(ctx, u, broadcastID)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if !ok {
		return nil, apiserver.PermissionDenied("not a director of this broadcast")
	}
	return u, nil
}

// canDirect tells if a user can do what a broadcast's directors can.
func (bs *BroadcastService) canDirect(ctx context.Context, u *entity.User, broadcastID int32) (bool, error) {
	canManage, err := rbac.HasPermission(ctx, bs.queries, u.ID, rbac.CanManageBroadcasts)
	if err != nil || canManage {
		return canManage, err
	}
	return bs.queries.IsBroadcastDirector(ctx, models.IsBroadcastDirectorParams{
		BroadcastID: broadcastID,
		UserID:      int32(u.ID),
	})
}

func (bs *BroadcastService) CreateBroadcast(ctx context.Context, req *connect.Request[pb.CreateBroadcastRequest]) (
	*connect.Response[pb.CreateBroadcastResponse], error) {

	u, err := apiserver.AuthUser(ctx, bs.userStore)
	if err != nil {
		return nil, err
	}
	allowed, err := rbac.HasPermission(ctx, bs.queries, u.ID, rbac.CanCreateBroadcasts)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if !allowed {
		return nil, apiserver.PermissionDenied("not permitted to create broadcasts")
	}
	if err := checkFeedURL(req.Msg.BroadcastUrl); err != nil {
		return nil, err
	}
	format := req.Msg.BroadcastUrlFormat
	if format == "" {
		format = "tsh_newt_json"
	}
	if _, err := NewFeedParser(format); err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	eventUUID, err := uuid.Parse(req.Msg.EventUuid)
	if err != nil {
		return nil, apiserver.InvalidArg("choose the event it broadcasts")
	}
	interval := req.Msg.PollIntervalSeconds
	if interval <= 0 {
		interval = 300
	}
	lexicon := req.Msg.Lexicon
	if lexicon == "" {
		lexicon = "CSW24"
	}
	boardLayout := req.Msg.BoardLayout
	if boardLayout == "" {
		boardLayout = "CrosswordGame"
	}
	letterDist := req.Msg.LetterDistribution
	if letterDist == "" {
		letterDist = "english"
	}

	made, slug, err := bs.addBroadcast(ctx, u, models.CreateBroadcastParams{
		BroadcastUrl:        req.Msg.BroadcastUrl,
		BroadcastUrlFormat:  format,
		PollIntervalSeconds: interval,
		PollStartTime:       pgTimestamptz(req.Msg.PollStartTime),
		PollEndTime:         pgTimestamptz(req.Msg.PollEndTime),
		Lexicon:             lexicon,
		BoardLayout:         boardLayout,
		LetterDistribution:  letterDist,
		ChallengeRule:       req.Msg.ChallengeRule,
		EventUuid:           eventUUID,
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.CreateBroadcastResponse{Uuid: made.Uuid.String(), Slug: slug}), nil
}

// addBroadcast makes the broadcast of p.EventUuid, naming it after the event.
// Its slug is the event's too, or "slug-2" if another broadcast has that.
func (bs *BroadcastService) addBroadcast(ctx context.Context, u *entity.User, p models.CreateBroadcastParams) (
	made models.CreateBroadcastRow, slug string, err error) {

	p.CreatorID = int32(u.ID)
	for n := 1; ; n++ {
		// Read again each time: the slug may have gone to this same request,
		// sent twice.
		e, err := bs.queries.GetEventToBroadcast(ctx, p.EventUuid)
		if errors.Is(err, pgx.ErrNoRows) {
			return made, "", errEventGone
		}
		if err != nil {
			return made, "", apiserver.InternalErr(err)
		}
		if e.HasBroadcast {
			return made, "", connect.NewError(connect.CodeAlreadyExists, errors.New("this event already has a broadcast"))
		}
		if e.HasTournament && p.BroadcastUrlFormat != formatWooglesTournament {
			return made, "", apiserver.InvalidArg("this event's tournament is run on Woogles, so its broadcast follows that and not a feed address")
		}
		p.Uuid, p.Name, p.Slug = uuid.New(), e.Name, e.Slug
		if n > 1 {
			p.Slug = fmt.Sprintf("%s-%d", e.Slug, n)
		}
		made, err = bs.queries.CreateBroadcast(ctx, p)
		if pgErr := (*pgconn.PgError)(nil); errors.As(err, &pgErr) && pgErr.Code == "23505" && n < 20 {
			continue // slugs are unique ignoring case
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return made, "", errEventGone
		}
		if err != nil {
			log.Err(err).Str("slug", p.Slug).Msg("create-broadcast-failed")
			return made, "", apiserver.InternalErr(err)
		}
		log.Info().Str("slug", p.Slug).Str("by", u.Username).Str("format", p.BroadcastUrlFormat).Msg("broadcast-created")
		return made, p.Slug, nil
	}
}

// checkFeedURL checks that an outside feed's address is one. There may be
// nothing there yet: a feed often appears only when its tournament starts.
func checkFeedURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return apiserver.InvalidArg("the feed URL must be a web address, starting with https:// or http://")
	}
	return nil
}

var errEventGone = apiserver.InvalidArg("that event isn't here any more. Choose it again")

func (bs *BroadcastService) DeleteBroadcast(ctx context.Context, req *connect.Request[pb.DeleteBroadcastRequest]) (
	*connect.Response[pb.DeleteBroadcastResponse], error) {

	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	u, err := bs.requireDirector(ctx, broadcast.ID)
	if err != nil {
		return nil, err
	}
	if err := bs.queries.DeleteBroadcast(ctx, broadcast.ID); err != nil {
		return nil, apiserver.InternalErr(err)
	}
	log.Info().Str("slug", broadcast.Slug).Str("by", u.Username).Msg("broadcast-deleted")
	// Overlays open on its slots clear themselves.
	bs.notifyBroadcastGamesUpdated(broadcast.Uuid.String(), broadcast.Slug)
	return connect.NewResponse(&pb.DeleteBroadcastResponse{}), nil
}

func (bs *BroadcastService) GetBroadcast(ctx context.Context, req *connect.Request[pb.GetBroadcastRequest]) (
	*connect.Response[pb.GetBroadcastResponse], error) {

	row, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}

	broadcast := broadcastRowToProto(row.ID, row.Uuid, row.Slug, row.Name,
		row.Description, row.BroadcastUrl, row.BroadcastUrlFormat,
		row.PollIntervalSeconds, row.PollStartTime, row.PollEndTime,
		row.Lexicon, row.BoardLayout, row.LetterDistribution, row.ChallengeRule,
		row.Active, row.CreatedAt, row.CreatorUsername)

	feed := bs.feed(ctx, row.Slug)
	division := req.Msg.Division
	// Default to first division if not specified.
	if division == "" {
		division = feed.firstDivision()
	}
	fd := feed.division(division)
	if fd != nil {
		broadcast.CurrentRound = int32(fd.CurrentRound)
	}
	var divisionNames []string
	if feed != nil {
		divisionNames = feed.names
	}

	directors, err := bs.queries.GetBroadcastDirectors(ctx, row.ID)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	annotators, err := bs.queries.GetBroadcastAnnotators(ctx, row.ID)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}

	var dirUsernames, tournamentDirs []string
	for _, d := range directors {
		dirUsernames = append(dirUsernames, d.Username)
		if d.OfTournament {
			tournamentDirs = append(tournamentDirs, d.Username)
		}
	}
	annUsernames := make([]string, 0, len(annotators))
	for _, a := range annotators {
		if a.Username != "" {
			annUsernames = append(annUsernames, a.Username)
		}
	}

	var players []*pb.BroadcastPlayer
	var totalRounds int32
	if fd != nil {
		players, totalRounds = feedDataToProto(fd)
	}

	resp := &pb.GetBroadcastResponse{
		Broadcast:          broadcast,
		Players:            players,
		DirectorUsernames:  dirUsernames,
		AnnotatorUsernames: annUsernames,
		TotalRounds:        totalRounds,
		Divisions:          divisionNames,

		TournamentDirectorUsernames: tournamentDirs,
	}
	if resp.Ended, err = bs.queries.BroadcastEnded(ctx, row.ID); err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if st, err := bs.queries.GetBroadcastFeedStatus(ctx, row.ID); err == nil {
		if st.FetchedAt.Valid {
			resp.FeedFetchedAt = timestamppb.New(st.FetchedAt.Time)
		}
		// Only an error since the last successful fetch is news.
		if st.ConsecutiveFailures > 0 && st.LastErrorAt.Valid {
			resp.FeedError = st.LastError
			resp.FeedErrorAt = timestamppb.New(st.LastErrorAt.Time)
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		log.Err(err).Str("slug", row.Slug).Msg("broadcast-feed-status-failed")
	}
	return connect.NewResponse(resp), nil
}

func (bs *BroadcastService) GetBroadcastGames(ctx context.Context, req *connect.Request[pb.GetBroadcastGamesRequest]) (
	*connect.Response[pb.GetBroadcastGamesResponse], error) {

	row, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}

	v, err := bs.version(ctx, row.Slug)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	feed := bs.feedAt(ctx, row.Slug, v.feedHash)
	division := req.Msg.Division
	if division == "" {
		division = feed.firstDivision()
	}
	fd := feed.division(division)
	round := req.Msg.Round
	if round == 0 {
		if fd != nil && fd.CurrentRound > 0 {
			round = int32(fd.CurrentRound)
		} else {
			round = 1
		}
	}
	if fd != nil && fd.TotalRounds > 0 && round > int32(fd.TotalRounds) {
		round = int32(fd.TotalRounds)
	}

	key := rpcCacheKey{slug: row.Slug, division: division, round: round, version: v}
	resp, err := cachedFetch(ctx, bs.gamesCache, &bs.cacheSF, key, "games:"+key.String(),
		"games",
		func(ctx context.Context) (*pb.GetBroadcastGamesResponse, error) {
			return bs.computeGetBroadcastGames(ctx, row, fd, division, round)
		})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

func (bs *BroadcastService) computeGetBroadcastGames(
	ctx context.Context, row models.GetBroadcastBySlugRow, fd *FeedData, division string, round int32,
) (*pb.GetBroadcastGamesResponse, error) {
	var totalRounds int32
	if fd != nil {
		totalRounds = int32(fd.TotalRounds)
	}

	dbGames, err := bs.queries.GetBroadcastGamesForRound(ctx, models.GetBroadcastGamesForRoundParams{
		BroadcastID: row.ID,
		Division:    division,
		Round:       round,
	})
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}

	claimedByTable := make(map[int32]models.GetBroadcastGamesForRoundRow)
	for _, g := range dbGames {
		claimedByTable[g.TableNumber] = g
	}

	var games []*pb.BroadcastRoundGame
	if fd != nil {
		pairings := GetRoundPairings(fd, int(round))
		for _, p := range pairings {
			g := &pb.BroadcastRoundGame{
				Round:           round,
				TableNumber:     int32(p.TableNumber),
				Player1Name:     p.Player1Name,
				Player2Name:     p.Player2Name,
				Player1Score:    int32(p.Player1Score),
				Player2Score:    int32(p.Player2Score),
				ScoresFinalized: p.Finalized,
				Division:        division,
			}
			if claimed, ok := claimedByTable[int32(p.TableNumber)]; ok {
				g.GameUuid = claimed.GameUuid
				g.Submitted = claimed.Origin == originSubmitted
				if claimed.AnnotatorUsername.Valid {
					g.AnnotatorUsername = claimed.AnnotatorUsername.String
				}
				done, err := bs.metadataStore.GameIsDone(ctx, claimed.GameUuid)
				if err == nil {
					g.AnnotationDone = done
				}
			}
			games = append(games, g)
		}
	} else {
		// No feed data yet — return only claimed games.
		for _, g := range dbGames {
			game := &pb.BroadcastRoundGame{
				Round:       round,
				TableNumber: g.TableNumber,
				Player1Name: asStr(g.Player1Name),
				Player2Name: asStr(g.Player2Name),
				GameUuid:    g.GameUuid,
				Division:    g.Division,
			}
			if g.AnnotatorUsername.Valid {
				game.AnnotatorUsername = g.AnnotatorUsername.String
			}
			games = append(games, game)
		}
	}

	return &pb.GetBroadcastGamesResponse{
		Games:       games,
		Round:       round,
		TotalRounds: totalRounds,
	}, nil
}

// GetBroadcastGameStats returns per-game data for annotated games only.
// Used by Live Now, Recently Completed, and Highlights tabs.
// For a full list of every feed pairing (annotated + feed-only) use GetBroadcastAllGames.
func (bs *BroadcastService) GetBroadcastGameStats(ctx context.Context, req *connect.Request[pb.GetBroadcastGameStatsRequest]) (
	*connect.Response[pb.GetBroadcastGameStatsResponse], error) {

	slug := req.Msg.Slug
	v, err := bs.version(ctx, slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	key := rpcCacheKey{slug: slug, version: v}
	resp, err := cachedFetch(ctx, bs.statsCache, &bs.cacheSF, key, "stats:"+key.String(),
		"stats",
		func(ctx context.Context) (*pb.GetBroadcastGameStatsResponse, error) {
			return bs.computeGetBroadcastGameStats(ctx, slug, v.feedHash)
		})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

func (bs *BroadcastService) computeGetBroadcastGameStats(ctx context.Context, slug, feedHash string) (*pb.GetBroadcastGameStatsResponse, error) {
	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	rows, err := bs.queries.GetBroadcastGameStatsBySlug(ctx, slug)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	liveScores := bs.hydrateLiveScores(ctx, broadcast, feedHash, rows)
	stats := make([]*pb.BroadcastGameStat, 0, len(rows))
	for _, row := range rows {
		stats = append(stats, buildAnnotatedStat(row, liveScores))
	}
	return &pb.GetBroadcastGameStatsResponse{Stats: stats}, nil
}

// GetBroadcastAllGames returns every game for a broadcast — both annotated games
// (with full stats) and feed-only games (scores from the TSH feed only).
// Only called when the Archive tab is open; results are not polled on other tabs.
func (bs *BroadcastService) GetBroadcastAllGames(ctx context.Context, req *connect.Request[pb.GetBroadcastAllGamesRequest]) (
	*connect.Response[pb.GetBroadcastAllGamesResponse], error) {

	slug := req.Msg.Slug
	v, err := bs.version(ctx, slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	key := rpcCacheKey{slug: slug, version: v}
	resp, err := cachedFetch(ctx, bs.allGamesCache, &bs.cacheSF, key, "allgames:"+key.String(),
		"allgames",
		func(ctx context.Context) (*pb.GetBroadcastAllGamesResponse, error) {
			return bs.computeGetBroadcastAllGames(ctx, slug, v.feedHash)
		})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

func (bs *BroadcastService) computeGetBroadcastAllGames(ctx context.Context, slug, feedHash string) (*pb.GetBroadcastAllGamesResponse, error) {
	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	rows, err := bs.queries.GetBroadcastGameStatsBySlug(ctx, slug)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	liveScores := bs.hydrateLiveScores(ctx, broadcast, feedHash, rows)

	// Index broadcast_games rows by (division|round|table) for merge with feed.
	claimedRows := make(map[string]models.GetBroadcastGameStatsBySlugRow, len(rows))
	for _, row := range rows {
		claimedRows[feedKey(row.Division, int(row.Round), int(row.TableNumber))] = row
	}

	matchedKeys := make(map[string]bool)
	var stats []*pb.BroadcastGameStat

	// Primary source: TSH feed — walk every division × every round.
	if feed := bs.feedAt(ctx, broadcast.Slug, feedHash); feed != nil {
		for divName, fd := range feed.divisions {
			for round := 1; round <= fd.TotalRounds; round++ {
				for _, p := range GetAllRoundPairings(fd, round) {
					if !p.Finalized {
						// Pairings without scores are future rounds — skip for archive.
						continue
					}
					tableKey := feedKey(divName, round, p.TableNumber)
					matchedKeys[tableKey] = true
					var s *pb.BroadcastGameStat
					if claimed, ok := claimedRows[tableKey]; ok {
						s = buildAnnotatedStat(claimed, liveScores)
					} else {
						s = &pb.BroadcastGameStat{
							Division:    divName,
							Round:       int32(round),
							TableNumber: int32(p.TableNumber),
							Player1Name: p.Player1Name,
							Player2Name: p.Player2Name,
						}
						s.Player1Score = int32(p.Player1Score)
						s.Player2Score = int32(p.Player2Score)
						s.Player1Rating = int32(playerRatingFromFeed(fd, p.Player1Name))
						s.Player2Rating = int32(playerRatingFromFeed(fd, p.Player2Name))
						switch {
						case p.Player1Score > p.Player2Score:
							s.Winner = 0
						case p.Player2Score > p.Player1Score:
							s.Winner = 1
						default:
							s.Winner = -1
						}
					}
					s.Player1GoesFirst = p.Player1GoesFirst
					stats = append(stats, s)
				}
			}
		}
	}

	// Append any broadcast_games rows not matched by the feed: covers both the
	// feed-unavailable fallback and the edge case where TSH removed a pairing
	// that was already annotated.
	for _, row := range rows {
		key := feedKey(row.Division, int(row.Round), int(row.TableNumber))
		if !matchedKeys[key] {
			stats = append(stats, buildAnnotatedStat(row, liveScores))
		}
	}

	return &pb.GetBroadcastAllGamesResponse{Stats: stats}, nil
}

// hydrateLiveScores fetches current scores for in-progress annotated games and
// lazy-fills the materialized stats column for any game that finished without
// triggering the normal write hook.
func (bs *BroadcastService) hydrateLiveScores(ctx context.Context, broadcast models.GetBroadcastBySlugRow, feedHash string, rows []models.GetBroadcastGameStatsBySlugRow) map[string][2]int32 {
	liveScores := make(map[string][2]int32)
	for _, row := range rows {
		if row.Stats != nil || row.GameUuid == "" {
			continue
		}
		doc, err := bs.gameStore.GetDocument(ctx, row.GameUuid)
		if err != nil {
			continue
		}
		if doc.PlayState == ipc.PlayState_GAME_OVER {
			p1Name, p2Name := docPlayerNames(doc)
			if n1, n2 := asStr(row.Player1Name), asStr(row.Player2Name); n1 != "" && n2 != "" {
				p1Name, p2Name = n1, n2 // the feed's, for a submitted game
			}
			p1Rating, p2Rating := playerRatings(bs.feedAt(ctx, broadcast.Slug, feedHash), p1Name, p2Name)
			stat := ComputeGameStat(doc, p1Rating, p2Rating)
			statBytes, _ := MarshalGameStat(stat)
			if statBytes != nil {
				completedAt := row.CompletedAt
				if !completedAt.Valid {
					completedAt = pgtype.Timestamptz{Time: time.Now(), Valid: true}
				}
				_ = bs.queries.UpdateBroadcastGameStats(ctx, models.UpdateBroadcastGameStatsParams{
					GameUuid:    row.GameUuid,
					Stats:       statBytes,
					CompletedAt: completedAt,
				})
			}
		} else if len(doc.CurrentScores) >= 2 {
			liveScores[row.GameUuid] = [2]int32{doc.CurrentScores[0], doc.CurrentScores[1]}
		}
	}
	return liveScores
}

// feedKey produces a dedup key for a (division, round, table) tuple.
func feedKey(division string, round, table int) string {
	return fmt.Sprintf("%s|%d|%d", division, round, table)
}

// asStr safely converts a JSONB-extracted interface{} to string (COALESCE ensures
// it is never nil, but the type assertion is still required because pgx scans
// JSONB path expressions as interface{}).
func asStr(v interface{}) string {
	s, _ := v.(string)
	return s
}

// docPlayerNames returns the display names for players 0 and 1 from a GameDocument.
// doc.Players[0] is always the first-mover (the canonical "player 1").
func docPlayerNames(doc *ipc.GameDocument) (p1, p2 string) {
	name := func(i int) string {
		if i < len(doc.Players) {
			if n := doc.Players[i].RealName; n != "" {
				return n
			}
			return doc.Players[i].Nickname
		}
		return ""
	}
	return name(0), name(1)
}

// buildAnnotatedStat converts a broadcast_games row to a BroadcastGameStat proto.
func buildAnnotatedStat(row models.GetBroadcastGameStatsBySlugRow, liveScores map[string][2]int32) *pb.BroadcastGameStat {
	s := &pb.BroadcastGameStat{
		GameUuid:    row.GameUuid,
		Division:    row.Division,
		Round:       row.Round,
		TableNumber: row.TableNumber,
		Player1Name: asStr(row.Player1Name),
		Player2Name: asStr(row.Player2Name),
	}
	if row.Stats != nil {
		gs, err := UnmarshalGameStat(row.Stats)
		if err == nil {
			s.Player1Score = int32(gs.Player1Score)
			s.Player2Score = int32(gs.Player2Score)
			s.Winner = int32(gs.Winner)
			s.Player1Bingos = int32(gs.Player1Bingos)
			s.Player2Bingos = int32(gs.Player2Bingos)
			s.MaxPlayScore = int32(gs.MaxPlayScore)
			s.MaxPlayWord = gs.MaxPlayWord
			s.MoveCount = int32(gs.MoveCount)
			s.WalkOffBingo = gs.WalkOffBingo
			s.Player1Rating = int32(gs.Player1Rating)
			s.Player2Rating = int32(gs.Player2Rating)
		}
		if row.CompletedAt.Valid {
			s.CompletedAt = timestamppb.New(row.CompletedAt.Time)
		}
	} else if live, ok := liveScores[row.GameUuid]; ok {
		s.CurrentScore1 = live[0]
		s.CurrentScore2 = live[1]
	}
	return s
}

// playerRatingFromFeed looks up a player's rating by name in a FeedData.
func playerRatingFromFeed(fd *FeedData, name string) int {
	for _, p := range fd.Players {
		if p.Name == name {
			return p.Rating
		}
	}
	return 0
}

// playerRatings looks up two players' ratings in the feed by name.
func playerRatings(feed *parsedFeed, p1Name, p2Name string) (int, int) {
	if feed == nil {
		return 0, 0
	}
	var r1, r2 int
	for _, fd := range feed.divisions {
		for _, p := range fd.Players {
			if p.Name == p1Name {
				r1 = p.Rating
			}
			if p.Name == p2Name {
				r2 = p.Rating
			}
		}
	}
	return r1, r2
}

func (bs *BroadcastService) ClaimGame(ctx context.Context, req *connect.Request[pb.ClaimGameRequest]) (
	*connect.Response[pb.ClaimGameResponse], error) {

	u, err := apiserver.AuthUser(ctx, bs.userStore)
	if err != nil {
		return nil, err
	}

	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}

	// Verify user is an annotator.
	isAnnotator, err := bs.queries.IsBroadcastAnnotator(ctx, models.IsBroadcastAnnotatorParams{
		BroadcastID: broadcast.ID,
		UserID:      int32(u.ID),
	})
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	// Also allow directors to claim games.
	if !isAnnotator {
		isDir, err := bs.queries.IsBroadcastDirector(ctx, models.IsBroadcastDirectorParams{
			BroadcastID: broadcast.ID,
			UserID:      int32(u.ID),
		})
		if err != nil {
			return nil, apiserver.InternalErr(err)
		}
		if !isDir {
			return nil, apiserver.PermissionDenied("not an annotator or director of this broadcast")
		}
	}

	// Check this table/round/division isn't already claimed.
	existing, err := bs.queries.GetBroadcastGameByTableRound(ctx, models.GetBroadcastGameByTableRoundParams{
		BroadcastID: broadcast.ID,
		Division:    req.Msg.Division,
		Round:       req.Msg.Round,
		TableNumber: req.Msg.TableNumber,
	})
	if err == nil && existing.GameUuid != "" {
		// Already claimed — return existing game ID so the annotator can continue.
		return connect.NewResponse(&pb.ClaimGameResponse{GameId: existing.GameUuid}), nil
	}

	// Find the pairing from the feed to get player names.
	player1Name, player2Name, err := playerNamesForTable(bs.feed(ctx, broadcast.Slug), req.Msg.Division,
		int(req.Msg.Round), int(req.Msg.TableNumber))
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}

	// Build PlayerInfo for game creation.
	playersInfo := []*ipc.PlayerInfo{
		{Nickname: player1Name, FullName: player1Name, First: true},
		{Nickname: player2Name, FullName: player2Name, First: false},
	}

	// Create the annotated game document, bypassing the outstanding-games check.
	gameID, err := omgwords.CreateAnnotatedGameDocForBroadcast(
		ctx,
		u.UUID,
		playersInfo,
		broadcast.Lexicon,
		broadcast.BoardLayout,
		broadcast.LetterDistribution,
		ipc.ChallengeRule(broadcast.ChallengeRule),
		bs.cfg,
		bs.gameStore,
		bs.metadataStore,
		bs.gameEventChan,
	)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}

	// Record the claim in broadcast_games.
	if _, err := bs.queries.CreateBroadcastGame(ctx, models.CreateBroadcastGameParams{
		BroadcastID:     broadcast.ID,
		GameUuid:        gameID,
		Division:        req.Msg.Division,
		Round:           req.Msg.Round,
		TableNumber:     req.Msg.TableNumber,
		AnnotatorUserID: pgtype.Int4{Int32: int32(u.ID), Valid: true},
	}); err != nil {
		// Best effort: game was created, log the error but still return the game ID.
		log.Err(err).Str("gameID", gameID).Msg("record-broadcast-game-failed")
	} else {
		bs.addGamesToEvent(ctx, broadcast.ID, gameID)
	}

	bs.gamesChanged(ctx, broadcast.ID)
	bs.notifyBroadcastGamesUpdated(broadcast.Uuid.String(), broadcast.Slug)
	return connect.NewResponse(&pb.ClaimGameResponse{GameId: gameID}), nil
}

// addGamesToEvent puts a broadcast's games, gameID just added, in its event.
func (bs *BroadcastService) addGamesToEvent(ctx context.Context, broadcastID int32, gameID string) {
	if err := bs.queries.AddBroadcastGamesToEvent(ctx, broadcastID); err != nil {
		// The next game added puts it there.
		log.Err(err).Str("gameID", gameID).Msg("add-broadcast-game-to-event-failed")
	}
}

// UnclaimGame takes a game off a broadcast. One claimed there is deleted; one
// its annotator submitted is only taken off.
func (bs *BroadcastService) UnclaimGame(ctx context.Context, req *connect.Request[pb.UnclaimGameRequest]) (
	*connect.Response[pb.UnclaimGameResponse], error) {

	u, err := apiserver.AuthUser(ctx, bs.userStore)
	if err != nil {
		return nil, err
	}

	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}

	// Always fetch game info first — we need the UUID for the done-check and
	// also for the annotator permission check below.
	gameInfo, err := bs.queries.GetBroadcastGameAnnotatorInfo(ctx, models.GetBroadcastGameAnnotatorInfoParams{
		BroadcastID: broadcast.ID,
		Division:    req.Msg.Division,
		Round:       req.Msg.Round,
		TableNumber: req.Msg.TableNumber,
	})
	if err != nil {
		return nil, apiserver.NotFound("game not found")
	}

	submitted := gameInfo.Origin == originSubmitted

	// Refuse to unclaim a game whose annotation is already finished.
	if !submitted && gameInfo.GameUuid != "" && bs.isAnnotatedGameDone(ctx, gameInfo.GameUuid) {
		return nil, apiserver.InvalidArg("cannot unclaim a game that has already been fully annotated")
	}

	// Check permission: must be a director, OR the annotator of this specific game.
	isDir, err := bs.canDirect(ctx, u, broadcast.ID)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if !isDir {
		if !gameInfo.AnnotatorUserID.Valid || int32(u.ID) != gameInfo.AnnotatorUserID.Int32 {
			return nil, apiserver.PermissionDenied("not authorized to unclaim this game")
		}
	}

	gameUUID := gameInfo.GameUuid
	n, err := bs.queries.TakeGameOffBroadcast(ctx, models.TakeGameOffBroadcastParams{
		BroadcastID: broadcast.ID,
		GameUuid:    gameUUID,
	})
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if n == 0 {
		// Unclaimed or replaced just now. Either way it isn't ours to delete.
		return nil, apiserver.NotFound("game not found")
	}

	// Clean up the game document if one was created.
	if gameUUID != "" && !submitted {
		if err := bs.metadataStore.DeleteAnnotatedGame(ctx, gameUUID); err != nil {
			log.Err(err).Str("gameUUID", gameUUID).Msg("unclaim: failed to delete annotated game metadata")
		}
		if err := bs.metadataStore.RemoveGameFromAllCollections(ctx, gameUUID); err != nil {
			log.Err(err).Str("gameUUID", gameUUID).Msg("unclaim: failed to remove game from collections")
		}
		if err := bs.gameStore.DeleteDocument(ctx, gameUUID); err != nil {
			log.Err(err).Str("gameUUID", gameUUID).Msg("unclaim: failed to delete game document")
		}
	}

	bs.gamesChanged(ctx, broadcast.ID)
	bs.notifyBroadcastGamesUpdated(broadcast.Uuid.String(), broadcast.Slug)
	return connect.NewResponse(&pb.UnclaimGameResponse{}), nil
}

func (bs *BroadcastService) GetMyClaimedGames(ctx context.Context, req *connect.Request[pb.GetMyClaimedGamesRequest]) (
	*connect.Response[pb.GetMyClaimedGamesResponse], error) {

	u, err := apiserver.AuthUser(ctx, bs.userStore)
	if err != nil {
		return nil, err
	}

	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}

	limit := req.Msg.Limit
	if limit <= 0 {
		limit = 10
	}

	rows, err := bs.queries.GetMyClaimedGames(ctx, models.GetMyClaimedGamesParams{
		BroadcastID:     broadcast.ID,
		AnnotatorUserID: pgtype.Int4{Int32: int32(u.ID), Valid: true},
		Limit:           limit,
	})
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}

	games := make([]*pb.BroadcastRoundGame, 0, len(rows))
	for _, row := range rows {
		annotationDone := bs.isAnnotatedGameDone(ctx, row.GameUuid)
		games = append(games, &pb.BroadcastRoundGame{
			Round:             row.Round,
			TableNumber:       row.TableNumber,
			Player1Name:       asStr(row.Player1Name),
			Player2Name:       asStr(row.Player2Name),
			GameUuid:          row.GameUuid,
			Division:          row.Division,
			AnnotatorUsername: u.Username,
			AnnotationDone:    annotationDone,
		})
	}

	return connect.NewResponse(&pb.GetMyClaimedGamesResponse{Games: games}), nil
}

func (bs *BroadcastService) GetBroadcastGameContext(ctx context.Context, req *connect.Request[pb.GetBroadcastGameContextRequest]) (
	*connect.Response[pb.GetBroadcastGameContextResponse], error) {

	row, err := bs.queries.GetBroadcastGameByUUID(ctx, req.Msg.GameUuid)
	if err != nil {
		return nil, apiserver.NotFound("broadcast game not found")
	}

	// Find the first slot (if any) currently pointing at this game.
	slotName := ""
	slots, err := bs.queries.GetSlotsByGame(ctx, req.Msg.GameUuid)
	if err == nil && len(slots) > 0 {
		slotName = slots[0].SlotName
	}

	return connect.NewResponse(&pb.GetBroadcastGameContextResponse{
		BroadcastSlug:  row.BroadcastSlug,
		BroadcastName:  row.BroadcastName,
		Round:          row.Round,
		TableNumber:    row.TableNumber,
		Division:       row.Division,
		SlotName:       slotName,
		AnnotationDone: bs.isAnnotatedGameDone(ctx, row.GameUuid),
	}), nil
}

func (bs *BroadcastService) GetSlotCurrentGame(ctx context.Context, req *connect.Request[pb.GetSlotCurrentGameRequest]) (
	*connect.Response[pb.GetSlotCurrentGameResponse], error) {

	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	if _, err := bs.requireDirector(ctx, broadcast.ID); err != nil {
		return nil, err
	}

	row, err := bs.queries.GetSlotCurrentGame(ctx, models.GetSlotCurrentGameParams{
		Slug:     req.Msg.Slug,
		SlotName: req.Msg.SlotName,
	})
	if err != nil {
		return nil, apiserver.NotFound("slot not found")
	}

	resp := &pb.GetSlotCurrentGameResponse{
		GameUuid:    row.GameUuid,
		Player1Name: asStr(row.Player1Name),
		Player2Name: asStr(row.Player2Name),
		Division:    row.Division,
		Round:       row.Round,
		TableNumber: row.TableNumber,
	}
	if row.GameUuid != "" {
		resp.AnnotationDone = bs.isAnnotatedGameDone(ctx, row.GameUuid)
	}
	return connect.NewResponse(resp), nil
}

func (bs *BroadcastService) ListSlots(ctx context.Context, req *connect.Request[pb.ListSlotsRequest]) (
	*connect.Response[pb.ListSlotsResponse], error) {

	slug := req.Msg.Slug
	v, err := bs.version(ctx, slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	key := rpcCacheKey{slug: slug, version: v}
	resp, err := cachedFetch(ctx, bs.slotsCache, &bs.cacheSF, key, "slots:"+key.String(),
		"slots",
		func(ctx context.Context) (*pb.ListSlotsResponse, error) {
			return bs.computeListSlots(ctx, slug)
		})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

func (bs *BroadcastService) computeListSlots(ctx context.Context, slug string) (*pb.ListSlotsResponse, error) {
	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	rows, err := bs.queries.ListBroadcastSlots(ctx, int64(broadcast.ID))
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	slots := make([]*pb.BroadcastSlot, 0, len(rows))
	for _, row := range rows {
		slots = append(slots, &pb.BroadcastSlot{
			SlotName:        row.SlotName,
			Division:        row.Division,
			Round:           row.Round,
			TableNumber:     row.TableNumber,
			StreamSlotCount: int32(row.StreamSlotCount),
		})
	}
	return &pb.ListSlotsResponse{Slots: slots}, nil
}

func (bs *BroadcastService) CreateSlot(ctx context.Context, req *connect.Request[pb.CreateSlotRequest]) (
	*connect.Response[pb.CreateSlotResponse], error) {

	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	if _, err := bs.requireDirector(ctx, broadcast.ID); err != nil {
		return nil, err
	}
	if req.Msg.SlotName == "" {
		return nil, apiserver.InvalidArg("slot_name is required")
	}
	if req.Msg.Division == "" {
		return nil, apiserver.InvalidArg("division is required")
	}
	if req.Msg.Round <= 0 {
		return nil, apiserver.InvalidArg("round must be positive")
	}
	if req.Msg.TableNumber <= 0 {
		return nil, apiserver.InvalidArg("table_number must be positive")
	}

	if err := bs.queries.CreateBroadcastSlot(ctx, models.CreateBroadcastSlotParams{
		BroadcastID: int64(broadcast.ID),
		SlotName:    req.Msg.SlotName,
		Division:    req.Msg.Division,
		Round:       req.Msg.Round,
		TableNumber: req.Msg.TableNumber,
	}); err != nil {
		return nil, apiserver.InternalErr(err)
	}
	bs.gamesChanged(ctx, broadcast.ID)
	return connect.NewResponse(&pb.CreateSlotResponse{}), nil
}

func (bs *BroadcastService) AssignSlot(ctx context.Context, req *connect.Request[pb.AssignSlotRequest]) (
	*connect.Response[pb.AssignSlotResponse], error) {

	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	if _, err := bs.requireDirector(ctx, broadcast.ID); err != nil {
		return nil, err
	}
	if req.Msg.SlotName == "" {
		return nil, apiserver.InvalidArg("slot_name is required")
	}

	if err := bs.queries.UpdateBroadcastSlotTarget(ctx, models.UpdateBroadcastSlotTargetParams{
		BroadcastID: int64(broadcast.ID),
		SlotName:    req.Msg.SlotName,
		Division:    req.Msg.Division,
		Round:       req.Msg.Round,
		TableNumber: req.Msg.TableNumber,
	}); err != nil {
		return nil, apiserver.InternalErr(err)
	}

	bs.gamesChanged(ctx, broadcast.ID)
	bs.notifyBroadcastGamesUpdated(broadcast.Uuid.String(), broadcast.Slug)
	return connect.NewResponse(&pb.AssignSlotResponse{}), nil
}

func (bs *BroadcastService) DeleteSlot(ctx context.Context, req *connect.Request[pb.DeleteSlotRequest]) (
	*connect.Response[pb.DeleteSlotResponse], error) {

	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	if _, err := bs.requireDirector(ctx, broadcast.ID); err != nil {
		return nil, err
	}
	if req.Msg.SlotName == "" {
		return nil, apiserver.InvalidArg("slot_name is required")
	}

	if err := bs.queries.DeleteBroadcastSlot(ctx, models.DeleteBroadcastSlotParams{
		BroadcastID: int64(broadcast.ID),
		SlotName:    req.Msg.SlotName,
	}); err != nil {
		return nil, apiserver.InternalErr(err)
	}
	bs.gamesChanged(ctx, broadcast.ID)
	// Notify so OBS pages still open on this slot clear themselves. Without
	// this they never hear about the deletion at all, and sit frozen on the
	// last game the slot pointed at.
	bs.notifyBroadcastGamesUpdated(broadcast.Uuid.String(), broadcast.Slug)
	return connect.NewResponse(&pb.DeleteSlotResponse{}), nil
}

// ---------------------------------------------------------------------------
// Stream slots
//
// A stream slot is owned by a user and points at a broadcast slot. Its OBS URL
// carries only the owner's username, so it outlives any single broadcast:
// covering a different event is a re-point here rather than an edit in OBS.
// Pointing one at a broadcast requires directing that broadcast (requireDirector);
// listing, creating and deleting your own slots requires only authentication.
// ---------------------------------------------------------------------------

// maxStreamSlotsPerUser bounds how many permanent OBS URLs one account can mint.
const maxStreamSlotsPerUser = 10

// streamSlotNameRe keeps slot names URL-safe and unambiguous. Lowercase only:
// these are compared verbatim against a path segment, and a name differing only
// by case would silently 404.
var streamSlotNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

func (bs *BroadcastService) ListMyStreamSlots(ctx context.Context, req *connect.Request[pb.ListMyStreamSlotsRequest]) (
	*connect.Response[pb.ListMyStreamSlotsResponse], error) {

	u, err := apiserver.AuthUser(ctx, bs.userStore)
	if err != nil {
		return nil, err
	}
	rows, err := bs.queries.ListUserObsSlots(ctx, int64(u.ID))
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	slots := make([]*pb.StreamSlot, 0, len(rows))
	for _, row := range rows {
		slots = append(slots, &pb.StreamSlot{
			SlotName:            row.SlotName,
			TargetKind:          targetKindToProto(row.TargetKind),
			TargetBroadcastSlug: row.BroadcastSlug,
			TargetBroadcastName: row.BroadcastName,
			TargetSlotName:      row.TargetSlotName,
			Division:            row.Division,
			Round:               row.Round,
			TableNumber:         row.TableNumber,
			GameUuid:            row.GameUuid,
			Player1Name:         asStr(row.Player1Name),
			Player2Name:         asStr(row.Player2Name),
		})
	}
	return connect.NewResponse(&pb.ListMyStreamSlotsResponse{Slots: slots}), nil
}

func targetKindToProto(kind string) pb.StreamSlotTargetKind {
	switch kind {
	case targetKindBroadcastSlot:
		return pb.StreamSlotTargetKind_STREAM_SLOT_TARGET_KIND_BROADCAST_SLOT
	case targetKindLatestAnnotation:
		return pb.StreamSlotTargetKind_STREAM_SLOT_TARGET_KIND_LATEST_ANNOTATION
	default:
		return pb.StreamSlotTargetKind_STREAM_SLOT_TARGET_KIND_NONE
	}
}

func (bs *BroadcastService) CreateStreamSlot(ctx context.Context, req *connect.Request[pb.CreateStreamSlotRequest]) (
	*connect.Response[pb.CreateStreamSlotResponse], error) {

	u, err := apiserver.AuthUser(ctx, bs.userStore)
	if err != nil {
		return nil, err
	}
	if !streamSlotNameRe.MatchString(req.Msg.SlotName) {
		return nil, apiserver.InvalidArg(
			"slot name must be 1-32 characters of lowercase letters, numbers or dashes, and start with a letter or number")
	}
	count, err := bs.queries.CountUserObsSlots(ctx, int64(u.ID))
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if count >= maxStreamSlotsPerUser {
		return nil, apiserver.InvalidArg(
			fmt.Sprintf("you can have at most %d stream slots", maxStreamSlotsPerUser))
	}

	// Unlike CreateSlot, a name collision is surfaced rather than silently
	// ignored: the caller would otherwise think they minted a fresh URL.
	rows, err := bs.queries.CreateUserObsSlot(ctx, models.CreateUserObsSlotParams{
		UserID:   int64(u.ID),
		SlotName: req.Msg.SlotName,
	})
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if rows == 0 {
		return nil, apiserver.InvalidArg("you already have a stream slot with that name")
	}
	return connect.NewResponse(&pb.CreateStreamSlotResponse{}), nil
}

func (bs *BroadcastService) PointStreamSlot(ctx context.Context, req *connect.Request[pb.PointStreamSlotRequest]) (
	*connect.Response[pb.PointStreamSlotResponse], error) {

	u, err := apiserver.AuthUser(ctx, bs.userStore)
	if err != nil {
		return nil, err
	}
	if req.Msg.SlotName == "" {
		return nil, apiserver.InvalidArg("slot_name is required")
	}

	// Clearing (or following your own annotations) drops the broadcast target;
	// the OBS URL then renders the placeholder rather than 404ing, so a live
	// browser source stays intact through any re-point.
	var targetBroadcastID pgtype.Int8
	targetSlotName := ""
	targetKind := targetKindNone

	switch req.Msg.TargetKind {
	case pb.StreamSlotTargetKind_STREAM_SLOT_TARGET_KIND_BROADCAST_SLOT:
		if req.Msg.TargetBroadcastSlug == "" || req.Msg.TargetSlotName == "" {
			return nil, apiserver.InvalidArg(
				"target_broadcast_slug and target_slot_name are required for a broadcast-slot target")
		}
		broadcast, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.TargetBroadcastSlug)
		if err != nil {
			return nil, apiserver.NotFound("broadcast not found")
		}
		// Pointing at an event requires directing it. Reads are public either
		// way, so this is about not letting anyone list themselves as covering
		// someone else's broadcast.
		if _, err := bs.requireDirector(ctx, broadcast.ID); err != nil {
			return nil, err
		}
		targetBroadcastID = pgtype.Int8{Int64: int64(broadcast.ID), Valid: true}
		targetSlotName = req.Msg.TargetSlotName
		targetKind = targetKindBroadcastSlot

	case pb.StreamSlotTargetKind_STREAM_SLOT_TARGET_KIND_LATEST_ANNOTATION:
		// Needs no broadcast at all — this is the path for someone streaming
		// their own annotated games without ever creating a broadcast.
		targetKind = targetKindLatestAnnotation

	case pb.StreamSlotTargetKind_STREAM_SLOT_TARGET_KIND_NONE,
		pb.StreamSlotTargetKind_STREAM_SLOT_TARGET_KIND_UNSPECIFIED:
		targetKind = targetKindNone

	default:
		return nil, apiserver.InvalidArg("unknown target_kind")
	}

	rows, err := bs.queries.UpdateUserObsSlotTarget(ctx, models.UpdateUserObsSlotTargetParams{
		TargetKind:        targetKind,
		TargetBroadcastID: targetBroadcastID,
		TargetSlotName:    targetSlotName,
		UserID:            int64(u.ID),
		SlotName:          req.Msg.SlotName,
	})
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if rows == 0 {
		return nil, apiserver.NotFound("stream slot not found")
	}

	bs.notifyUserSlotUpdated(u.UUID)
	return connect.NewResponse(&pb.PointStreamSlotResponse{}), nil
}

func (bs *BroadcastService) DeleteStreamSlot(ctx context.Context, req *connect.Request[pb.DeleteStreamSlotRequest]) (
	*connect.Response[pb.DeleteStreamSlotResponse], error) {

	u, err := apiserver.AuthUser(ctx, bs.userStore)
	if err != nil {
		return nil, err
	}
	if req.Msg.SlotName == "" {
		return nil, apiserver.InvalidArg("slot_name is required")
	}
	if _, err := bs.queries.DeleteUserObsSlot(ctx, models.DeleteUserObsSlotParams{
		UserID:   int64(u.ID),
		SlotName: req.Msg.SlotName,
	}); err != nil {
		return nil, apiserver.InternalErr(err)
	}
	bs.notifyUserSlotUpdated(u.UUID)
	return connect.NewResponse(&pb.DeleteStreamSlotResponse{}), nil
}

// notifyUserSlotUpdated tells live OBS streams that one of this user's stream
// slots was re-pointed, so they re-resolve their target. Unlike a broadcast
// slot, a stream slot can move to a *different* broadcast, so the OBS handler
// has to swap its broadcast-level subscription too; the payload is unused.
func (bs *BroadcastService) notifyUserSlotUpdated(userUUID string) {
	if bs.natsConn == nil {
		return
	}
	if err := bs.natsConn.Publish(NatsUserSlotSubjectPrefix+userUUID, nil); err != nil {
		log.Err(err).Str("user_uuid", userUUID).Msg("user-slot-updated-publish-failed")
	}
}

func (bs *BroadcastService) UpdateBroadcast(ctx context.Context, req *connect.Request[pb.UpdateBroadcastRequest]) (
	*connect.Response[pb.UpdateBroadcastResponse], error) {

	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}

	u, err := bs.requireDirector(ctx, broadcast.ID)
	if err != nil {
		return nil, err
	}

	feedURL, format := req.Msg.BroadcastUrl, req.Msg.BroadcastUrlFormat
	if broadcast.BroadcastUrlFormat == formatWooglesTournament {
		// It stays its tournament's.
		feedURL, format = broadcast.BroadcastUrl, broadcast.BroadcastUrlFormat
	} else if _, err := NewFeedParser(format); err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	} else if feedURL != broadcast.BroadcastUrl || format != broadcast.BroadcastUrlFormat {
		// Our server reads whatever address this is, so directing the
		// broadcast isn't enough.
		allowed, err := rbac.HasPermission(ctx, bs.queries, u.ID, rbac.CanCreateBroadcasts)
		if err != nil {
			return nil, apiserver.InternalErr(err)
		}
		if !allowed {
			return nil, apiserver.PermissionDenied("not permitted to change where the feed comes from")
		}
		if err := checkFeedURL(feedURL); err != nil {
			return nil, err
		}
	}

	if err := bs.queries.UpdateBroadcast(ctx, models.UpdateBroadcastParams{
		Slug:                broadcast.Slug, // as stored; the request's may differ in case
		Name:                req.Msg.Name,
		Description:         pgtype.Text{String: req.Msg.Description, Valid: req.Msg.Description != ""},
		BroadcastUrl:        feedURL,
		BroadcastUrlFormat:  format,
		PollIntervalSeconds: req.Msg.PollIntervalSeconds,
		PollStartTime:       pgTimestamptz(req.Msg.PollStartTime),
		PollEndTime:         pgTimestamptz(req.Msg.PollEndTime),
		Lexicon:             req.Msg.Lexicon,
		BoardLayout:         req.Msg.BoardLayout,
		LetterDistribution:  req.Msg.LetterDistribution,
		ChallengeRule:       req.Msg.ChallengeRule,
		Active:              req.Msg.Active,
	}); err != nil {
		return nil, apiserver.InternalErr(err)
	}

	return connect.NewResponse(&pb.UpdateBroadcastResponse{}), nil
}

func (bs *BroadcastService) AddBroadcastDirectors(ctx context.Context, req *connect.Request[pb.AddBroadcastDirectorsRequest]) (
	*connect.Response[pb.AddBroadcastDirectorsResponse], error) {

	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	if _, err := bs.requireDirector(ctx, broadcast.ID); err != nil {
		return nil, err
	}

	for _, username := range req.Msg.Usernames {
		target, err := bs.userStore.Get(ctx, username)
		if err != nil {
			return nil, apiserver.InvalidArg("user not found: " + username)
		}
		if err := bs.queries.AddBroadcastDirector(ctx, models.AddBroadcastDirectorParams{
			BroadcastID: broadcast.ID,
			UserID:      int32(target.ID),
		}); err != nil {
			return nil, apiserver.InternalErr(err)
		}
	}
	return connect.NewResponse(&pb.AddBroadcastDirectorsResponse{}), nil
}

func (bs *BroadcastService) RemoveBroadcastDirectors(ctx context.Context, req *connect.Request[pb.RemoveBroadcastDirectorsRequest]) (
	*connect.Response[pb.RemoveBroadcastDirectorsResponse], error) {

	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	if _, err := bs.requireDirector(ctx, broadcast.ID); err != nil {
		return nil, err
	}

	for _, username := range req.Msg.Usernames {
		target, err := bs.userStore.Get(ctx, username)
		if err != nil {
			continue // ignore not found — idempotent
		}
		bs.queries.RemoveBroadcastDirector(ctx, models.RemoveBroadcastDirectorParams{
			BroadcastID: broadcast.ID,
			UserID:      int32(target.ID),
		})
	}
	return connect.NewResponse(&pb.RemoveBroadcastDirectorsResponse{}), nil
}

func (bs *BroadcastService) AddBroadcastAnnotators(ctx context.Context, req *connect.Request[pb.AddBroadcastAnnotatorsRequest]) (
	*connect.Response[pb.AddBroadcastAnnotatorsResponse], error) {

	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	if _, err := bs.requireDirector(ctx, broadcast.ID); err != nil {
		return nil, err
	}

	for _, username := range req.Msg.Usernames {
		target, err := bs.userStore.Get(ctx, username)
		if err != nil {
			return nil, apiserver.InvalidArg("user not found: " + username)
		}
		if err := bs.queries.AddBroadcastAnnotator(ctx, models.AddBroadcastAnnotatorParams{
			BroadcastID: broadcast.ID,
			UserID:      int32(target.ID),
		}); err != nil {
			return nil, apiserver.InternalErr(err)
		}
	}
	return connect.NewResponse(&pb.AddBroadcastAnnotatorsResponse{}), nil
}

func (bs *BroadcastService) RemoveBroadcastAnnotators(ctx context.Context, req *connect.Request[pb.RemoveBroadcastAnnotatorsRequest]) (
	*connect.Response[pb.RemoveBroadcastAnnotatorsResponse], error) {

	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	if _, err := bs.requireDirector(ctx, broadcast.ID); err != nil {
		return nil, err
	}

	for _, username := range req.Msg.Usernames {
		target, err := bs.userStore.Get(ctx, username)
		if err != nil {
			continue
		}
		bs.queries.RemoveBroadcastAnnotator(ctx, models.RemoveBroadcastAnnotatorParams{
			BroadcastID: broadcast.ID,
			UserID:      int32(target.ID),
		})
	}
	return connect.NewResponse(&pb.RemoveBroadcastAnnotatorsResponse{}), nil
}

func (bs *BroadcastService) GetActiveBroadcasts(ctx context.Context, req *connect.Request[pb.GetActiveBroadcastsRequest]) (
	*connect.Response[pb.GetActiveBroadcastsResponse], error) {

	rows, err := bs.queries.GetActiveBroadcasts(ctx)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}

	broadcasts := make([]*pb.Broadcast, 0, len(rows))
	for _, row := range rows {
		b := broadcastRowToProto(
			row.ID, row.Uuid, row.Slug, row.Name,
			row.Description, row.BroadcastUrl, row.BroadcastUrlFormat,
			row.PollIntervalSeconds, row.PollStartTime, row.PollEndTime,
			row.Lexicon, row.BoardLayout, row.LetterDistribution, row.ChallengeRule,
			row.Active, row.CreatedAt, row.CreatorUsername,
		)
		b.CurrentRound = row.FeedCurrentRound
		b.Announced = row.Announced
		broadcasts = append(broadcasts, b)
	}

	return connect.NewResponse(&pb.GetActiveBroadcastsResponse{Broadcasts: broadcasts}), nil
}

func (bs *BroadcastService) GetAllBroadcasts(ctx context.Context, req *connect.Request[pb.GetAllBroadcastsRequest]) (
	*connect.Response[pb.GetAllBroadcastsResponse], error) {

	rows, err := bs.queries.GetAllBroadcasts(ctx)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}

	broadcasts := make([]*pb.Broadcast, 0, len(rows))
	for _, row := range rows {
		b := broadcastRowToProto(
			row.ID, row.Uuid, row.Slug, row.Name,
			row.Description, row.BroadcastUrl, row.BroadcastUrlFormat,
			row.PollIntervalSeconds, row.PollStartTime, row.PollEndTime,
			row.Lexicon, row.BoardLayout, row.LetterDistribution, row.ChallengeRule,
			row.Active, row.CreatedAt, row.CreatorUsername,
		)
		b.CurrentRound = row.FeedCurrentRound
		b.Announced = row.Announced
		broadcasts = append(broadcasts, b)
	}

	return connect.NewResponse(&pb.GetAllBroadcastsResponse{Broadcasts: broadcasts}), nil
}

func (bs *BroadcastService) TriggerPoll(ctx context.Context, req *connect.Request[pb.TriggerPollRequest]) (
	*connect.Response[pb.TriggerPollResponse], error) {

	broadcast, err := bs.queries.GetBroadcastBySlug(ctx, req.Msg.Slug)
	if err != nil {
		return nil, apiserver.NotFound("broadcast not found")
	}
	if _, err := bs.requireDirector(ctx, broadcast.ID); err != nil {
		return nil, err
	}

	changed, err := bs.pollBroadcast(ctx, broadcast.ID, broadcast.Uuid.String(), broadcast.Slug, broadcast.BroadcastUrl, broadcast.BroadcastUrlFormat)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}

	return connect.NewResponse(&pb.TriggerPollResponse{DataChanged: changed}), nil
}

// ---- helpers ----

func playerNamesForTable(feed *parsedFeed, division string, round, tableNumber int) (string, string, error) {
	fd := feed.division(division)
	if fd == nil {
		return "", "", fmt.Errorf("feed data not available")
	}
	pairings := GetRoundPairings(fd, round)
	for _, p := range pairings {
		if p.TableNumber == tableNumber {
			return p.Player1Name, p.Player2Name, nil
		}
	}
	return "", "", fmt.Errorf("no pairing found for round %d table %d", round, tableNumber)
}

// notifyBroadcastGamesUpdated publishes a BROADCAST_GAMES_UPDATED NATS event
// when annotation state changes (claim/unclaim), so viewers refetch game rows.
func (bs *BroadcastService) notifyBroadcastGamesUpdated(broadcastUUID, slug string) {
	if bs.natsConn == nil {
		return
	}
	evt := entity.WrapEvent(&ipc.BroadcastGamesUpdatedEvent{
		Slug: slug,
	}, ipc.MessageType_BROADCAST_GAMES_UPDATED)
	bts, err := evt.Serialize()
	if err != nil {
		log.Err(err).Str("slug", slug).Msg("broadcast-games-updated-serialize-failed")
		return
	}
	if err := bs.natsConn.Publish(NatsBroadcastSubjectPrefix+broadcastUUID, bts); err != nil {
		log.Err(err).Str("slug", slug).Msg("broadcast-games-updated-publish-failed")
	}
}

// HandleAnnotatedGameDone is the AnnotatedGameDoneHook wired from OMGWordsService.
// It computes per-game stats, persists them to broadcast_games.stats, and
// emits BROADCAST_GAMES_UPDATED so viewers re-fetch.
func (bs *BroadcastService) HandleAnnotatedGameDone(ctx context.Context, gameUUID string) {
	row, err := bs.queries.GetBroadcastGameByUUID(ctx, gameUUID)
	if err != nil {
		// Game is not part of any broadcast — normal case, ignore.
		return
	}

	doc, err := bs.gameStore.GetDocument(ctx, gameUUID)
	if err != nil {
		log.Err(err).Str("game_uuid", gameUUID).Msg("broadcast-stats: failed to load game document")
		return
	}

	p1Name, p2Name := docPlayerNames(doc)
	if row.FeedPlayer1 != "" {
		p1Name, p2Name = row.FeedPlayer1, row.FeedPlayer2
	}
	p1Rating, p2Rating := playerRatings(bs.feed(ctx, row.BroadcastSlug), p1Name, p2Name)

	stat := ComputeGameStat(doc, p1Rating, p2Rating)
	statBytes, err := MarshalGameStat(stat)
	if err != nil {
		log.Err(err).Str("game_uuid", gameUUID).Msg("broadcast-stats: marshal failed")
		return
	}

	now := pgtype.Timestamptz{Time: time.Now(), Valid: true}
	if err := bs.queries.UpdateBroadcastGameStats(ctx, models.UpdateBroadcastGameStatsParams{
		GameUuid:    gameUUID,
		Stats:       statBytes,
		CompletedAt: now,
	}); err != nil {
		log.Err(err).Str("game_uuid", gameUUID).Msg("broadcast-stats: db write failed")
		return
	}

	bs.gamesChanged(ctx, row.BroadcastID)
	bs.notifyBroadcastGamesUpdated(row.BroadcastUuid.String(), row.BroadcastSlug)
}

func feedDataToProto(fd *FeedData) ([]*pb.BroadcastPlayer, int32) {
	players := make([]*pb.BroadcastPlayer, 0, len(fd.Players))
	for _, p := range fd.Players {
		stats := computePlayerStats(p, fd.Players)
		players = append(players, &pb.BroadcastPlayer{
			PlayerId:    int32(p.ID),
			Name:        p.Name,
			Rating:      int32(p.Rating),
			Wins:        stats.wins,
			Losses:      stats.losses,
			Spread:      int32(stats.spread),
			GamesPlayed: int32(stats.gamesPlayed),
		})
	}
	// Sort by wins desc, then spread desc.
	for i := 1; i < len(players); i++ {
		for j := i; j > 0; j-- {
			a, b := players[j-1], players[j]
			if b.Wins > a.Wins || (b.Wins == a.Wins && b.Spread > a.Spread) {
				players[j-1], players[j] = players[j], players[j-1]
			} else {
				break
			}
		}
	}

	return players, int32(fd.TotalRounds)
}

type playerStats struct {
	wins        float64
	losses      float64
	spread      int
	gamesPlayed int
}

func computePlayerStats(p FeedPlayer, allPlayers []FeedPlayer) playerStats {
	if r := p.Record; r != nil {
		return playerStats{wins: r.Wins, losses: r.Losses, spread: r.Spread, gamesPlayed: r.Played}
	}
	var s playerStats
	for r := 0; r < len(p.Scores); r++ {
		if r >= len(p.Pairings) {
			continue
		}
		score := p.Scores[r]
		oppID := p.Pairings[r]
		if oppID == 0 && score == 0 {
			continue // unplayed
		}
		s.gamesPlayed++
		if oppID == 0 {
			if score < 0 {
				s.losses++
				s.spread += score
			} else {
				s.wins++
				s.spread += score
			}
			continue
		}
		opp := findPlayer(allPlayers, oppID)
		if opp == nil || r >= len(opp.Scores) {
			continue
		}
		oppScore := opp.Scores[r]
		s.spread += score - oppScore
		switch {
		case score > oppScore:
			s.wins++
		case score < oppScore:
			s.losses++
		default:
			s.wins += 0.5
			s.losses += 0.5
		}
	}
	return s
}

func broadcastRowToProto(
	_ int32, uid uuid.UUID, slug, name string,
	description pgtype.Text,
	broadcastURL, broadcastURLFormat string,
	pollInterval int32,
	pollStart, pollEnd pgtype.Timestamptz,
	lexicon, boardLayout, letterDist string,
	challengeRule int32,
	active bool,
	createdAt pgtype.Timestamptz,
	creatorUsername string,
) *pb.Broadcast {
	b := &pb.Broadcast{
		Uuid:                uid.String(),
		Slug:                slug,
		Name:                name,
		BroadcastUrl:        broadcastURL,
		BroadcastUrlFormat:  broadcastURLFormat,
		PollIntervalSeconds: pollInterval,
		Lexicon:             lexicon,
		BoardLayout:         boardLayout,
		LetterDistribution:  letterDist,
		ChallengeRule:       challengeRule,
		Active:              active,
	}
	if description.Valid {
		b.Description = description.String
	}
	if creatorUsername != "" {
		b.CreatorUsername = creatorUsername
	}
	if pollStart.Valid {
		b.PollStartTime = timestamppb.New(pollStart.Time)
	}
	if pollEnd.Valid {
		b.PollEndTime = timestamppb.New(pollEnd.Time)
	}
	if createdAt.Valid {
		b.CreatedAt = timestamppb.New(createdAt.Time)
	}
	return b
}

func pgTimestamptz(ts *timestamppb.Timestamp) pgtype.Timestamptz {
	if ts == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: ts.AsTime(), Valid: true}
}

// GameIsDone is a helper used by GetBroadcastGames to check annotation status.
// It wraps the metadataStore call so service.go stays clean.
func (bs *BroadcastService) isAnnotatedGameDone(ctx context.Context, gameUUID string) bool {
	done, err := bs.metadataStore.GameIsDone(ctx, gameUUID)
	if err != nil {
		return false
	}
	return done
}
