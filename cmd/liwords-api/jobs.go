package main

import (
	"context"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/lambda"

	"github.com/woogles-io/liwords/pkg/analysis"
	"github.com/woogles-io/liwords/pkg/auth"
	"github.com/woogles-io/liwords/pkg/broadcasts"
	"github.com/woogles-io/liwords/pkg/bus"
	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/emailer"
	"github.com/woogles-io/liwords/pkg/finishedgames"
	"github.com/woogles-io/liwords/pkg/gameplay"
	"github.com/woogles-io/liwords/pkg/irlevents"
	"github.com/woogles-io/liwords/pkg/jobs"
	"github.com/woogles-io/liwords/pkg/maintenance"
	"github.com/woogles-io/liwords/pkg/notify"
	"github.com/woogles-io/liwords/pkg/outbox"
	"github.com/woogles-io/liwords/pkg/puzzles"
	"github.com/woogles-io/liwords/pkg/stores"
	"github.com/woogles-io/liwords/pkg/tournament"
	"github.com/woogles-io/liwords/pkg/user"
	"github.com/woogles-io/liwords/pkg/vdowebhook"
)

// Background work that runs once across all API servers (pkg/jobs). Each
// server runs a jobs.Runner unless started with -run-jobs=false.
//
// The channel monitor (pkg/bus) and the shadow summary (pkg/stores/game)
// stay per server: they report on the process they run in.

// jobDeps is what the jobs below use.
type jobDeps struct {
	bus         *bus.Bus
	analysis    *analysis.AnalysisService
	broadcasts  *broadcasts.BroadcastService
	irlEvents   *irlevents.Service
	vdo         *vdowebhook.VDOWebhookService
	users       user.Store
	outbox      *outbox.Sender
	maintenance *maintenance.Tasks
	stores      *stores.Stores
	// tournaments and copPairer pair COP rounds (pair_round).
	tournaments tournament.TournamentStore
	copPairer   tournament.COPPairer
	// finished takes finished games through archiving, their stats and
	// freeing their turn rows, and moves new ratings to the stats database.
	finished *finishedgames.Job
	// weeklyPuzzleLexica get puzzles from each week's games, made by
	// puzzleGenTask.
	weeklyPuzzleLexica []string
	puzzleGenTask      puzzles.ECSTask
}

// vdoPollOffset is how long after each interval boundary the VDO poll runs.
const vdoPollOffset = 17 * time.Second

