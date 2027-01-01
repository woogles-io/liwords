package statsservice

import (
	"context"
	"math"
	"sort"
	"time"

	"connectrpc.com/connect"
	"github.com/rs/zerolog/log"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/gameplay"
	"github.com/woogles-io/liwords/pkg/stores/models"
	pb "github.com/woogles-io/liwords/rpc/api/proto/stats_service"
)

const (
	leaderboardSize = 50
	// defaultMinOpponentScore applies unless the site setting
	// (config:stats-min-opponent-score) or the request says otherwise.
	defaultMinOpponentScore = 200
	// The rating board is for people who still play.
	ratingBoardDays  = 90
	ratingBoardGames = 20
)

func (s *Service) GetLeaderboard(ctx context.Context, r *connect.Request[pb.LeaderboardRequest],
) (*connect.Response[pb.LeaderboardResponse], error) {
	m := r.Msg
	if err := checkPool(m.Pool); err != nil {
		return nil, err
	}
	var resp *pb.LeaderboardResponse
	var err error
	switch m.Kind {
	case pb.LeaderboardKind_RATING:
		if m.Pool == "" {
			return nil, apiserver.InvalidArg("a pool is needed")
		}
		resp, err = cached(ctx, s, s.leaderboards, cacheKey("rating", m.Pool),
			func(ctx context.Context) (*pb.LeaderboardResponse, error) { return s.ratingBoard(ctx, m.Pool) })
	case pb.LeaderboardKind_HIGH_GAME, pb.LeaderboardKind_HIGH_PLAY:
		minOpp, serr := s.settings.StatsMinOpponentScore(ctx, defaultMinOpponentScore)
		if serr != nil {
			log.Err(serr).Msg("stats-min-opponent-score")
			minOpp = defaultMinOpponentScore
		}
		if m.MinOpponentScore != nil {
			// In steps, so that odd numbers can't get around the cache.
			minOpp = min(max(int(*m.MinOpponentScore), 0), 500) / 50 * 50
		}
		resp, err = cached(ctx, s, s.leaderboards,
			cacheKey("score", m.Kind, m.Pool, m.Period, m.IncludeBotGames, minOpp),
			func(ctx context.Context) (*pb.LeaderboardResponse, error) { return s.scoreBoard(ctx, m, minOpp) })
	default:
		return nil, apiserver.InvalidArg("no such leaderboard")
	}
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

func (s *Service) scoreBoard(ctx context.Context, m *pb.LeaderboardRequest, minOpp int) (*pb.LeaderboardResponse, error) {
	release, err := s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	by := `score`
	if m.Kind == pb.LeaderboardKind_HIGH_PLAY {
		by = `high_turn`
	}
	where := `NOT is_bot AND phony_points = 0 AND challenge_rule != 'triple' AND opp_score >= ?`
	args := []any{minOpp}
	if m.Pool != "" {
		where += ` AND rating_key = ?`
		args = append(args, m.Pool)
	} else {
		where += ` AND variant = 'classic'`
	}
	if !m.IncludeBotGames {
		where += ` AND NOT opponent_is_bot`
	}
	now := s.now().UTC()
	switch m.Period {
	case pb.LeaderboardPeriod_THIS_YEAR:
		where += ` AND ended_at >= ?`
		args = append(args, time.Date(now.Year(), 1, 1, 0, 0, 0, 0, time.UTC))
	case pb.LeaderboardPeriod_THIS_MONTH:
		where += ` AND ended_at >= ?`
		args = append(args, time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC))
	}
	var rows []struct {
		gameRow
		HighTurn     int16  `ch:"high_turn"`
		HighTurnWord string `ch:"high_turn_word"`
	}
	// Each player's best, of the best few thousand: keeping only those bounds
	// the sort. More than are shown, since suspended players are left out.
	if err := s.ch.Select(ctx, &rows, `SELECT * FROM (
			SELECT `+gameColumns+`, high_turn, high_turn_word FROM player_games
			WHERE `+where+` ORDER BY `+by+` DESC, ended_at, game_uuid LIMIT 5000
		) ORDER BY `+by+` DESC, ended_at, game_uuid LIMIT 1 BY user_id LIMIT 100`, args...); err != nil {
		return nil, failed(ctx, "score-board", err)
	}
	var ids []uint32
	for i := range rows {
		ids = append(ids, rows[i].UserID, rows[i].OpponentID)
	}
	names, err := s.players(ctx, ids...)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	resp := &pb.LeaderboardResponse{MinOpponentScore: int32(minOpp), UpdatedAt: timestamppb.New(now)}
	for i := range rows {
		row := &rows[i]
		p := names[row.UserID]
		if p.hidden || len(resp.Entries) == leaderboardSize {
			continue
		}
		e := &pb.LeaderboardEntry{Player: p.player, Value: int32(row.Score), Game: row.proto(names)}
		if m.Kind == pb.LeaderboardKind_HIGH_PLAY {
			e.Value, e.Word = int32(row.HighTurn), row.HighTurnWord
		}
		resp.Entries = append(resp.Entries, e)
	}
	return resp, nil
}

// ratingBoard ranks the people who play a pool by the ratings they have now,
// which are Postgres's; the stats database says who plays it.
func (s *Service) ratingBoard(ctx context.Context, pool string) (*pb.LeaderboardResponse, error) {
	now := s.now().UTC()
	var active []struct {
		UserID uint32 `ch:"user_id"`
		Games  uint64 `ch:"games"`
	}
	release, err := s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	err = s.ch.Select(ctx, &active, `SELECT user_id, uniqExact(game_uuid) AS games FROM player_games
		WHERE ended_at >= ? AND rating_key = ? AND NOT is_bot AND game_events >= `+minEvents+`
		GROUP BY user_id HAVING games >= ?`, now.AddDate(0, 0, -ratingBoardDays), pool, ratingBoardGames)
	release()
	if err != nil {
		return nil, failed(ctx, "active-players", err)
	}
	games := make(map[uint32]uint64, len(active))
	ids := make([]int32, len(active))
	for i, a := range active {
		games[a.UserID], ids[i] = a.Games, int32(a.UserID)
	}
	ratings, err := s.q.GetPoolRatings(ctx, models.GetPoolRatingsParams{Pool: pool, Ids: ids})
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	system := gameplay.LiveRatingSystem(ctx)
	kept := ratings[:0]
	for _, r := range ratings {
		aged := system.Aged(entity.SingleRating{Rating: r.Rating, RatingDeviation: r.Deviation,
			Volatility: r.Volatility, LastGameTimestamp: int64(r.LastGame)}, now.Unix())
		if system.Established(aged) {
			kept = append(kept, r)
		}
	}
	sort.Slice(kept, func(i, j int) bool {
		if kept[i].Rating != kept[j].Rating {
			return kept[i].Rating > kept[j].Rating
		}
		return kept[i].UserID < kept[j].UserID
	})
	if len(kept) > 2*leaderboardSize {
		kept = kept[:2*leaderboardSize]
	}
	top := make([]uint32, len(kept))
	for i, r := range kept {
		top[i] = uint32(r.UserID)
	}
	names, err := s.players(ctx, top...)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	resp := &pb.LeaderboardResponse{UpdatedAt: timestamppb.New(now)}
	for _, r := range kept {
		p := names[uint32(r.UserID)]
		if p.hidden || len(resp.Entries) == leaderboardSize {
			continue
		}
		resp.Entries = append(resp.Entries, &pb.LeaderboardEntry{Player: p.player,
			Value: int32(math.Round(r.Rating)), Games: int32(games[uint32(r.UserID)])})
	}
	return resp, nil
}
