package statsservice

import (
	"context"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/gameplay"
	"github.com/woogles-io/liwords/pkg/stores/common"
	ipc "github.com/woogles-io/liwords/rpc/api/proto/ipc"
	pb "github.com/woogles-io/liwords/rpc/api/proto/stats_service"
)

// ratingSystem is a rating_systems row that has gone live.
type ratingSystem struct {
	Version  uint16    `ch:"system_version"`
	LiveFrom time.Time `ch:"live"`
}

// ratingSystems are the systems that have gone live, newest first.
func (s *Service) ratingSystems(ctx context.Context) ([]ratingSystem, error) {
	var rows []ratingSystem
	err := s.ch.Select(ctx, &rows, `SELECT system_version, assumeNotNull(live_from) AS live
		FROM rating_systems FINAL WHERE live_from <= now() ORDER BY system_version DESC`)
	return rows, err
}

func (s *Service) GetRatingHistory(ctx context.Context, r *connect.Request[pb.RatingHistoryRequest],
) (*connect.Response[pb.RatingHistoryResponse], error) {
	if r.Msg.Pool == "" {
		return nil, apiserver.InvalidArg("a pool is needed")
	}
	if err := checkPool(r.Msg.Pool); err != nil {
		return nil, err
	}
	p, err := s.subject(ctx, r.Msg.Username)
	if err != nil {
		return nil, err
	}
	release, err := s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	systems, err := s.ratingSystems(ctx)
	if err != nil {
		return nil, failed(ctx, "rating-systems", err)
	}
	var rows []struct {
		Version uint16    `ch:"system_version"`
		Day     time.Time `ch:"day"`
		Last    float32   `ch:"last"`
		High    float32   `ch:"high"`
		HasRD   bool      `ch:"has_rd"`
	}
	// A rating counts toward the peak once its RD says it is established.
	// Two games can end in the same second; the id makes the day's last one
	// the same every time.
	if err := s.ch.Select(ctx, &rows, `SELECT system_version, toDate(ts) AS day,
			argMax(rating_after, (ts, game_uuid)) AS last,
			maxIf(rating_after, ifNull(rd_after, 1000) <= ?) AS high,
			max(rd_after IS NOT NULL) = 1 AS has_rd
		FROM rating_history FINAL
		WHERE user_id = ? AND rating_key = ? AND system_version IN (SELECT system_version FROM rating_systems)
		GROUP BY system_version, day ORDER BY system_version DESC, day`,
		gameplay.RatingSystemV2.Glicko.EstablishedRatingDeviation, p.id, r.Msg.Pool); err != nil {
		return nil, failed(ctx, "rating-history", err)
	}
	resp := &pb.RatingHistoryResponse{}
	for _, sys := range systems {
		line := &pb.RatingLine{SystemVersion: int32(sys.Version), LiveFrom: timestamppb.New(sys.LiveFrom)}
		for _, row := range rows {
			if row.Version != sys.Version {
				continue
			}
			day := row.Day.Format(time.DateOnly)
			if row.High > line.Peak {
				line.Peak, line.PeakDate = row.High, day
			}
			line.Points = append(line.Points, &pb.RatingPoint{Date: day, Rating: row.Last,
				Provisional: row.HasRD && line.Peak == 0})
		}
		if len(line.Points) > 0 {
			resp.Lines = append(resp.Lines, line)
		}
	}
	return connect.NewResponse(resp), nil
}

