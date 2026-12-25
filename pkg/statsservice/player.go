package statsservice

import (
	"cmp"
	"context"
	"slices"
	"time"

	"connectrpc.com/connect"
	"github.com/rs/zerolog/log"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/woogles-io/liwords/pkg/apiserver"
	pb "github.com/woogles-io/liwords/rpc/api/proto/stats_service"
)

// The games that count: every rated game but triple challenge ones, since
// the player's stats were last reset. Its arguments are the player's id and
// the reset.
const countedGames = `player_games FINAL WHERE user_id = ? AND ended_at > ? AND challenge_rule != 'triple'`

// A game with a lot of points from phonies left on the board, a quarter of
// the score, is two players goofing off: it sets no records. No points
// means no phonies, so such a game always counts.
const realScore = `phony_points * 4 <= greatest(score, 0)`

// In a game with fewer moves than this, by both players, winning means
// nothing: someone resigned at once.
const minEvents = `6`

const recordColumns = `count() AS games, countIf(result = 'win') AS wins, countIf(result = 'loss') AS losses, countIf(result = 'draw') AS draws`

type recordRow struct {
	Games  uint64 `ch:"games"`
	Wins   uint64 `ch:"wins"`
	Losses uint64 `ch:"losses"`
	Draws  uint64 `ch:"draws"`
}

func (r *recordRow) proto() *pb.Record {
	return &pb.Record{Games: int32(r.Games), Wins: int32(r.Wins), Losses: int32(r.Losses), Draws: int32(r.Draws)}
}

const summaryColumns = recordColumns + `,
	avgIf(score, ` + realScore + `) AS average_score,
	avgIf(opp_score, ` + realScore + `) AS average_opp_score,
	sum(score) / sum(turns) AS average_turn,
	sum(bingos) AS bingos, sum(score) AS points,
	maxIf(score, ` + realScore + `) AS high_game, max(high_turn) AS high_turn,
	sum(phonies_played) AS phonies_played, sum(challenges_won) AS challenges_won,
	max(ended_at) AS last_played`

type summaryRow struct {
	RatingKey string `ch:"rating_key"`
	recordRow
	AverageScore    float64   `ch:"average_score"`
	AverageOppScore float64   `ch:"average_opp_score"`
	AverageTurn     float64   `ch:"average_turn"`
	Bingos          uint64    `ch:"bingos"`
	Points          int64     `ch:"points"`
	HighGame        int16     `ch:"high_game"`
	HighTurn        int16     `ch:"high_turn"`
	PhoniesPlayed   uint64    `ch:"phonies_played"`
	ChallengesWon   uint64    `ch:"challenges_won"`
	LastPlayed      time.Time `ch:"last_played"`
}

func (r *summaryRow) proto() *pb.PoolSummary {
	return &pb.PoolSummary{
		Pool: r.RatingKey, Record: r.recordRow.proto(),
		AverageScore: num(r.AverageScore), AverageOpponentScore: num(r.AverageOppScore),
		AverageTurn: num(r.AverageTurn), BingosPerGame: share(r.Bingos, r.Games),
		Bingos: int32(r.Bingos), Points: int32(r.Points),
		HighGame: int32(r.HighGame), HighTurn: int32(r.HighTurn),
		PhoniesPlayed: int32(r.PhoniesPlayed), ChallengesWon: int32(r.ChallengesWon),
		LastPlayed: timestamppb.New(r.LastPlayed),
	}
}

// resolveWindow is the window to use for a request: what DEFAULT comes to for
// this player and viewer, or the one asked for, if the viewer may see it.
func (s *Service) resolveWindow(ctx context.Context, w pb.Window, p *subject) (pb.Window, error) {
	switch w {
	case pb.Window_ALL_TIME:
		return w, s.login(ctx)
	case pb.Window_DEFAULT:
		if p.user.IsBot {
			// A bot's all-time stats leave out everything about single plays.
			return pb.Window_LAST_100, nil
		}
		if s.login(ctx) != nil {
			return pb.Window_LAST_500, nil
		}
		return pb.Window_ALL_TIME, nil
	}
	return w, nil
}

// lastGames is how many of a pool's latest games a window holds, or 0 for all.
func lastGames(w pb.Window) int {
	switch w {
	case pb.Window_ALL_TIME:
		return 0
	case pb.Window_LAST_500:
		return 500
	default:
		return 100
	}
}

