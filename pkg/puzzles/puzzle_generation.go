package puzzles

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/lithammer/shortuuid/v4"
	"github.com/rs/zerolog/log"

	macondogame "github.com/domino14/macondo/game"
	macondopuzzles "github.com/domino14/macondo/puzzles"
	wglconfig "github.com/domino14/word-golib/config"
	"github.com/woogles-io/liwords/pkg/common"
	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/gameplay"
	"github.com/woogles-io/liwords/pkg/gamestats"
	puzzlesstore "github.com/woogles-io/liwords/pkg/stores/puzzles"

	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
	pb "github.com/woogles-io/liwords/rpc/api/proto/puzzle_service"

	// "github.com/domino14/macondo/automatic" // bot-vs-bot generation is off
	macondoconfig "github.com/domino14/macondo/config"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/domino14/macondo/siuengine"
)

var mockBotGameReq *ipc.GameRequest

func init() {
	mockBotGameReq = &ipc.GameRequest{
		Rules: &ipc.GameRules{
			BoardLayoutName: entity.CrosswordGame,
			VariantName:     "classic",
		},
		InitialTimeSeconds: 25 * 60,
		IncrementSeconds:   0,
		ChallengeRule:      macondopb.ChallengeRule_FIVE_POINT,
		GameMode:           ipc.GameMode_REAL_TIME,
		RatingMode:         ipc.RatingMode_RATED,
		RequestId:          "puzzlereq",
		OriginalRequestId:  "puzzlereq",
	}
}

// Generate runs a job: cs finds the games, gs loads them, and the puzzles go in
// ps. What became of it is in the log whose ID it returns.
func Generate(ctx context.Context, cfg *config.Config, gs gameplay.GameStore, ps PuzzleStore, cs Candidates, req *pb.PuzzleGenerationJobRequest) (int, error) {
	genId, err := ps.CreateGenerationLog(ctx, req)
	if err != nil {
		return -1, err
	}
	fulfilled, err := processJob(ctx, cfg, req, genId, gs, ps, cs)
	return genId, ps.UpdateGenerationLogStatus(ctx, genId, fulfilled, err)
}

// StartEngine starts Macondo's engine (macondo-zig), which lists each
// turn's moves and plays the bot-vs-bot games: MACONDO_ZIG_ENGINE, or
// macondo-zig beside this program. Close it after.
func StartEngine(cfg *config.Config) (*siuengine.Engine, error) {
	mc := cfg.MacondoConfig()
	path := mc.ZigEnginePath()
	if path == "" {
		return nil, errors.New("no engine (macondo-zig): set MACONDO_ZIG_ENGINE, or put it beside this program")
	}
	e, err := siuengine.Start(path, siuengine.Options{
		DataPath:      mc.GetString(macondoconfig.ConfigDataPath),
		KWGPathPrefix: mc.GetString(macondoconfig.ConfigKWGPathPrefix),
		Threads:       1,
	})
	if err != nil {
		return nil, fmt.Errorf("starting the engine (%s): %w", path, err)
	}
	return e, nil
}

func GetJobInfoString(ctx context.Context, ps *puzzlesstore.DBStore, genId int) (string, error) {
	startTime, endTime, dur, fulfilledOption, errorStatusOption, totalPuzzles, totalGames, breakdowns, err := GetJobInfo(ctx, ps, genId)
	if err != nil {
		return "", err
	}

	fo := "incomplete"
	if fulfilledOption != nil {
		if *fulfilledOption {
			fo = "fulfilled"
		} else {
			fo = "unfulfilled"
		}
	}
	eso := "OK"
	if errorStatusOption != nil {
		eso = *errorStatusOption
	}
	var report strings.Builder
	fmt.Fprintf(&report, "Start:         %s\nEnd:           %s\nDuration:      %s\nFulfilled:     %s\nStatus:        %s\nTotal Puzzles: %d\nTotal Games:   %d\n",
		startTime.Format(time.RFC3339Nano), endTime.Format(time.RFC3339Nano), dur, fo, eso, totalPuzzles, totalGames)

	for _, bd := range breakdowns {
		fmt.Fprintf(&report, "Bucket: %4d, Puzzles: %4d, Games: %4d\n", bd[0], bd[1], bd[2])
	}
	return report.String(), nil
}

