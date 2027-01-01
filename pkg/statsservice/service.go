// Package statsservice answers questions about finished rated games from the
// stats database (docs/stats_redesign_plan.md, docs/clickhouse_runbook.md).
//
// The database is small, so every query here either reads one player's rows
// (the tables are sorted by player), looks at a bounded span of time, or is a
// leaderboard cached for an hour. FINAL, which leaves out rows since
// replaced, is only used with a player.
package statsservice

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"time"

	"connectrpc.com/connect"
	"github.com/hashicorp/golang-lru/v2/expirable"
	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog/log"
	"golang.org/x/sync/singleflight"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/mod"
	"github.com/woogles-io/liwords/pkg/stores/clickhouse"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/pkg/user"
	ms "github.com/woogles-io/liwords/rpc/api/proto/mod_service"
	pb "github.com/woogles-io/liwords/rpc/api/proto/stats_service"
)

const (
	// maxQueries is how many requests may query the database at once, and
	// maxWait how long another waits for its turn before it is refused.
	maxQueries = 3
	maxWait    = 3 * time.Second

	allTimeTTL     = 10 * time.Minute
	leaderboardTTL = time.Hour
	usersTTL       = 10 * time.Minute
)

// Settings are the site settings the service reads. The config store
// implements it.
type Settings interface {
	StatsMinOpponentScore(ctx context.Context, def int) (int, error)
}

// Service is the StatsService.
type Service struct {
	users    user.Store
	q        *models.Queries
	ch       *clickhouse.DB // nil if there is no stats database
	settings Settings

	slots  chan struct{}
	flight singleflight.Group
	// Answers that take a while: all-time stats, and leaderboards.
	allTime      *expirable.LRU[string, proto.Message]
	leaderboards *expirable.LRU[string, proto.Message]
	names        *expirable.LRU[uint32, playerInfo]
	bots         *expirable.LRU[struct{}, []uint32]

	now func() time.Time
}

// New makes a StatsService. ch should be the reader, whose queries have time
// and memory limits; nil means every call says stats are unavailable.
func New(users user.Store, q *models.Queries, ch *clickhouse.DB, settings Settings) *Service {
	return &Service{
		users: users, q: q, ch: ch, settings: settings,
		slots:        make(chan struct{}, maxQueries),
		allTime:      expirable.NewLRU[string, proto.Message](500, nil, allTimeTTL),
		leaderboards: expirable.NewLRU[string, proto.Message](200, nil, leaderboardTTL),
		names:        expirable.NewLRU[uint32, playerInfo](20000, nil, usersTTL),
		bots:         expirable.NewLRU[struct{}, []uint32](1, nil, time.Hour),
		now:          time.Now,
	}
}

var errUnavailable = connect.NewError(connect.CodeUnavailable, errors.New("stats are not available right now; try again later"))