func (s *Service) GetPlayerSummary(ctx context.Context, r *connect.Request[pb.PlayerSummaryRequest],
) (*connect.Response[pb.PlayerSummaryResponse], error) {
	p, err := s.subject(ctx, r.Msg.Username)
	if err != nil {
		return nil, err
	}
	window, err := s.resolveWindow(ctx, r.Msg.Window, p)
	if err != nil {
		return nil, err
	}
	last := lastGames(window)
	compute := func(ctx context.Context) (*pb.PlayerSummaryResponse, error) { return s.summary(ctx, p, window) }
	var resp *pb.PlayerSummaryResponse
	if p.user.IsBot {
		// Millions of games, and a few more don't show.
		resp, err = cached(ctx, s, s.allTime, cacheKey("summary", p.id, p.since.Unix(), last), compute)
	} else {
		resp, err = compute(ctx)
	}
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

// summary reads all of a player's games first. That costs no more than
// finding the latest ones of each pool, which can be from any year, and it
// gives the totals. It is also the whole answer for a pool with no more
// games than the window, as every pool of most players is. A second, narrower
// query reads the latest games of the others.
func (s *Service) summary(ctx context.Context, p *subject, window pb.Window) (*pb.PlayerSummaryResponse, error) {
	last := lastGames(window)
	release, err := s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	// window_start is when the oldest game of the window ended, in a pool
	// with more games than that.
	start := `toUInt32(0)`
	var args []any
	if last > 0 {
		start = `if(games > ?, toUInt32(-(groupArraySorted(?)(-toInt64(toUnixTimestamp(ended_at)))[-1])), 0)`
		args = append(args, last, last)
	}
	var all []struct {
		summaryRow
		WindowStart uint32 `ch:"window_start"`
	}
	if err := s.ch.Select(ctx, &all, `SELECT toString(rating_key) AS rating_key, `+summaryColumns+`,
			`+start+` AS window_start
		FROM `+countedGames+` GROUP BY rating_key`, append(args, p.id, p.since)...); err != nil {
		return nil, failed(ctx, "summary", err)
	}

	resp := &pb.PlayerSummaryResponse{Totals: &pb.Totals{}, Window: window}
	var rows []summaryRow
	var pools []string
	var starts []uint32
	for i := range all {
		r := &all[i]
		resp.Totals.Games += int32(r.Games)
		resp.Totals.Wins += int32(r.Wins)
		resp.Totals.Points += r.Points
		resp.Totals.Bingos += int32(r.Bingos)
		resp.Totals.PhoniesPlayed += int32(r.PhoniesPlayed)
		resp.Totals.ChallengesWon += int32(r.ChallengesWon)
		if r.WindowStart == 0 {
			rows = append(rows, r.summaryRow)
		} else {
			pools = append(pools, r.RatingKey)
			starts = append(starts, r.WindowStart)
		}
	}
	if len(pools) > 0 {
		var latest []summaryRow
		if err := s.ch.Select(ctx, &latest, `SELECT toString(rating_key) AS rating_key, `+summaryColumns+` FROM (
				SELECT * FROM `+countedGames+` AND ended_at >= toDateTime(?)
				  AND toUnixTimestamp(ended_at) >= transform(toString(rating_key), ?, ?, toUInt32(4294967295))
				ORDER BY ended_at DESC, game_uuid DESC LIMIT ? BY rating_key
			) GROUP BY rating_key`, p.id, p.since, slices.Min(starts), pools, starts, last); err != nil {
			return nil, failed(ctx, "summary-latest", err)
		}
		rows = append(rows, latest...)
	}
	slices.SortFunc(rows, func(a, b summaryRow) int {
		return cmp.Or(cmp.Compare(b.Games, a.Games), b.LastPlayed.Compare(a.LastPlayed), cmp.Compare(a.RatingKey, b.RatingKey))
	})
	for i := range rows {
		resp.Pools = append(resp.Pools, rows[i].proto())
	}
	return resp, nil
}

func (s *Service) GetPlayerStats(ctx context.Context, r *connect.Request[pb.PlayerStatsRequest],
) (*connect.Response[pb.PlayerStatsResponse], error) {
	w, err := s.window(ctx, r.Msg)
	if err != nil {
		return nil, err
	}
	compute := func(ctx context.Context) (*pb.PlayerStatsResponse, error) { return s.stats(ctx, w) }
	var resp *pb.PlayerStatsResponse
	if w.last == 0 {
		resp, err = cached(ctx, s, s.allTime, cacheKey("stats", w.p.id, w.p.since.Unix(), w.pool, w.humansOnly), compute)
	} else {
		resp, err = compute(ctx)
	}
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

// games are the games a request is about.
type games struct {
	p          *subject
	pool       string
	humansOnly bool
	last       int // only this many, the latest; 0 for all
}

// window finds the games a request is about, if the viewer may see them.
func (s *Service) window(ctx context.Context, r interface {
	GetUsername() string
	GetPool() string
	GetWindow() pb.Window
	GetHumansOnly() bool
}) (games, error) {
	if r.GetPool() == "" {
		return games{}, apiserver.InvalidArg("a pool is needed")
	}
	if err := checkPool(r.GetPool()); err != nil {
		return games{}, err
	}
	p, err := s.subject(ctx, r.GetUsername())
	if err != nil {
		return games{}, err
	}
	window, err := s.resolveWindow(ctx, r.GetWindow(), p)
	if err != nil {
		return games{}, err
	}
	return games{p: p, pool: r.GetPool(), humansOnly: r.GetHumansOnly(), last: lastGames(window)}, nil
}

// tooMany is whether they are too many to go through move by move, or in
// order: a bot has millions.
func (g games) tooMany() bool { return g.last == 0 && g.p.user.IsBot }

// plays is what to select the games' plays from, with its arguments. A play
// counts if it wasn't a phony. In a lexicon whose word list is gone, nobody
// knows, and it counts.
func (g games) plays() (string, []any) {
	in, args := g.from("ended_at, game_uuid")
	return `turns FINAL WHERE user_id = ? AND ended_at > ? AND kind = 'play' AND NOT ifNull(phony, false)
		AND (ended_at, game_uuid) IN ` + in, append([]any{g.p.id, g.p.since}, args...)
}

// from is a subquery of the games' player_games rows, with its arguments.
func (g games) from(columns string) (string, []any) {
	q := `(SELECT ` + columns + ` FROM ` + countedGames + ` AND rating_key = ?`
	args := []any{g.p.id, g.p.since, g.pool}
	if g.humansOnly {
		q += ` AND NOT opponent_is_bot`
	}
	if g.last > 0 {
		q += ` ORDER BY ended_at DESC, game_uuid DESC LIMIT ?`
		args = append(args, g.last)
	}
	return q + `)`, args
}

type statsRow struct {
	summaryRow
	FirstGames    uint64  `ch:"first_games"`
	FirstWins     uint64  `ch:"first_wins"`
	FirstLosses   uint64  `ch:"first_losses"`
	BotGames      uint64  `ch:"bot_games"`
	BotWins       uint64  `ch:"bot_wins"`
	BotLosses     uint64  `ch:"bot_losses"`
	CloseGames    uint64  `ch:"close_games"`
	CloseWins     uint64  `ch:"close_wins"`
	CloseLosses   uint64  `ch:"close_losses"`
	LossesOnTime  uint64  `ch:"losses_on_time"`
	Resignations  uint64  `ch:"resignations"`
	Comebacks     uint64  `ch:"comebacks"`
	BlownLeads    uint64  `ch:"blown_leads"`
	ChallengedOff uint64  `ch:"challenged_off"`
	Challenges    uint64  `ch:"challenges_made"`
	Tiles         uint64  `ch:"tiles"`
	Blanks        uint64  `ch:"blanks"`
	Exchanges     uint64  `ch:"exchanges"`
	Passes        uint64  `ch:"passes"`
	WentOut       uint64  `ch:"went_out"`
	SecondsPer    float64 `ch:"seconds_per_turn"`
	TimeTrouble   uint64  `ch:"time_trouble"`
	Overtime      uint64  `ch:"overtime"`
	Realtime      uint64  `ch:"realtime"`
}

// split is a record and the rest of it.
func split(all recordRow, games, wins, losses uint64) (part, rest *pb.Record) {
	in := recordRow{Games: games, Wins: wins, Losses: losses, Draws: games - wins - losses}
	out := recordRow{Games: all.Games - in.Games, Wins: all.Wins - in.Wins,
		Losses: all.Losses - in.Losses, Draws: all.Draws - in.Draws}
	return in.proto(), out.proto()
}

func (s *Service) stats(ctx context.Context, w games) (*pb.PlayerStatsResponse, error) {
	release, err := s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	from, args := w.from("*")
	var rows []statsRow
	// A game that ended early, or on time, has no close finish.
	if err := s.ch.Select(ctx, &rows, `SELECT `+summaryColumns+`,
		countIf(went_first) AS first_games,
		countIf(went_first AND result = 'win') AS first_wins,
		countIf(went_first AND result = 'loss') AS first_losses,
		countIf(opponent_is_bot) AS bot_games,
		countIf(opponent_is_bot AND result = 'win') AS bot_wins,
		countIf(opponent_is_bot AND result = 'loss') AS bot_losses,
		countIf(end_reason = 'standard' AND abs(score - opp_score) <= 10) AS close_games,
		countIf(end_reason = 'standard' AND abs(score - opp_score) <= 10 AND result = 'win') AS close_wins,
		countIf(end_reason = 'standard' AND abs(score - opp_score) <= 10 AND result = 'loss') AS close_losses,
		countIf(end_reason = 'time' AND result = 'loss') AS losses_on_time,
		countIf(end_reason = 'resigned' AND result = 'loss') AS resignations,
		countIf(result = 'win' AND max_deficit >= 100) AS comebacks,
		countIf(result = 'loss' AND max_lead >= 100) AS blown_leads,
		sum(phonies_challenged_off) AS challenged_off, sum(challenges_made) AS challenges_made,
		sum(tiles_played) AS tiles, sum(blanks_played) AS blanks,
		sum(exchanges) AS exchanges, sum(passes) AS passes, countIf(went_out) AS went_out,
		sum(time_used_ms) / sum(turns) / 1000 AS seconds_per_turn,
		countIf(clock_left_ms < 30000) AS time_trouble,
		countIf(clock_left_ms < 0) AS overtime,
		countIf(game_mode = 'realtime') AS realtime
		FROM `+from, args...); err != nil {
		return nil, failed(ctx, "stats", err)
	}
	resp := &pb.PlayerStatsResponse{}
	if len(rows) == 0 || rows[0].Games == 0 {
		resp.Summary = &pb.PoolSummary{Pool: w.pool, Record: &pb.Record{}}
		return resp, nil
	}
	t := &rows[0]
	t.RatingKey = w.pool
	resp.Summary = t.summaryRow.proto()
	resp.GoingFirst, resp.GoingSecond = split(t.recordRow, t.FirstGames, t.FirstWins, t.FirstLosses)
	resp.AgainstBots, resp.AgainstHumans = split(t.recordRow, t.BotGames, t.BotWins, t.BotLosses)
	resp.CloseGames, _ = split(t.recordRow, t.CloseGames, t.CloseWins, t.CloseLosses)
	resp.LossesOnTime, resp.Resignations = int32(t.LossesOnTime), int32(t.Resignations)
	resp.Comebacks, resp.BlownLeads = int32(t.Comebacks), int32(t.BlownLeads)
	resp.PhoniesChallengedOff, resp.ChallengesMade = int32(t.ChallengedOff), int32(t.Challenges)
	resp.TilesPerGame, resp.BlanksPerGame = share(t.Tiles, t.Games), share(t.Blanks, t.Games)
	resp.Exchanges, resp.Passes, resp.WentOut = int32(t.Exchanges), int32(t.Passes), int32(t.WentOut)
	if t.Realtime > 0 {
		resp.Time = &pb.TimeStats{SecondsPerTurn: num(t.SecondsPer),
			TimeTrouble: int32(t.TimeTrouble), Overtime: int32(t.Overtime)}
	}

	if err := s.highlights(ctx, w, resp); err != nil {
		return nil, failed(ctx, "highlights", err)
	}
	if w.tooMany() {
		return resp, nil
	}
	if err := s.streaks(ctx, w, resp); err != nil {
		return nil, failed(ctx, "streaks", err)
	}
	plays, err := s.plays(ctx, w)
	if err != nil {
		// The slowest part; the rest is worth showing without it.
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		log.Err(err).Str("user", w.p.user.Username).Str("pool", w.pool).Msg("stats-plays-failed")
	}
	resp.Plays = plays
	return resp, nil
}

// highlights finds the games worth linking to.
func (s *Service) highlights(ctx context.Context, w games, resp *pb.PlayerStatsResponse) error {
	top, err := s.topGames(ctx, w, firstOfList, 0)
	if err != nil {
		return err
	}
	from, args := w.from("*")
	var back []struct {
		gameRow
		MaxDeficit int16 `ch:"max_deficit"`
	}
	if err := s.ch.Select(ctx, &back, `SELECT `+gameColumns+`, max_deficit FROM `+from+`
		WHERE result = 'win' AND NOT result_adjusted AND end_reason = 'standard' AND max_deficit > 0
		ORDER BY max_deficit DESC, ended_at LIMIT 1`, args...); err != nil {
		return err
	}
	from, args = w.from("*, " + realScore + " AS real_score")
	var widest []gameRow
	if err := s.ch.Select(ctx, &widest, `SELECT `+gameColumns+` FROM `+from+`
		WHERE real_score AND result = 'win' AND NOT result_adjusted AND end_reason = 'standard' AND score > opp_score
		ORDER BY score - opp_score DESC, ended_at LIMIT 1`, args...); err != nil {
		return err
	}
	var bingos []struct {
		gameRow
		Bingos int64 `ch:"n_bingos"`
	}
	if err := s.ch.Select(ctx, &bingos, `SELECT `+gameColumns+`, toInt64(bingos) AS n_bingos FROM `+from+`
		WHERE real_score AND bingos > 0 ORDER BY bingos DESC, score DESC, ended_at LIMIT 1`, args...); err != nil {
		return err
	}
	var best []struct {
		gameRow
		OppRating float32 `ch:"opp_rating"`
	}
	if w.last > 0 {
		// Looked up by the ratings' whole sort key, so it stays cheap; over
		// every game it wouldn't be. Newest rating system only: ratings of
		// two systems can't be compared.
		from, args = w.from("*")
		from2, args2 := w.from("opponent_id, rating_key, game_uuid, result, game_events, opponent_is_bot")
		args = append(args, args2...)
		if err := s.ch.Select(ctx, &best, `SELECT `+gameColumns+`, opp.rating AS opp_rating FROM `+from+` AS g
			INNER JOIN (
				SELECT game_uuid AS opp_game, any(rating_before) AS rating FROM rating_history
				WHERE system_version = (SELECT max(system_version) FROM rating_systems WHERE live_from <= now())
				  AND (user_id, rating_key, game_uuid) IN (
					SELECT opponent_id, rating_key, game_uuid FROM `+from2+`
					WHERE result = 'win' AND game_events >= `+minEvents+` AND NOT opponent_is_bot)
				GROUP BY opp_game
			) AS opp ON opp.opp_game = g.game_uuid
			ORDER BY opp_rating DESC LIMIT 1`, args...); err != nil {
			return err
		}
	}
	var ids []uint32
	for _, g := range top {
		ids = append(ids, g.OpponentID)
	}
	for _, g := range back {
		ids = append(ids, g.OpponentID)
	}
	for _, g := range widest {
		ids = append(ids, g.OpponentID)
	}
	for _, g := range bingos {
		ids = append(ids, g.OpponentID)
	}
	for _, g := range best {
		ids = append(ids, g.OpponentID)
	}
	names, err := s.players(ctx, ids...)
	if err != nil {
		return err
	}
	for i := range top {
		resp.TopGames = append(resp.TopGames, top[i].proto(names))
	}
	if len(back) > 0 {
		resp.BiggestComeback = back[0].proto(names)
		resp.BiggestComebackDeficit = int32(back[0].MaxDeficit)
	}
	if len(widest) > 0 {
		resp.BiggestWin = widest[0].proto(names)
	}
	if len(bingos) > 0 {
		resp.MostBingos, resp.MostBingosCount = bingos[0].proto(names), int32(bingos[0].Bingos)
	}
	if len(best) > 0 {
		resp.BestWin = best[0].proto(names)
		resp.BestWinOpponentRating = float64(best[0].OppRating)
	}
	return nil
}

// streaks fills what depends on the order the games were played in.
func (s *Service) streaks(ctx context.Context, w games, resp *pb.PlayerStatsResponse) error {
	from, args := w.from("ended_at, started_at, game_uuid, result, game_events")
	var rows []struct {
		Longest    uint64 `ch:"longest"`
		Current    uint64 `ch:"current"`
		WinGames   uint64 `ch:"win_games"`
		WinWins    uint64 `ch:"win_wins"`
		WinLosses  uint64 `ch:"win_losses"`
		LossGames  uint64 `ch:"loss_games"`
		LossWins   uint64 `ch:"loss_wins"`
		LossLosses uint64 `ch:"loss_losses"`
	}
	// A streak is numbered by how many games before it weren't won. Wins too
	// short to mean anything neither count nor end one.
	if err := s.ch.Select(ctx, &rows, `
		WITH g AS (
			SELECT ended_at, started_at, game_uuid, result,
			       sum(result != 'win') OVER w AS streak,
			       lagInFrame(toString(result), 1, '') OVER w AS prev_result,
			       lagInFrame(ended_at, 1, toDateTime(0)) OVER w AS prev_ended,
			       (started_at >= prev_ended AND started_at < prev_ended + INTERVAL 15 MINUTE) AS soon
			FROM `+from+` WHERE game_events >= `+minEvents+` OR result != 'win'
			WINDOW w AS (ORDER BY ended_at, game_uuid ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW)
		)
		SELECT max(won) AS longest, argMax(won, streak) AS current,
		       sum(wg) AS win_games, sum(ww) AS win_wins, sum(wl) AS win_losses,
		       sum(lg) AS loss_games, sum(lw) AS loss_wins, sum(ll) AS loss_losses
		FROM (
			SELECT streak, countIf(result = 'win') AS won,
			       countIf(soon AND prev_result = 'win') AS wg,
			       countIf(soon AND prev_result = 'win' AND result = 'win') AS ww,
			       countIf(soon AND prev_result = 'win' AND result = 'loss') AS wl,
			       countIf(soon AND prev_result = 'loss') AS lg,
			       countIf(soon AND prev_result = 'loss' AND result = 'win') AS lw,
			       countIf(soon AND prev_result = 'loss' AND result = 'loss') AS ll
			FROM g GROUP BY streak
		)`, args...); err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	r := rows[0]
	resp.LongestWinStreak, resp.CurrentWinStreak = int32(r.Longest), int32(r.Current)
	resp.AfterWin, _ = split(recordRow{}, r.WinGames, r.WinWins, r.WinLosses)
	resp.AfterLoss, _ = split(recordRow{}, r.LossGames, r.LossWins, r.LossLosses)
	return nil
}

// playTuple is a play, as the queries below pick them.
const playTuple = `(word, score, game_uuid, ended_at, turn_idx)`

// plays goes through the games move by move.
func (s *Service) plays(ctx context.Context, w games) (*pb.PlayStats, error) {
	from, args := w.plays()
	var rows []struct {
		Plays         uint64  `ch:"plays"`
		AveragePlay   float64 `ch:"average_play"`
		AverageBingo  float64 `ch:"average_bingo"`
		BingoShare    float64 `ch:"bingo_share"`
		Sevens        uint64  `ch:"sevens"`
		Eights        uint64  `ch:"eights"`
		Longer        uint64  `ch:"longer"`
		Words         uint64  `ch:"words"`
		AverageOpen   float64 `ch:"average_open"`
		OpenBingoRate float64 `ch:"open_bingo_rate"`
		FastShare     float64 `ch:"fast_share"`
	}
	if err := s.ch.Select(ctx, &rows, `SELECT count() AS plays, avg(score) AS average_play,
		avgIf(score, is_bingo) AS average_bingo, sumIf(score, is_bingo) / sum(score) AS bingo_share,
		countIf(is_bingo AND word_len <= 7) AS sevens, countIf(is_bingo AND word_len = 8) AS eights,
		countIf(is_bingo AND word_len >= 9) AS longer,
		uniqExactArray(words_formed) AS words,
		avgIf(score, turn_idx = 0) AS average_open, avgIf(is_bingo, turn_idx = 0) AS open_bingo_rate,
		avg(ms_used < 5000) AS fast_share
		FROM `+from, args...); err != nil {
		return nil, err
	}
	if len(rows) == 0 || rows[0].Plays == 0 {
		return nil, nil
	}
	r := rows[0]
	out := &pb.PlayStats{
		Plays: int32(r.Plays), AveragePlay: num(r.AveragePlay), AverageBingo: num(r.AverageBingo),
		BingoPointsShare: num(r.BingoShare), BingosOf_7: int32(r.Sevens), BingosOf_8: int32(r.Eights),
		BingosOf_9Plus: int32(r.Longer), DistinctWords: int32(r.Words), AverageOpening: num(r.AverageOpen),
		OpeningBingoRate: num(r.OpenBingoRate), FastPlayShare: num(r.FastShare),
	}

	var picks []struct {
		What     string    `ch:"what"`
		Word     string    `ch:"word"`
		Score    int16     `ch:"score"`
		GameUUID string    `ch:"game_uuid"`
		EndedAt  time.Time `ch:"ended_at"`
		TurnIdx  uint16    `ch:"turn_idx"`
	}
	var err error
	if out.TopPlays, err = s.playList(ctx, w, pb.StatsList_TOP_PLAYS, firstOfList, 0); err != nil {
		return nil, err
	}
	if out.LatestLongBingos, err = s.playList(ctx, w, pb.StatsList_LATEST_LONG_BINGOS, firstOfList, 0); err != nil {
		return nil, err
	}
	// The single plays are all picked in one pass.
	if err := s.ch.Select(ctx, &picks, `
		SELECT pick.1 AS what, pick.2.1 AS word, pick.2.2 AS score, pick.2.3 AS game_uuid,
		       pick.2.4 AS ended_at, pick.2.5 AS turn_idx
		FROM (SELECT arrayJoin([
			('best', argMaxIf(`+playTuple+`, score, NOT is_bingo)),
			('rare7', argMinIf(`+playTuple+`, combinations, is_bingo AND word_len = 7 AND combinations > 0)),
			('rare8', argMinIf(`+playTuple+`, combinations, is_bingo AND word_len = 8 AND combinations > 0))
		]) AS pick FROM `+from+`)`, args...); err != nil {
		return nil, err
	}
	for _, p := range picks {
		if p.GameUUID == "" { // no such play
			continue
		}
		ref := playRef(p.Word, p.Score, p.GameUUID, p.EndedAt, p.TurnIdx)
		switch p.What {
		case "best":
			out.BestNonBingo = ref
		case "rare7":
			out.Rarest_7 = ref
		case "rare8":
			out.Rarest_8 = ref
		}
	}

	var bingos []struct {
		Word string `ch:"word"`
		N    uint64 `ch:"n"`
	}
	if err := s.ch.Select(ctx, &bingos, `SELECT word, count() AS n FROM `+from+` AND is_bingo
		GROUP BY word HAVING n > 1 ORDER BY n DESC, word LIMIT 5`, args...); err != nil {
		return nil, err
	}
	for _, b := range bingos {
		out.FavoriteBingos = append(out.FavoriteBingos, &pb.BingoCount{Word: b.Word, Count: int32(b.N)})
	}

	// A streak is numbered by how many of the game's turns before it weren't
	// bingos: other plays, phonies, exchanges, passes and lost turns.
	in, _ := w.from("ended_at, game_uuid")
	var runs []struct {
		GameUUID string    `ch:"game_uuid"`
		EndedAt  time.Time `ch:"ended_at"`
		Start    uint16    `ch:"start"`
		Score    int16     `ch:"start_score"`
		Words    []string  `ch:"words"`
	}
	if err := s.ch.Select(ctx, &runs, `
		SELECT game_uuid, ended_at, min(turn_idx) AS start, argMin(score, turn_idx) AS start_score,
		       arrayMap(t -> t.2, arraySort(groupArray((turn_idx, word)))) AS words
		FROM (
			SELECT game_uuid, ended_at, turn_idx, word, score, bingo,
			       sum(NOT bingo) OVER (PARTITION BY ended_at, game_uuid ORDER BY turn_idx) AS streak
			FROM (
				SELECT game_uuid, ended_at, turn_idx, word, score,
				       (kind = 'play' AND is_bingo AND NOT ifNull(phony, false)) AS bingo
				FROM turns FINAL WHERE user_id = ? AND ended_at > ?
				  AND kind IN ('play', 'exchange', 'pass', 'challenge_turn_loss')
				  AND (ended_at, game_uuid) IN `+in+`
			)
		) WHERE bingo GROUP BY ended_at, game_uuid, streak HAVING count() > 1
		ORDER BY count() DESC, ended_at LIMIT 1`, args...); err != nil {
		return nil, err
	}
	if len(runs) > 0 {
		r := runs[0]
		out.BingoStreak = r.Words
		out.BingoStreakStart = playRef(r.Words[0], r.Score, r.GameUUID, r.EndedAt, r.Start)
	}
	return out, nil
}

func playRef(word string, score int16, game string, ended time.Time, turn uint16) *pb.PlayRef {
	return &pb.PlayRef{GameId: game, Word: word, Score: int32(score),
		EndedAt: timestamppb.New(ended), TurnNumber: int32(turn) + 1}
}

const (
	firstOfList = 5  // how much of a list comes with the stats
	listPage    = 25 // how much more of it at a time
	listEnd     = 500
)

func (s *Service) GetPlayerStatsList(ctx context.Context, r *connect.Request[pb.PlayerStatsListRequest],
) (*connect.Response[pb.PlayerStatsListResponse], error) {
	w, err := s.window(ctx, r.Msg)
	if err != nil {
		return nil, err
	}
	list, offset := r.Msg.List, int(r.Msg.Offset)
	if _, ok := pb.StatsList_name[int32(list)]; !ok {
		return nil, apiserver.InvalidArg("no such list")
	}
	if offset < 0 || offset >= listEnd {
		return nil, apiserver.InvalidArg("the offset is out of range")
	}
	if list != pb.StatsList_TOP_GAMES && w.tooMany() {
		return nil, apiserver.InvalidArg("too many games to go through play by play")
	}
	compute := func(ctx context.Context) (*pb.PlayerStatsListResponse, error) {
		return s.statsList(ctx, w, list, offset)
	}
	var resp *pb.PlayerStatsListResponse
	if w.last == 0 {
		resp, err = cached(ctx, s, s.allTime, cacheKey("stats-list", w.p.id, w.p.since.Unix(), w.pool, w.humansOnly,
			int32(list), offset), compute)
	} else {
		resp, err = compute(ctx)
	}
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

func (s *Service) statsList(ctx context.Context, w games, list pb.StatsList, offset int) (*pb.PlayerStatsListResponse, error) {
	release, err := s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	resp := &pb.PlayerStatsListResponse{}
	size := min(listPage, listEnd-offset)
	n := 0
	// One more than the page tells whether there is another.
	if list == pb.StatsList_TOP_GAMES {
		rows, err := s.topGames(ctx, w, size+1, offset)
		if err != nil {
			return nil, failed(ctx, "stats-list", err)
		}
		n = len(rows)
		rows = rows[:min(n, size)]
		var ids []uint32
		for i := range rows {
			ids = append(ids, rows[i].OpponentID)
		}
		names, err := s.players(ctx, ids...)
		if err != nil {
			return nil, failed(ctx, "stats-list-players", err)
		}
		for i := range rows {
			resp.Games = append(resp.Games, rows[i].proto(names))
		}
	} else {
		plays, err := s.playList(ctx, w, list, size+1, offset)
		if err != nil {
			return nil, failed(ctx, "stats-list", err)
		}
		n = len(plays)
		resp.Plays = plays[:min(n, size)]
	}
	if n > size && offset+size < listEnd {
		resp.NextOffset = int32(offset + size)
	}
	return resp, nil
}

// topGames are the games with the highest scores.
func (s *Service) topGames(ctx context.Context, w games, limit, offset int) ([]gameRow, error) {
	from, args := w.from("*, " + realScore + " AS real_score")
	var rows []gameRow
	err := s.ch.Select(ctx, &rows, `SELECT `+gameColumns+` FROM `+from+`
		WHERE real_score ORDER BY score DESC, ended_at, game_uuid LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	return rows, err
}

// playList is part of one of the lists of plays.
func (s *Service) playList(ctx context.Context, w games, list pb.StatsList, limit, offset int) ([]*pb.PlayRef, error) {
	from, args := w.plays()
	by := ` ORDER BY score DESC, ended_at, game_uuid, turn_idx`
	if list == pb.StatsList_LATEST_LONG_BINGOS {
		by = ` AND is_bingo AND word_len >= 9 ORDER BY ended_at DESC, game_uuid DESC, turn_idx DESC`
	}
	var rows []struct {
		Word     string    `ch:"word"`
		Score    int16     `ch:"score"`
		GameUUID string    `ch:"game_uuid"`
		EndedAt  time.Time `ch:"ended_at"`
		TurnIdx  uint16    `ch:"turn_idx"`
	}
	if err := s.ch.Select(ctx, &rows, `SELECT word, score, game_uuid, ended_at, turn_idx FROM `+from+by+
		` LIMIT ? OFFSET ?`, append(args, limit, offset)...); err != nil {
		return nil, err
	}
	var out []*pb.PlayRef
	for _, p := range rows {
		out = append(out, playRef(p.Word, p.Score, p.GameUUID, p.EndedAt, p.TurnIdx))
	}
	return out, nil
}

func (s *Service) GetPlayerTrends(ctx context.Context, r *connect.Request[pb.PlayerTrendsRequest],
) (*connect.Response[pb.PlayerTrendsResponse], error) {
	if err := s.login(ctx); err != nil {
		return nil, err
	}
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
	w := games{p: p, pool: r.Msg.Pool}
	resp, err := cached(ctx, s, s.allTime, cacheKey("trends", p.id, p.since.Unix(), w.pool),
		func(ctx context.Context) (*pb.PlayerTrendsResponse, error) {
			release, err := s.acquire(ctx)
			if err != nil {
				return nil, err
			}
			defer release()
			from, args := w.from("*")
			var rows []struct {
				Month string `ch:"month"`
				recordRow
				AverageScore    float64 `ch:"average_score"`
				AverageOppScore float64 `ch:"average_opp_score"`
				Bingos          float64 `ch:"bingos_per_game"`
			}
			if err := s.ch.Select(ctx, &rows, `SELECT formatDateTime(ended_at, '%Y-%m') AS month, `+recordColumns+`,
				avgIf(score, `+realScore+`) AS average_score, avgIf(opp_score, `+realScore+`) AS average_opp_score,
				avg(bingos) AS bingos_per_game
				FROM `+from+` GROUP BY month ORDER BY month`, args...); err != nil {
				return nil, failed(ctx, "trends", err)
			}
			out := &pb.PlayerTrendsResponse{}
			for i := range rows {
				t := &rows[i]
				out.Points = append(out.Points, &pb.TrendPoint{Month: t.Month, Record: t.recordRow.proto(),
					AverageScore: num(t.AverageScore), AverageOpponentScore: num(t.AverageOppScore),
					BingosPerGame: num(t.Bingos)})
			}
			return out, nil
		})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}