func processWithRealGames(ctx context.Context, cfg *config.Config, req *pb.PuzzleGenerationJobRequest, ps PuzzleStore, gs gameplay.GameStore,
	cs Candidates, genId int, list macondopuzzles.MoveLister) (bool, error) {
	from, to, err := jobDates(req)
	if err != nil {
		return false, err
	}
	lex := gamestats.LoadLexicon(cfg.WGLConfig(), req.Lexicon, "classic")
	if lex == nil {
		return false, fmt.Errorf("no word list for %s", req.Lexicon)
	}
	log.Info().Time("from", from).Time("to", to).Msg("searching...")
	numProcessedGames := 0
	fulfilled, err := eachCleanGame(ctx, cfg.WGLConfig(), gs, ps, cs,
		CandidateQuery{Lexicon: req.Lexicon, From: from, To: to, AvoidBots: req.AvoidBotGames, Seed: strconv.Itoa(genId)},
		int(req.GameConsiderationLimit), lex,
		func(entGame *entity.Game) (bool, error) {
			mcg, err := macondoGame(cfg.MacondoConfig(), entGame)
			if err != nil {
				return false, err
			}
			_, fulfilled, err := processGame(ctx, req.EquityLossTotalLimit, req.Request, genId, gs, ps, entGame, mcg, "", ipc.GameType_NATIVE, list)
			if err != nil {
				return false, err
			}
			numProcessedGames += 1
			if numProcessedGames%1000 == 0 {
				log.Info().Msgf("processed %d games...", numProcessedGames)
			}
			return fulfilled, nil
		})
	if err != nil || fulfilled {
		return fulfilled, err
	}
	return false, errors.New("ran out of games")
}

// jobDates is when a job's games ended: from its earliest_start_date (a year
// before its start_date, if not given) up to its start_date, which is left out.
func jobDates(req *pb.PuzzleGenerationJobRequest) (from, to time.Time, err error) {
	if to, err = time.Parse(time.DateOnly, req.StartDate); err != nil {
		return from, to, fmt.Errorf("start_date: %w", err)
	}
	if req.EarliestStartDate == "" {
		return to.AddDate(-1, 0, 0), to, nil
	}
	if from, err = time.Parse(time.DateOnly, req.EarliestStartDate); err != nil {
		return from, to, fmt.Errorf("earliest_start_date: %w", err)
	}
	if !from.Before(to) {
		return from, to, fmt.Errorf("earliest_start_date %s is not before start_date %s", req.EarliestStartDate, req.StartDate)
	}
	return from, to, nil
}

// maxPuzzleGamePage bounds how many games one query looks for. A variable for
// tests.
var maxPuzzleGamePage = 2000

// maxBadInARow is how many games in a row may fail to load, or to have puzzles
// made from them, before the job stops: then it is not about one bad game, but
// the database, S3 or the engine.
const maxBadInARow = 10

// eachCleanGame calls use with q's games that have no puzzles yet, in q's
// random order, until it returns true (and so does eachCleanGame) or has been
// called with limit of them. Only games with no phonies are used, and only
// those count. A game that can't be read, or that use fails on, is logged and
// left out.
func eachCleanGame(ctx context.Context, wgl *wglconfig.Config, gs gameplay.GameStore, ps PuzzleStore, cs Candidates,
	q CandidateQuery, limit int, lex gamestats.Lexicon, use func(*entity.Game) (bool, error)) (bool, error) {
	clean, used, phony, unreadable, failed := 0, 0, 0, 0, 0
	// Counted apart: a game passed over for its phonies says that games load,
	// and nothing about whether the engine still works.
	unreadableInARow, failedInARow := 0, 0
	defer func() {
		log.Info().Int("ct", clean).Int("withPuzzles", used).Int("withPhonies", phony).Int("unreadable", unreadable).
			Int("failed", failed).Msg("potential-games")
	}()

	q.Limit = min(limit, maxPuzzleGamePage)
	for clean < limit {
		games, err := cs.PuzzleCandidates(ctx, q)
		if err != nil {
			return false, err
		}
		have, err := ps.GamesWithPuzzles(ctx, games)
		if err != nil {
			return false, err
		}
		hasPuzzles := make(map[string]bool, len(have))
		for _, uuid := range have {
			hasPuzzles[uuid] = true
		}
		for _, uuid := range games {
			if clean == limit {
				break
			}
			q.After = uuid
			if hasPuzzles[uuid] {
				used++
				continue
			}
			g, err := gs.Get(ctx, uuid)
			ok := false
			if err == nil {
				// Candidates should have none; this makes sure.
				ok, err = noPhonies(g, wgl, lex)
			}
			if err != nil {
				unreadable++
				unreadableInARow++
				if ctx.Err() != nil || unreadableInARow == maxBadInARow {
					return false, fmt.Errorf("game %s: %w", uuid, err)
				}
				log.Err(err).Str("gid", uuid).Msg("puzzle-game-unreadable")
				continue
			}
			unreadableInARow = 0
			if !ok {
				phony++
				continue
			}
			done, err := useGame(use, g)
			if err != nil {
				failed++
				failedInARow++
				if ctx.Err() != nil || failedInARow == maxBadInARow {
					return false, fmt.Errorf("game %s: %w", uuid, err)
				}
				log.Err(err).Str("gid", uuid).Msg("puzzle-game-failed")
				continue
			}
			failedInARow = 0
			clean++
			if done {
				return true, nil
			}
		}
		if len(games) < q.Limit {
			break // no more
		}
	}
	return false, nil
}