// acquire takes one of the query slots, and returns what gives it back.
func (s *Service) acquire(ctx context.Context) (func(), error) {
	if s.ch == nil {
		return nil, errUnavailable
	}
	t := time.NewTimer(maxWait)
	defer t.Stop()
	select {
	case s.slots <- struct{}{}:
		return func() { <-s.slots }, nil
	case <-t.C:
		log.Warn().Msg("stats-busy")
		return nil, errUnavailable
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// failed turns a query's error into the caller's. The database's own words
// stay in the log.
func failed(ctx context.Context, what string, err error) error {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return ce
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	log.Err(err).Str("query", what).Msg("stats-query-failed")
	return errUnavailable
}

// cached returns the kept answer for key, or computes it, once however many
// ask at the same time. It goes on if the first to ask goes away.
func cached[T proto.Message](ctx context.Context, s *Service, cache *expirable.LRU[string, proto.Message],
	key string, compute func(context.Context) (T, error)) (T, error) {

	var zero T
	if v, ok := cache.Get(key); ok {
		return v.(T), nil
	}
	v, err, _ := s.flight.Do(key, func() (any, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		v, err := compute(ctx)
		if err == nil {
			cache.Add(key, v)
		}
		return v, err
	})
	if err != nil {
		return zero, err
	}
	return v.(T), nil
}

// login fails for a caller who isn't logged in (by session or API key).
func (s *Service) login(ctx context.Context) error {
	_, err := s.loggedIn(ctx)
	return err
}

func (s *Service) loggedIn(ctx context.Context) (*entity.User, error) {
	u, err := apiserver.AuthUser(ctx, s.users)
	if err != nil {
		return nil, apiserver.Unauthenticated("log in to see this")
	}
	return u, nil
}

// subject is a player whose stats are asked for.
type subject struct {
	user *entity.User
	id   uint32
	// since is when a moderator last reset their stats; the epoch if never.
	since time.Time
}

func (p *subject) proto() *pb.Player {
	return &pb.Player{UserId: p.user.UUID, Username: p.user.Username, IsBot: p.user.IsBot}
}

// subject finds a player by name. A suspended account's stats are hidden, as
// its profile is.
func (s *Service) subject(ctx context.Context, username string) (*subject, error) {
	if username == "" {
		return nil, apiserver.InvalidArg("a username is needed")
	}
	u, err := s.users.Get(ctx, username)
	if err != nil {
		return nil, apiserver.NotFound("user not found")
	}
	banned, _ := mod.ActionExists(ctx, s.users, u.UUID, true, []ms.ModActionType{ms.ModActionType_SUSPEND_ACCOUNT})
	if banned {
		return nil, apiserver.NotFound("user not found")
	}
	p := &subject{user: u, id: uint32(u.ID), since: time.Unix(0, 0)}
	reset, err := s.q.GetStatsResetTime(ctx, int64(u.ID))
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if reset.Valid {
		p.since = reset.Time
	}
	return p, nil
}

// playerInfo is a player's name, by users.id.
type playerInfo struct {
	player *pb.Player
	hidden bool // suspended
}

// players looks up the names of users.
func (s *Service) players(ctx context.Context, ids ...uint32) (map[uint32]playerInfo, error) {
	out := make(map[uint32]playerInfo, len(ids))
	var missing []int32
	for _, id := range ids {
		if _, ok := out[id]; ok {
			continue
		}
		if p, ok := s.names.Get(id); ok {
			out[id] = p
			continue
		}
		out[id] = playerInfo{player: &pb.Player{}, hidden: true}
		missing = append(missing, int32(id))
	}
	if len(missing) == 0 {
		return out, nil
	}
	rows, err := s.q.GetStatsUsers(ctx, missing)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		p := playerInfo{hidden: r.Hidden,
			player: &pb.Player{UserId: r.Uuid, Username: r.Username, IsBot: r.IsBot}}
		out[uint32(r.ID)] = p
		s.names.Add(uint32(r.ID), p)
	}
	return out, nil
}

// botIDs are the bots' users.id.
func (s *Service) botIDs(ctx context.Context) ([]uint32, error) {
	if ids, ok := s.bots.Get(struct{}{}); ok {
		return ids, nil
	}
	rows, err := s.q.GetBotIDs(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]uint32, len(rows))
	for i, id := range rows {
		ids[i] = uint32(id)
	}
	s.bots.Add(struct{}{}, ids)
	return ids, nil
}

// A pool is a lexicon, variant and time control, like CSW19.classic.regular.
var poolShape = regexp.MustCompile(`^[A-Za-z0-9_]{1,20}\.[a-z_]{1,20}\.[a-z_]{1,20}$`)

// checkPool turns away what can't be a pool, before it costs a query and a
// place in the cache. No pool is fine; callers that need one check for it.
func checkPool(pool string) error {
	if pool != "" && !poolShape.MatchString(pool) {
		return apiserver.InvalidArg("no such pool")
	}
	return nil
}

// gameRow is one player's side of a game.
type gameRow struct {
	UserID     uint32    `ch:"user_id"`
	GameUUID   string    `ch:"game_uuid"`
	EndedAt    time.Time `ch:"ended_at"`
	Score      int16     `ch:"score"`
	OppScore   int16     `ch:"opp_score"`
	OpponentID uint32    `ch:"opponent_id"`
	RatingKey  string    `ch:"rating_key"`
	Lexicon    string    `ch:"lexicon"`
	Result     string    `ch:"result"`
}

const gameColumns = `user_id, game_uuid, ended_at, score, opp_score, opponent_id, rating_key, lexicon, toString(result) AS result`

func (g *gameRow) proto(names map[uint32]playerInfo) *pb.GameRef {
	return &pb.GameRef{GameId: g.GameUUID, Score: int32(g.Score), OpponentScore: int32(g.OppScore),
		Opponent: names[g.OpponentID].player, EndedAt: timestamppb.New(g.EndedAt),
		Pool: g.RatingKey, Lexicon: g.Lexicon, Result: g.Result}
}

// num makes a mean of nothing, which is NaN, 0.
func num(f float64) float64 {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return f
}

func share(n, of uint64) float64 {
	if of == 0 {
		return 0
	}
	return float64(n) / float64(of)
}

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

func cacheKey(what string, parts ...any) string {
	return what + fmt.Sprintf("%#v", parts)
}
