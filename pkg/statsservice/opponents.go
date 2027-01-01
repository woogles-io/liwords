package statsservice

import (
	"context"

	"connectrpc.com/connect"

	"github.com/woogles-io/liwords/pkg/apiserver"
	pb "github.com/woogles-io/liwords/rpc/api/proto/stats_service"
)

func (s *Service) GetHeadToHead(ctx context.Context, r *connect.Request[pb.HeadToHeadRequest],
) (*connect.Response[pb.HeadToHeadResponse], error) {
	if err := s.login(ctx); err != nil {
		return nil, err
	}
	a, err := s.subject(ctx, r.Msg.Username)
	if err != nil {
		return nil, err
	}
	b, err := s.subject(ctx, r.Msg.OpponentUsername)
	if err != nil {
		return nil, err
	}
	if a.id == b.id {
		return nil, apiserver.InvalidArg("pick two different players")
	}
	// A bot has far more games than any human: read the other's.
	swapped := a.user.IsBot && !b.user.IsBot
	if swapped {
		a, b = b, a
	}
	// Either player's reset hides the games before it.
	since := a.since
	if b.since.After(since) {
		since = b.since
	}
	release, err := s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	var rows []struct {
		RatingKey string `ch:"rating_key"`
		recordRow
		Score    int64 `ch:"total"`
		OppScore int64 `ch:"opp_total"`
	}
	if err := s.ch.Select(ctx, &rows, `SELECT toString(rating_key) AS rating_key, `+recordColumns+`,
		sum(score) AS total, sum(opp_score) AS opp_total
		FROM `+countedGames+` AND opponent_id = ?
		GROUP BY rating_key ORDER BY games DESC, rating_key`, a.id, since, b.id); err != nil {
		return nil, failed(ctx, "head-to-head", err)
	}
	var recent []gameRow
	if err := s.ch.Select(ctx, &recent, `SELECT `+gameColumns+` FROM `+countedGames+` AND opponent_id = ?
		ORDER BY ended_at DESC, game_uuid LIMIT 10`, a.id, since, b.id); err != nil {
		return nil, failed(ctx, "head-to-head-games", err)
	}

	resp := &pb.HeadToHeadResponse{Player: a.proto(), Opponent: b.proto(), Record: &pb.Record{}}
	var total recordRow
	var score, oppScore int64
	for i := range rows {
		row := &rows[i]
		total.Games += row.Games
		total.Wins += row.Wins
		total.Losses += row.Losses
		total.Draws += row.Draws
		score += row.Score
		oppScore += row.OppScore
		resp.Pools = append(resp.Pools, &pb.PoolRecord{Pool: row.RatingKey, Record: row.recordRow.proto()})
	}
	resp.Record = total.proto()
	if total.Games > 0 {
		resp.AverageScore = float64(score) / float64(total.Games)
		resp.AverageOpponentScore = float64(oppScore) / float64(total.Games)
	}
	names := map[uint32]playerInfo{b.id: {player: b.proto()}}
	for i := range recent {
		resp.RecentGames = append(resp.RecentGames, recent[i].proto(names))
	}
	if swapped {
		swapSides(resp)
	}
	return connect.NewResponse(resp), nil
}

// swapSides turns a head-to-head into the other player's.
func swapSides(h *pb.HeadToHeadResponse) {
	swap := func(r *pb.Record) { r.Wins, r.Losses = r.Losses, r.Wins }
	h.Player, h.Opponent = h.Opponent, h.Player
	h.AverageScore, h.AverageOpponentScore = h.AverageOpponentScore, h.AverageScore
	swap(h.Record)
	for _, p := range h.Pools {
		swap(p.Record)
	}
	for _, g := range h.RecentGames {
		g.Score, g.OpponentScore, g.Opponent = g.OpponentScore, g.Score, h.Opponent
		switch g.Result {
		case "win":
			g.Result = "loss"
		case "loss":
			g.Result = "win"
		}
	}
}

// Opponents fewer games than this against say little.
const minOpponentGames = 10

func (s *Service) GetOpponents(ctx context.Context, r *connect.Request[pb.OpponentsRequest],
) (*connect.Response[pb.OpponentsResponse], error) {
	if err := s.login(ctx); err != nil {
		return nil, err
	}
	if err := checkPool(r.Msg.Pool); err != nil {
		return nil, err
	}
	p, err := s.subject(ctx, r.Msg.Username)
	if err != nil {
		return nil, err
	}
	resp, err := cached(ctx, s, s.allTime, cacheKey("opponents", p.id, p.since.Unix(), r.Msg.Pool),
		func(ctx context.Context) (*pb.OpponentsResponse, error) { return s.opponents(ctx, p, r.Msg.Pool) })
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

func (s *Service) opponents(ctx context.Context, p *subject, pool string) (*pb.OpponentsResponse, error) {
	release, err := s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	resp := &pb.OpponentsResponse{}
	// A few more than are shown, since suspended players are left out.
	const show, fetch = 5, 20
	for _, list := range []struct {
		order string
		min   int
		into  *[]*pb.OpponentRecord
	}{
		{`games DESC, wins DESC, opponent_id`, 1, &resp.MostPlayed},
		{`(wins + draws / 2) / games DESC, games DESC, opponent_id`, minOpponentGames, &resp.Favorites},
		{`(wins + draws / 2) / games, games DESC, opponent_id`, minOpponentGames, &resp.Nemeses},
	} {
		args := []any{p.id, p.since}
		where := ``
		if pool != "" {
			where = ` AND rating_key = ?`
			args = append(args, pool)
		}
		args = append(args, list.min, fetch)
		var rows []struct {
			OpponentID uint32 `ch:"opponent_id"`
			recordRow
		}
		if err := s.ch.Select(ctx, &rows, `SELECT opponent_id, `+recordColumns+` FROM `+countedGames+where+`
			AND NOT opponent_is_bot AND game_events >= `+minEvents+`
			GROUP BY opponent_id HAVING games >= ? ORDER BY `+list.order+` LIMIT ?`, args...); err != nil {
			return nil, failed(ctx, "opponents", err)
		}
		ids := make([]uint32, len(rows))
		for i := range rows {
			ids[i] = rows[i].OpponentID
		}
		names, err := s.players(ctx, ids...)
		if err != nil {
			return nil, apiserver.InternalErr(err)
		}
		for i := range rows {
			if o := names[rows[i].OpponentID]; !o.hidden && len(*list.into) < show {
				*list.into = append(*list.into, &pb.OpponentRecord{Opponent: o.player, Record: rows[i].recordRow.proto()})
			}
		}
	}
	// Someone with a winning record is no nemesis, nor the reverse.
	resp.Favorites = keep(resp.Favorites, func(r *pb.Record) bool { return r.Wins > r.Losses })
	resp.Nemeses = keep(resp.Nemeses, func(r *pb.Record) bool { return r.Wins < r.Losses })
	return resp, nil
}

func keep(rs []*pb.OpponentRecord, ok func(*pb.Record) bool) []*pb.OpponentRecord {
	var out []*pb.OpponentRecord
	for _, r := range rs {
		if ok(r.Record) {
			out = append(out, r)
		}
	}
	return out
}