// useGame is use(g), with a panic as an error: one game can't end the job.
func useGame(use func(*entity.Game) (bool, error), g *entity.Game) (done bool, err error) {
	defer func() {
		if p := recover(); p != nil {
			log.Error().Interface("panic", p).Str("stack", string(debug.Stack())).Msg("puzzle-game-panicked")
			done, err = false, fmt.Errorf("panic: %v", p)
		}
	}()
	return use(g)
}

// noPhonies says whether every play of a game was valid, challenged or not.
func noPhonies(g *entity.Game, wgl *wglconfig.Config, lex gamestats.Lexicon) (bool, error) {
	rows, _, err := gamestats.OfGame(g, wgl, lex)
	if err != nil {
		return false, err
	}
	return rows[0].PhoniesPlayed == 0 && rows[1].PhoniesPlayed == 0, nil
}

func processJob(ctx context.Context, cfg *config.Config, req *pb.PuzzleGenerationJobRequest,
	genId int, gs gameplay.GameStore, ps PuzzleStore, cs Candidates) (bool, error) {

	if req == nil {
		return false, errors.New("request is nil")
	}
	err := macondopuzzles.InitializePuzzleGenerationRequest(req.Request)
	if err != nil {
		return false, err
	}
	e, err := StartEngine(cfg)
	if err != nil {
		return false, err
	}
	defer e.Close()
	if !req.BotVsBot {
		return processWithRealGames(ctx, cfg, req, ps, gs, cs, genId, e.ListMoves)
	}
	// Bot-vs-bot generation is off: its games have no players or turn rows,
	// and were stored only as their history bytea, which is no longer
	// written. To bring it back, archive each game to S3 (HistoryArchiver)
	// where CreateRaw stored it, and uncomment it here, in
	// CreatePuzzlesFromGame and in the game store.
	return false, errors.New("bot-vs-bot puzzle generation is off")
	//	} else {
	//		// HastyBot against itself, played by the engine (a second one,
	//		// the runner's own, started once for all the games).
	//		r := automatic.NewGameRunner(nil, cfg.MacondoConfig())
	//		defer r.Close()
	//		gamesCreated := 0
	//		for i := 0; i < int(req.GameConsiderationLimit); i++ {
	//			err := r.CompVsCompStatic(true)
	//			if err != nil {
	//				return false, err
	//			}
	//			g := newBotvBotPuzzleGame(r.Game(), req.Lexicon, req.LetterDistribution)
	//			// equity loss total limit is some big number for this, don't worry about it.
	//			gameCreated, fulfilled, err := processGame(ctx, 1000, req.Request, genId, gs, ps, g, r.Game(), "", ipc.GameType_BOT_VS_BOT, e.ListMoves)
	//			if err != nil {
	//				return false, err
	//			}
	//			if gameCreated {
	//				gamesCreated++
	//			}
	//			if fulfilled {
	//				return true, nil
	//			}
	//			if gamesCreated >= int(req.GameCreationLimit) {
	//				return false, nil
	//			}
	//		}
	//	}
	//
	// return false, nil
}

func processGame(ctx context.Context, eqLossLimit uint32, req *macondopb.PuzzleGenerationRequest, genId int, gs gameplay.GameStore, ps PuzzleStore,
	g *entity.Game, mcg *macondogame.Game, authorId string, gameType ipc.GameType, list macondopuzzles.MoveLister) (bool, bool, error) {

	pzls, err := CreatePuzzlesFromGame(ctx, eqLossLimit, req, genId, gs, ps, g, mcg, "", gameType, false, list)
	if err != nil {
		return false, false, err
	}
	if len(pzls) == 0 {
		return false, false, nil
	}
	lastBucketIndex := len(req.Buckets) - 1
	for i := len(req.Buckets) - 1; i >= 0; i-- {
		if req.Buckets[i].Size == 0 {
			req.Buckets[i], req.Buckets[lastBucketIndex] = req.Buckets[lastBucketIndex], req.Buckets[i]
			lastBucketIndex--
		}
	}
	req.Buckets = req.Buckets[:lastBucketIndex+1]
	fulfilled := false
	if len(req.Buckets) == 0 {
		fulfilled = true
	}
	return true, fulfilled, nil
}

func newBotvBotPuzzleGame(mcg *macondogame.Game, lexicon, letterdistribution string) *entity.Game {
	mockBotGameReq.Lexicon = lexicon
	mockBotGameReq.Rules.LetterDistributionName = letterdistribution
	g := entity.NewGame(mcg.History(), nil, mockBotGameReq)
	g.Started = true
	uuid := shortuuid.New()
	g.GameEndReason = ipc.GameEndReason_STANDARD
	// add a fake uuid for each user
	g.History().Players[0].UserId = common.DefaultPlayerOneInfo.UserId
	g.History().Players[1].UserId = common.DefaultPlayerTwoInfo.UserId
	g.History().Uid = uuid
	g.History().PlayState = macondopb.PlayState_GAME_OVER
	g.Timers = entity.Timers{
		TimeRemaining: []int{0, 0},
		MaxOvertime:   0,
	}

	return g
}