// registerJobs registers the API's scheduled jobs on r. Schedules are cron
// expressions in UTC (jobs.Cron); six fields have seconds first.
func registerJobs(r *jobs.Runner, d jobDeps) error {
	schedule := func(kind, expr string, f func(context.Context) error) {
		r.Schedule(kind, jobs.Cron(expr), func(ctx context.Context, _ jobs.Job) error { return f(ctx) })
	}
	// A fallback: a player's client ends the game when the opponent's clock
	// runs out. This catches games no client is watching, and cancels games
	// never started (bus.CancelAfter).
	schedule("adjudicate_realtime_games", "*/30 * * * * *", d.bus.AdjudicateRealtimeGames)
	schedule("adjudicate_correspondence_games", "* * * * *", d.bus.AdjudicateCorrespondenceGames)
	schedule("expire_seeks", "*/10 * * * *", d.bus.ExpireSeeks)
	// Presence (pkg/bus/presence_jobs.go): clear the connections that went
	// away without saying so, and keep who's playing which game in step with
	// Postgres.
	schedule("presence_sweep", "*/30 * * * * *", d.bus.SweepPresence)
	schedule("active_games_reconcile", "*/10 * * * *", d.bus.ReconcileActiveGames)
	schedule("reclaim_analysis_jobs", "*/30 * * * * *", d.analysis.ReclaimStaleJobs)
	// A bot move request or its answer can be lost (NATS restarting, a bot
	// dying mid-move); this asks again for games a bot has sat on too long.
	schedule("resend_stale_bot_requests", "*/30 * * * * *", func(ctx context.Context) error {
		_, err := gameplay.ResendStaleBotRequests(ctx, d.stores,
			gameplay.BotTurnStaleAfter, gameplay.BestBotTurnStaleAfter)
		return err
	})
	schedule("poll_broadcasts", "*/30 * * * * *", d.broadcasts.PollDue)
	schedule("prune_client_records", "0 5 * * *", pruneClientRecords(d.users))
	// Emails and Discord posts written to the outbox (league notices). One
	// run sends all that is waiting, 2 s apart; a run cut off by a deploy
	// leaves the rest for the next.
	schedule("send_outbox", "* * * * *", d.outbox.Send)

	// Site upkeep, at the times the EventBridge rules ran it. Each task is
	// its own job, so one failing or running long doesn't hold up the rest.
	hourly, daily := "1 * * * *", "0 5 * * *"
	schedule("blog_rss", hourly, d.maintenance.BlogRSS)
	schedule("sub_badges", hourly, d.maintenance.SubBadges)
	schedule("league_hourly", hourly, d.maintenance.LeagueHourly)
	// archive_sweep (maintenance.ArchiveSweep) is no longer scheduled: the
	// finished_games job archives every finished game, and retries.
	schedule("integrations_refresh", daily, d.maintenance.IntegrationsRefresh)
	schedule("cancelled_games_cleanup", daily, d.maintenance.CancelledGamesCleanup)
	schedule("monitoring_streams_cleanup", daily, d.maintenance.MonitoringStreamsCleanup)
	schedule("expired_sessions_cleanup", daily, d.maintenance.ExpiredSessionsCleanup)
	schedule("login_limits_cleanup", daily, func(ctx context.Context) error {
		return auth.CleanupLoginLimits(d.stores.Queries)(ctx)
	})
	schedule("irl_events_sync", "23 7 * * *", d.irlEvents.SyncRecent)
	schedule("unverified_users_cleanup", daily, d.maintenance.UnverifiedUsersCleanup)
	schedule("league_unstarted_reminders", daily, d.maintenance.LeagueUnstartedReminders)

	// Mondays. This only starts the tasks; each logs how it went in
	// puzzle_generation_logs.
	if len(d.weeklyPuzzleLexica) > 0 {
		schedule("weekly_puzzles", "0 9 * * 1", puzzles.WeeklyJob(d.weeklyPuzzleLexica, d.puzzleGenTask))
	}

	// COP rounds left unpaired by a tournament change (pkg/tournament,
	// DeferCOPPairing). Enqueued with the change, so the runner is woken
	// rather than waiting for its next poll.
	r.Handle(tournament.PairRoundJobKind, tournament.PairRoundJob(d.tournaments, d.copPairer),
		jobs.MaxAttempts(3), jobs.OnGiveUp(tournament.PairRoundGaveUp(d.tournaments)))

	// Set by VDO_POLLING_INTERVAL_SECONDS (300 in production): at :00:17,
	// :05:17 and so on, off the minute boundaries when other people's
	// scheduled jobs call VDO.Ninja too. Each poll also spreads its checks
	// over 30s.
	vdoExpr, err := jobs.CronEvery(d.vdo.PollInterval(), vdoPollOffset)
	if err != nil {
		return fmt.Errorf("vdo polling interval: %w", err)
	}
	schedule("poll_vdo_streams", vdoExpr, d.vdo.PollActiveStreams)

	// What follows a game's end (pkg/finishedgames), from the finished_games
	// outbox: archiving it to S3, exporting a rated game's stats to the stats
	// database, then freeing its turn rows. Each run takes what's waiting;
	// one cut off or failing leaves it for the next. And new ratings, from
	// the ratings outbox, to the stats database when there is one.
	schedule("finished_games", "* * * * *", d.finished.Run)
	if d.finished.HasStatsDatabase() {
		schedule("rating_export", "* * * * *", d.finished.ExportRatings)
	}
	return nil
}

// copPairer runs COP for pair_round jobs: on the Lambda function configured
// with -cop-pair-job-lambda-function-name, or in this process.
func copPairer(cfg *config.Config, client *lambda.Client) tournament.COPPairer {
	if cfg.COPPairJobLambdaFunctionName == "" {
		return tournament.LocalCOPPairer{}
	}
	return tournament.LambdaCOPPairer{Client: client, FunctionName: cfg.COPPairJobLambdaFunctionName}
}

// outboxChannels sends outbox messages: emails through SES, league posts to
// the league Discord webhook (dropped when none is configured, as before).
func outboxChannels(cfg *config.Config) map[string]outbox.SendFunc {
	return map[string]outbox.SendFunc{
		outbox.ChannelEmail: func(ctx context.Context, m outbox.Message) error {
			_, err := emailer.SendSimpleMessageCtx(ctx, cfg.EmailDebugMode, m.Recipient, m.Subject, m.Body)
			return err
		},
		outbox.ChannelLeagueDiscord: func(ctx context.Context, m outbox.Message) error {
			if cfg.LeagueDiscordToken == "" {
				return nil
			}
			return notify.Send(ctx, m.Body, cfg.LeagueDiscordToken)
		},
	}
}