func (s *Service) GetGameRatingChange(ctx context.Context, r *connect.Request[pb.GameRatingChangeRequest],
) (*connect.Response[pb.GameRatingChangeResponse], error) {
	if err := s.login(ctx); err != nil {
		return nil, err
	}
	g, err := s.q.GetGameForRatingChange(ctx, common.ToPGTypeText(r.Msg.GameId))
	if isNoRows(err) {
		return nil, apiserver.NotFound("game not found")
	} else if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if g.GameEndReason.Int32 == int32(ipc.GameEndReason_NONE) {
		return nil, apiserver.InvalidArg("this game is still going on")
	}
	resp := &pb.GameRatingChangeResponse{}
	if g.GameRequest.GameRequest == nil || g.GameRequest.RatingMode != ipc.RatingMode_RATED {
		return connect.NewResponse(resp), nil
	}
	ids := [2]uint32{uint32(g.Player0ID.Int32), uint32(g.Player1ID.Int32)}
	tc, variant, err := entity.VariantFromGameReq(g.GameRequest.GameRequest)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	pool := string(entity.ToVariantKey(g.GameRequest.Lexicon, variant, tc))

	version, changes, err := s.outboxChange(ctx, r.Msg.GameId)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if len(changes) == 0 {
		if version, changes, err = s.recordedChange(ctx, r.Msg.GameId, pool, ids); err != nil {
			return nil, failed(ctx, "rating-change", err)
		}
	}
	if len(changes) == 0 {
		return connect.NewResponse(resp), nil
	}
	names, err := s.players(ctx, ids[0], ids[1])
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	for _, id := range ids {
		player := names[id].player
		if c, ok := changes[id]; ok {
			resp.Changes = append(resp.Changes, &pb.RatingChange{Player: player, Before: c[0], After: c[1]})
			continue
		}
		// A bot has a row under the system that let its rating move, and
		// none under one that fixes it.
		if fixed, ok := gameplay.RatingSystemV2.FixedBotRatings[player.Username]; ok && player.IsBot &&
			version == gameplay.RatingSystemV2.Version {
			resp.Changes = append(resp.Changes, &pb.RatingChange{Player: player, Before: fixed, After: fixed, Fixed: true})
		}
	}
	return connect.NewResponse(resp), nil
}

// outboxChange is a game's ratings before and after, by users.id, if they
// haven't reached the stats database yet.
func (s *Service) outboxChange(ctx context.Context, game string) (int, map[uint32][2]float64, error) {
	rows, err := s.q.GetRatingOutboxForGame(ctx, game)
	if err != nil {
		return 0, nil, err
	}
	version, out := 0, map[uint32][2]float64{}
	for _, r := range rows {
		version = int(r.SystemVersion)
		out[uint32(r.UserID)] = [2]float64{r.RatingBefore, r.RatingAfter}
	}
	return version, out, nil
}

// recordedChange is the same from the stats database, under the rating
// system that was live when the game ended: what its players saw.
func (s *Service) recordedChange(ctx context.Context, game, pool string, ids [2]uint32) (int, map[uint32][2]float64, error) {
	release, err := s.acquire(ctx)
	if err != nil {
		return 0, nil, err
	}
	defer release()
	systems, err := s.ratingSystems(ctx)
	if err != nil {
		return 0, nil, err
	}
	var rows []struct {
		UserID  uint32    `ch:"user_id"`
		Version uint16    `ch:"system_version"`
		TS      time.Time `ch:"ts"`
		Before  float32   `ch:"rating_before"`
		After   float32   `ch:"rating_after"`
	}
	// The whole sort key, so this reads a few thousand rows.
	if err := s.ch.Select(ctx, &rows, `SELECT user_id, system_version, ts, rating_before, rating_after
		FROM rating_history FINAL
		WHERE user_id IN (?, ?) AND system_version IN (SELECT system_version FROM rating_systems)
		  AND rating_key = ? AND game_uuid = ?`, ids[0], ids[1], pool, game); err != nil {
		return 0, nil, err
	}
	for _, sys := range systems { // newest first
		out := map[uint32][2]float64{}
		for _, r := range rows {
			if r.Version == sys.Version && !r.TS.Before(sys.LiveFrom) {
				out[r.UserID] = [2]float64{float64(r.Before), float64(r.After)}
			}
		}
		if len(out) > 0 {
			return int(sys.Version), out, nil
		}
	}
	return 0, nil, nil
}
