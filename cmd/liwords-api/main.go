package main

import (
	"context"
	"errors"
	"expvar"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"connectrpc.com/connect"
	"connectrpc.com/otelconnect"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/exaring/otelpgx"
	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/gomodule/redigo/redis"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/justinas/alice"
	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/hlog"
	"github.com/rs/zerolog/log"

	// Redis tracing imports (commented out when tracing disabled):
	// otelredisoption "github.com/signalfx/splunk-otel-go/instrumentation/github.com/gomodule/redigo/splunkredigo/option"
	// splunkredis "github.com/signalfx/splunk-otel-go/instrumentation/github.com/gomodule/redigo/splunkredigo/redis"

	"go.akshayshah.org/connectproto"
	"go.opentelemetry.io/contrib/instrumentation/github.com/aws/aws-sdk-go-v2/otelaws"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"

	// "go.opentelemetry.io/otel/attribute"
	// semconv "go.opentelemetry.io/otel/semconv/v1.4.0"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/woogles-io/liwords/pkg/analysis"
	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/auth"
	"github.com/woogles-io/liwords/pkg/broadcasts"
	"github.com/woogles-io/liwords/pkg/bus"
	"github.com/woogles-io/liwords/pkg/collections"
	"github.com/woogles-io/liwords/pkg/comments"
	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/crosstables"
	"github.com/woogles-io/liwords/pkg/debugserver"
	"github.com/woogles-io/liwords/pkg/disposableemail"
	"github.com/woogles-io/liwords/pkg/embed"
	"github.com/woogles-io/liwords/pkg/gameplay"
	"github.com/woogles-io/liwords/pkg/humancheck"
	"github.com/woogles-io/liwords/pkg/integrations"
	"github.com/woogles-io/liwords/pkg/irlevents"
	"github.com/woogles-io/liwords/pkg/irlevents/sources"
	"github.com/woogles-io/liwords/pkg/jobs"
	"github.com/woogles-io/liwords/pkg/league"
	"github.com/woogles-io/liwords/pkg/maintenance"
	"github.com/woogles-io/liwords/pkg/memento"
	"github.com/woogles-io/liwords/pkg/mod"
	"github.com/woogles-io/liwords/pkg/natsopts"
	"github.com/woogles-io/liwords/pkg/omgwords"
	"github.com/woogles-io/liwords/pkg/organization"
	"github.com/woogles-io/liwords/pkg/outbox"
	"github.com/woogles-io/liwords/pkg/pair"
	pkgprofile "github.com/woogles-io/liwords/pkg/profile"
	"github.com/woogles-io/liwords/pkg/push"
	"github.com/woogles-io/liwords/pkg/puzzles"
	"github.com/woogles-io/liwords/pkg/ratelimit"
	"github.com/woogles-io/liwords/pkg/registration"
	"github.com/woogles-io/liwords/pkg/sessions"
	"github.com/woogles-io/liwords/pkg/statsservice"
	"github.com/woogles-io/liwords/pkg/stores"
	gamestore "github.com/woogles-io/liwords/pkg/stores/game"
	"github.com/woogles-io/liwords/pkg/tournament"
	userservices "github.com/woogles-io/liwords/pkg/user/services"
	"github.com/woogles-io/liwords/pkg/utilities"
	"github.com/woogles-io/liwords/pkg/vdowebhook"
	"github.com/woogles-io/liwords/pkg/verification"
	"github.com/woogles-io/liwords/pkg/words"
	"github.com/woogles-io/liwords/rpc/api/proto/analysis_service/analysis_serviceconnect"
	"github.com/woogles-io/liwords/rpc/api/proto/broadcast_service/broadcast_serviceconnect"
	"github.com/woogles-io/liwords/rpc/api/proto/collections_service/collections_serviceconnect"
	"github.com/woogles-io/liwords/rpc/api/proto/comments_service/comments_serviceconnect"
	"github.com/woogles-io/liwords/rpc/api/proto/config_service/config_serviceconnect"
	"github.com/woogles-io/liwords/rpc/api/proto/crosstables_service/crosstables_serviceconnect"
	"github.com/woogles-io/liwords/rpc/api/proto/game_service/game_serviceconnect"
	"github.com/woogles-io/liwords/rpc/api/proto/irl_event_service/irl_event_serviceconnect"
	"github.com/woogles-io/liwords/rpc/api/proto/league_service/league_serviceconnect"
	"github.com/woogles-io/liwords/rpc/api/proto/mod_service/mod_serviceconnect"
	"github.com/woogles-io/liwords/rpc/api/proto/omgwords_service/omgwords_serviceconnect"
	"github.com/woogles-io/liwords/rpc/api/proto/pair_service/pair_serviceconnect"
	"github.com/woogles-io/liwords/rpc/api/proto/push_service/push_serviceconnect"
	"github.com/woogles-io/liwords/rpc/api/proto/puzzle_service/puzzle_serviceconnect"
	"github.com/woogles-io/liwords/rpc/api/proto/stats_service/stats_serviceconnect"
	"github.com/woogles-io/liwords/rpc/api/proto/tournament_service/tournament_serviceconnect"
	"github.com/woogles-io/liwords/rpc/api/proto/user_service/user_serviceconnect"
	"github.com/woogles-io/liwords/rpc/api/proto/word_service/word_serviceconnect"
)

const (
	// GracefulShutdownTimeout bounds the shutdown after SIGTERM. ECS kills
	// the container stopTimeout after SIGTERM (30s unless the task
	// definition sets it), so this, plus the NATS flush and the span export
	// (2s each), stays under that.
	GracefulShutdownTimeout = 25 * time.Second
)

var (
	// BuildHash is the git hash, set by go build flags
	BuildHash = "unknown"
	// BuildDate is the build date, set by go build flags
	BuildDate = "unknown"
)

func newPool(addr string) *redis.Pool {
	db := 0
	return &redis.Pool{
		MaxIdle:     3,
		IdleTimeout: 240 * time.Second,
		// Dial or DialContext must be set. When both are set, DialContext takes precedence over Dial.
		Dial: func() (redis.Conn, error) {
			// Redis tracing disabled - too much noise for minimal value
			// To re-enable, uncomment the splunkredis version below:
			// return splunkredis.DialURL(addr,
			// 	otelredisoption.WithAttributes([]attribute.KeyValue{
			// 		semconv.DBRedisDBIndexKey.Int(db),
			// 	}),
			// )
			return redis.DialURL(addr, redis.DialDatabase(db))
		},
	}
}

// shuttingDown is set on SIGTERM. /ping then fails, so a health check sees
// the server going away while it finishes the work it has.
var shuttingDown atomic.Bool

func pingEndpoint(w http.ResponseWriter, r *http.Request) {
	w.Header().Add("Content-Type", "application/json")
	if shuttingDown.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte(`{"status":"shutting down"}`))
		return
	}
	w.WriteHeader(200)
	w.Write([]byte(`{"status":"copacetic"}`))
}

// WithTiming wraps a middleware with OpenTelemetry tracing to measure its duration.
func WithTiming(name string, mw func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	tracer := otel.Tracer("middleware")
	return func(next http.Handler) http.Handler {
		wrapped := mw(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, span := tracer.Start(r.Context(), "middleware."+name)
			defer span.End()
			r = r.WithContext(ctx)
			wrapped.ServeHTTP(w, r)
		})
	}
}

func main() {
	log.Info().Msg("before load")
	cfg := &config.Config{}
	log.Info().Msg("after cfg")
	cfg.Load(os.Args[1:])
	log.Info().Msg("after load")
	log.Info().Interface("config", cfg).
		Str("build-date", BuildDate).Str("build-hash", BuildHash).Msg("started")

	if cfg.Debug {
		zerolog.SetGlobalLevel(zerolog.DebugLevel)
	} else {
		zerolog.SetGlobalLevel(zerolog.InfoLevel)
	}
	log.Debug().Msg("debug log is on")

	// Run migrations if configured to do so.
	// In production, migrations are run via a separate ECS task before deployment.
	if cfg.RunMigrations {
		log.Info().Msg("setting up migration")
		m, err := migrate.New(cfg.DBMigrationsPath, cfg.DBConnUri)
		if err != nil {
			panic(err)
		}
		log.Info().Msg("bringing up migration")
		if err := m.Up(); err != nil && err != migrate.ErrNoChange {
			panic(err)
		}
		e1, e2 := m.Close()
		log.Err(e1).Msg("close-source")
		log.Err(e2).Msg("close-database")
		log.Info().Msg("migrations completed successfully")

		// If configured to quit after migration, exit now
		if cfg.QuitAfterMigration {
			log.Info().Msg("quit-after-migration enabled - exiting")
			return
		}
	} else {
		log.Info().Msg("skipping migrations (run-migrations disabled)")
	}

	// Secret key is required for the main application (auth, sessions, etc.)
	// but not for migrations, so we check after migrations complete
	if cfg.SecretKey == "" {
		panic("secret key must be non blank")
	}

	pushSettings, pushProblems := push.NewSettings(cfg)
	if pushSettings == nil {
		log.Info().Strs("problems", pushProblems).Msg("web-push-off")
	} else {
		log.Info().Msg("web-push-on")
	}

	ctx, pubsubCancel := context.WithCancel(context.Background())

	// Set up OpenTelemetry.
	otelShutdown, err := setupOTelSDK(ctx)
	if err != nil {
		return
	}

	// Handle shutdown properly so nothing leaks.
	defer func() {
		// Exports the spans still buffered, including the shutdown's own.
		// Bounded: ECS kills the container stopTimeout after SIGTERM.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		err = errors.Join(err, otelShutdown(ctx))
	}()

	// TODO(metrics-leak): disabled — see comment on setupOTelSDK in otel.go.
	// registerRuntimeMetrics()

	redisPool := newPool(cfg.RedisURL)
	dbCfg, err := pgxpool.ParseConfig(cfg.DBConnUri)
	if err != nil {
		panic(err)
	}
	dbCfg.MaxConns = 25
	dbCfg.ConnConfig.Tracer = otelpgx.NewTracer(
		otelpgx.WithIncludeQueryParameters(),
		// Name spans "query ListActiveGames" rather than after the whole SQL,
		// which Jaeger cannot index past 256 characters.
		otelpgx.WithTrimSQLInSpanName(),
		otelpgx.WithSpanNameFunc(pgxSpanName),
	)
	dbPool, err := pgxpool.NewWithConfig(ctx, dbCfg)

	router := http.NewServeMux()
	stores, err := stores.NewInitializedStores(dbPool, redisPool, cfg)
	if err != nil {
		panic(err)
	}

	// Finished games are rated under the rating system set in config_settings.
	gameplay.SetRatingSystemSettings(stores.ConfigStore)

	// Wire up the league standings updater to avoid circular dependencies
	stores.SetLeagueStandingsUpdater(league.NewStandingsUpdaterImpl(stores.LeagueStore, cfg.WGLConfig()))

	// The stats database, if configured. The site doesn't wait for it.
	if cfg.ClickHouseAddr != "" {
		stores.ClickHouse, stores.ClickHouseReader = openClickHouse(ctx, cfg)
	}

	// Left nil, and so off, unless every web push setting is set.
	var pushSender *push.Sender
	if pushSettings != nil {
		pushSender = push.NewSender(pushSettings, stores.Queries)
		stores.PushSender = pushSender
	}

	middlewares := alice.New(
		WithTiming("hlog", hlog.NewHandler(log.With().Str("service", "liwords").Logger())),
		WithTiming("exposeRW", apiserver.ExposeResponseWriterMiddleware),
		WithTiming("auth", apiserver.AuthenticationMiddlewareGenerator(stores.SessionStore, cfg.SecureCookies)),
		WithTiming("apikey", apiserver.APIKeyMiddlewareGenerator()),
		WithTiming("clientInfo", apiserver.ClientInfoMiddlewareGenerator(cfg.SecureCookies)),
		WithTiming("config", config.CtxMiddlewareGenerator(cfg)),
		WithTiming("accessLog", hlog.AccessHandler(func(r *http.Request, status int, size int, d time.Duration) {
			path := strings.Split(r.URL.Path, "/")
			method := path[len(path)-1]
			hlog.FromRequest(r).Info().
				Str("method", method).
				Int("status", status).
				Dur("duration", d).
				Msg("")
		})),
		// WithTiming("errorLogging", ErrorReqResLoggingMiddleware), // disabled: blocks on reading entire request body upfront
		// Last, so the access log records the requests it refuses.
		WithTiming("ratelimit", ratelimit.Middleware(
			ratelimit.NewLimiter(cfg.RedisURL),
			ratelimit.CachedAPIKeyUser(func(ctx context.Context, key string) (string, error) {
				u, err := stores.UserStore.GetByAPIKey(ctx, key)
				if err != nil {
					return "", err
				}
				return u.UUID, nil
			}))),
	)

	// s3 config

	var configOpts []func(*awsconfig.LoadOptions) error
	if os.Getenv("USE_MINIO_S3") == "1" {
		// Force a region for MinIO
		configOpts = append(configOpts, awsconfig.WithRegion("us-east-1"))

		// Explicitly provide credentials for MinIO
		accessKey := os.Getenv("AWS_ACCESS_KEY_ID")
		secretKey := os.Getenv("AWS_SECRET_ACCESS_KEY")

		if accessKey != "" && secretKey != "" {
			configOpts = append(configOpts, awsconfig.WithCredentialsProvider(
				aws.NewCredentialsCache(
					aws.CredentialsProviderFunc(func(ctx context.Context) (aws.Credentials, error) {
						return aws.Credentials{
							AccessKeyID:     accessKey,
							SecretAccessKey: secretKey,
							Source:          "Environment",
						}, nil
					}),
				),
			))
		}
	}

	awscfg, err := awsconfig.LoadDefaultConfig(context.Background(), configOpts...)
	if err != nil {
		panic(err)
	}
	otelaws.AppendMiddlewares(&awscfg.APIOptions)
	s3Client := s3.NewFromConfig(awscfg, utilities.CustomClientOptions)
	lambdaClient := lambda.NewFromConfig(awscfg)

	if bucket := os.Getenv("GAMEHISTORY_UPLOAD_BUCKET"); bucket != "" {
		stores.GameHistoryArchiver = gamestore.NewHistoryArchiver(bucket, s3Client, stores.GameStore)
		stores.GameStore.SetHistoryFetcher(stores.GameHistoryArchiver)
		stores.PuzzleStore.SetHistoryFetcher(stores.GameHistoryArchiver)
	}

	mementoService := memento.NewMementoService(stores.UserStore, stores.GameStore,
		stores.GameDocumentStore, cfg)
	embedService := embed.NewEmbedService(stores.GameDocumentStore)
	oauthIntegrationService := integrations.NewOAuthIntegrationService(stores.SessionStore, stores.Queries, cfg)
	integrationService := integrations.NewIntegrationService(stores.Queries)
	authenticationService := auth.NewAuthenticationService(stores.UserStore, stores.SessionStore, stores.ConfigStore,
		cfg.SecretKey, cfg.EmailDebugMode, cfg.DiscordToken, cfg.ArgonConfig, cfg.SecureCookies, stores.Queries)
	authorizationService := auth.NewAuthorizationService(stores.UserStore, stores.Queries)
	// One copy of the disposable-email list, downloaded when first needed.
	disposableEmails := disposableemail.NewList(disposableemail.ListURL)
	registrationService := registration.NewRegistrationService(stores.UserStore, disposableEmails,
		cfg.ArgonConfig, cfg.EmailDebugMode, cfg.SkipEmailVerification)
	gameService := gameplay.NewGameService(stores.UserStore, stores.GameStore, stores.GameDocumentStore, cfg, stores.Queries)
	profileService := pkgprofile.NewProfileService(stores.UserStore, userservices.NewS3Uploader(os.Getenv("AVATAR_UPLOAD_BUCKET"), s3Client), stores.Queries, cfg.EmailDebugMode, disposableEmails)

	// Organization and verification services
	verificationS3Uploader := userservices.NewS3Uploader(os.Getenv("IDENTITY_VERIFICATION_UPLOAD_BUCKET"), s3Client)
	verificationService := verification.NewVerificationService(stores.Queries, verificationS3Uploader)
	organizationService := organization.NewOrganizationService(stores.UserStore, stores.Queries, verificationService)

	wordService := words.NewWordService(cfg)
	crossTablesService := crosstables.NewService(crosstables.NewClient(crosstables.API, crosstables.Functions))
	autocompleteService := userservices.NewAutocompleteService(stores.UserStore)
	socializeService := userservices.NewSocializeService(stores.UserStore, stores.ChatStore, stores.PresenceStore, stores.Queries)
	configService := config.NewConfigService(stores.ConfigStore, stores.UserStore, stores.Queries,
		disposableEmails)
	tournamentService := tournament.NewTournamentService(stores.TournamentStore, stores.UserStore, cfg, lambdaClient, stores.Queries)
	gameCreatorAdapter := &GameCreatorAdapter{
		stores:    stores,
		cfg:       cfg,
		eventChan: nil, // Set later after pubsubBus is created
	}
	leagueService := league.NewLeagueService(stores.LeagueStore, stores.UserStore, cfg, stores.Queries, stores, gameCreatorAdapter)
	modService := mod.NewModService(stores.UserStore, stores.ChatStore, stores.Queries)
	puzzleGenTask := puzzles.ECSTask{
		Cluster:        cfg.ECSClusterName,
		TaskDefinition: cfg.PuzzleGenerationTaskDefinition,
		Subnets:        splitList(cfg.PuzzleGenerationSubnets),
		SecurityGroups: splitList(cfg.PuzzleGenerationSecurityGroups),
	}
	puzzleService := puzzles.NewPuzzleService(stores.PuzzleStore, stores.UserStore, cfg.PuzzleGenerationSecretKey, puzzleGenTask, stores.Queries)
	omgwordsService := omgwords.NewOMGWordsService(stores.UserStore, cfg, stores.GameDocumentStore, stores.AnnotatedGameStore)
	commentService := comments.NewCommentsService(stores.UserStore, stores.GameStore, stores.CommentsStore, stores.Queries)
	collectionsService := collections.NewCollectionsService(stores.UserStore, stores.Queries, dbPool)
	broadcastService := broadcasts.NewBroadcastService(stores.UserStore, stores.Queries, cfg, stores.GameDocumentStore, stores.AnnotatedGameStore)
	broadcastService.SetTournamentStore(stores.TournamentStore)
	irlEventService := irlevents.NewService(stores.UserStore, stores.Queries, dbPool, sources.NewClient(sources.DefaultSites))
	broadcastService.SetTournamentEvents(irlEventService)
	omgwordsService.SetAnnotatedGameDoneHook(broadcastService.HandleAnnotatedGameDone)
	pairService := pair.NewPairService(cfg, lambdaClient)
	pushService := push.NewService(pushSender)
	vdoWebhookService := vdowebhook.NewVDOWebhookService(stores.TournamentStore, cfg.VDOPollingIntervalSeconds)
	analysisService := analysis.NewAnalysisService(stores.UserStore, stores.GameStore, stores.Queries, dbPool)
	analysisService.SetGameDocumentStore(stores.GameDocumentStore)
	if bucket := os.Getenv("ANALYSIS_UPLOAD_BUCKET"); bucket != "" {
		analysisService.SetResultStore(analysis.NewS3ResultStore(s3Client, bucket))
	} else {
		log.Warn().Msg("ANALYSIS_UPLOAD_BUCKET not set: analysis results can be neither stored nor served")
	}
	statsService := statsservice.New(stores.UserStore, stores.Queries, stores.ClickHouseReader, stores.ConfigStore)
	analysisAdminService := analysis.NewAnalysisAdminService(stores.UserStore, stores.Queries)
	router.Handle("/ping", http.HandlerFunc(pingEndpoint))

	otcInterceptor, err := otelconnect.NewInterceptor()
	if err != nil {
		panic("could not set up otelconnect interceptor")
	}

	customHTTPSpanNameFormatter := func(opName string, r *http.Request) string {
		return r.Method + " " + r.URL.Path
	}

	router.Handle(memento.GameimgPrefix, otelhttp.NewHandler(
		middlewares.Then(mementoService),
		"memento-api",
		otelhttp.WithSpanNameFormatter(customHTTPSpanNameFormatter),
	))
	router.Handle(embed.EmbedServicePrefix, otelhttp.NewHandler(
		middlewares.Then(embedService),
		"embed-api",
		otelhttp.WithSpanNameFormatter(customHTTPSpanNameFormatter),
	))
	router.Handle(integrations.OAuthIntegrationServicePrefix,
		otelhttp.NewHandler(
			middlewares.Then(oauthIntegrationService),
			"oauth-integration-handlers",
			otelhttp.WithSpanNameFormatter(customHTTPSpanNameFormatter),
		))
	// VDO webhook doesn't need authentication middleware - it handles CORS directly
	router.Handle("/api/vdo-webhook", otelhttp.NewHandler(
		vdoWebhookService,
		"vdo-webhook-api",
		otelhttp.WithSpanNameFormatter(customHTTPSpanNameFormatter),
	))

	if hc := humancheck.NewService(cfg.TurnstileSecret, cfg.HumanCheckCookieKey,
		cfg.SecureCookies, []string{"woogles.io", "www.woogles.io", "localhost"}); hc != nil {
		router.Handle(humancheck.Prefix, otelhttp.NewHandler(
			hc,
			"human-check-api",
			otelhttp.WithSpanNameFormatter(customHTTPSpanNameFormatter),
		))
	}

	interceptors := connect.WithInterceptors(otcInterceptor)
	// We want to emit default values for backwards compatibility.
	// see https://github.com/connectrpc/connect-go/issues/684
	// Use this 3rd party package until connectrpc exposes this.
	opt := connectproto.WithJSON(
		protojson.MarshalOptions{EmitDefaultValues: true, UseProtoNames: true},
		protojson.UnmarshalOptions{DiscardUnknown: true},
	)

	options := connect.WithHandlerOptions(opt, interceptors, connect.WithCompressMinBytes(500))

	connectapi := http.NewServeMux()
	connectapi.Handle(
		user_serviceconnect.NewAuthenticationServiceHandler(authenticationService, options),
	)
	connectapi.Handle(
		user_serviceconnect.NewRegistrationServiceHandler(registrationService, options),
	)
	connectapi.Handle(
		user_serviceconnect.NewProfileServiceHandler(profileService, options),
	)
	connectapi.Handle(
		user_serviceconnect.NewOrganizationServiceHandler(organizationService, options),
	)
	connectapi.Handle(
		user_serviceconnect.NewAutocompleteServiceHandler(autocompleteService, options),
	)
	connectapi.Handle(
		user_serviceconnect.NewSocializeServiceHandler(socializeService, options),
	)
	connectapi.Handle(
		game_serviceconnect.NewGameMetadataServiceHandler(gameService, options),
	)
	connectapi.Handle(
		omgwords_serviceconnect.NewGameEventServiceHandler(omgwordsService, options),
	)
	connectapi.Handle(
		word_serviceconnect.NewWordServiceHandler(wordService, options),
	)
	connectapi.Handle(
		crosstables_serviceconnect.NewCrossTablesServiceHandler(crossTablesService, options),
	)
	connectapi.Handle(
		config_serviceconnect.NewConfigServiceHandler(configService, options),
	)
	connectapi.Handle(
		tournament_serviceconnect.NewTournamentServiceHandler(tournamentService, options),
	)
	connectapi.Handle(
		league_serviceconnect.NewLeagueServiceHandler(leagueService, options),
	)
	connectapi.Handle(
		mod_serviceconnect.NewModServiceHandler(modService, options),
	)
	connectapi.Handle(
		puzzle_serviceconnect.NewPuzzleServiceHandler(puzzleService, options),
	)
	connectapi.Handle(
		comments_serviceconnect.NewGameCommentServiceHandler(commentService, options),
	)
	connectapi.Handle(
		collections_serviceconnect.NewCollectionsServiceHandler(collectionsService, options),
	)
	connectapi.Handle(
		user_serviceconnect.NewIntegrationServiceHandler(integrationService, options),
	)
	connectapi.Handle(
		pair_serviceconnect.NewPairServiceHandler(pairService, options),
	)
	connectapi.Handle(
		push_serviceconnect.NewPushServiceHandler(pushService, options),
	)
	connectapi.Handle(
		user_serviceconnect.NewAuthorizationServiceHandler(authorizationService, options),
	)
	connectapi.Handle(
		// Workers upload results here; cap the request so an account can't
		// send arbitrarily large payloads (read into memory, then stored).
		analysis_serviceconnect.NewAnalysisQueueServiceHandler(analysisService, options,
			connect.WithReadMaxBytes(analysis.MaxSubmitResultBytes)),
	)
	connectapi.Handle(
		analysis_serviceconnect.NewAnalysisServiceHandler(analysisService, options),
	)
	connectapi.Handle(
		stats_serviceconnect.NewStatsServiceHandler(statsService, options),
	)
	connectapi.Handle(
		analysis_serviceconnect.NewAnalysisAdminServiceHandler(analysisAdminService, options),
	)
	connectapi.Handle(
		broadcast_serviceconnect.NewBroadcastServiceHandler(broadcastService, options),
	)
	connectapi.Handle(
		irl_event_serviceconnect.NewIRLEventServiceHandler(irlEventService, options),
	)

	connectapichain := middlewares.Then(connectapi)

	router.Handle("/api/", otelhttp.NewHandler(http.StripPrefix("/api", connectapichain),
		"api",
		otelhttp.WithSpanNameFormatter(customHTTPSpanNameFormatter)))

	// pprof and expvar listen apart from the public router.
	debugserver.Start(cfg.DebugAddr)

	expvar.Publish("goroutines", expvar.Func(func() interface{} {
		return fmt.Sprintf("%d", runtime.NumGoroutine())
	}))

	idleConnsClosed := make(chan struct{})
	sig := make(chan os.Signal, 1)

	natsconn, err := nats.Connect(cfg.NatsURL, natsopts.Options("liwords-api")...)
	if err != nil {
		panic(err)
	}

	mod.SetSessionRevoker(sessions.NewRevoker(stores.SessionStore, natsconn))

	// Handle bus.
	pubsubBus, err := bus.NewBus(cfg, natsconn, stores, redisPool)
	if err != nil {
		panic(err)
	}
	tournamentService.SetEventChannel(pubsubBus.TournamentEventChannel())
	omgwordsService.SetEventChannel(pubsubBus.GameEventChannel())
	omgwordsService.SetNatsConn(natsconn)
	analysisService.SetNatsConn(natsconn)
	gameCreatorAdapter.eventChan = pubsubBus.GameEventChannel()
	broadcastService.SetEventChannel(pubsubBus.GameEventChannel())
	broadcastService.SetNatsConn(natsconn)

	srv := &http.Server{
		Addr:         cfg.ListenAddr,
		Handler:      apiserver.ReadTimeoutAs408(router),
		WriteTimeout: 120 * time.Second,
		// A body that hasn't arrived by now gets a 408 (ReadTimeoutAs408).
		ReadTimeout: 10 * time.Second,
		IdleTimeout: 90 * time.Second}

	// The streaming routes end when the server shuts down (shutdown.go).
	streamRoute := endStreamsOnShutdown(srv)

	obsHandler := broadcasts.NewOBSHandler(stores.Queries, stores.GameDocumentStore, cfg, natsconn, wordService, broadcastService)
	router.Handle(broadcasts.OBSHandlerPrefix, streamRoute(otelhttp.NewHandler(
		obsHandler,
		"obs-broadcast-api",
		otelhttp.WithSpanNameFormatter(customHTTPSpanNameFormatter),
	)))
	router.Handle(broadcasts.OBSGameHandlerPrefix, streamRoute(otelhttp.NewHandler(
		http.HandlerFunc(obsHandler.ServeGameHTTP),
		"obs-game-api",
		otelhttp.WithSpanNameFormatter(customHTTPSpanNameFormatter),
	)))
	router.Handle(broadcasts.OBSUserHandlerPrefix, streamRoute(otelhttp.NewHandler(
		http.HandlerFunc(obsHandler.ServeUserHTTP),
		"obs-user-api",
		otelhttp.WithSpanNameFormatter(customHTTPSpanNameFormatter),
	)))

	router.Handle(bus.GameEventStreamPrefix,
		streamRoute(middlewares.Then(pubsubBus.EventAPIServerInstance())))

	go pubsubBus.ProcessMessages(ctx)

	// COP rounds are paired by pair_round jobs, outside the tournament lock.
	// On even with -run-jobs=false: another server's runner pairs them.
	tournament.DeferCOPPairing(true)

	var jobRunner *jobs.Runner
	if cfg.RunJobs {
		jobRunner = jobs.NewRunner(stores.Queries, jobs.Options{})
		if err := registerJobs(jobRunner, jobDeps{
			bus:         pubsubBus,
			analysis:    analysisService,
			broadcasts:  broadcastService,
			irlEvents:   irlEventService,
			vdo:         vdoWebhookService,
			users:       stores.UserStore,
			outbox:      outbox.NewSender(stores.Queries, outboxChannels(cfg), 0),
			stores:      stores,
			maintenance: maintenance.New(cfg, stores, gameCreatorAdapter, oauthIntegrationService),
			tournaments: stores.TournamentStore,
			copPairer:   copPairer(cfg, lambdaClient),
			finished:    finishedGames(stores, cfg),

			weeklyPuzzleLexica: splitList(cfg.WeeklyPuzzleLexica),
			puzzleGenTask:      puzzleGenTask,
		}); err != nil {
			log.Fatal().Err(err).Msg("register-jobs")
		}
		stores.TournamentStore.SetJobsWake(jobRunner.Wake)
		go func() {
			jobsCtx := log.Logger.WithContext(cfg.WithContext(ctx))
			if err := jobRunner.Run(jobsCtx); err != nil {
				log.Error().Err(err).Msg("jobs-runner-failed")
			}
		}()
	}

	go func() {
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		<-sig
		log.Info().Msg("got quit signal...")
		shuttingDown.Store(true)
		ctx, shutdownCancel := context.WithTimeout(context.Background(), GracefulShutdownTimeout)
		ctx, shutdownSpan := startShutdownSpan(ctx)
		// HTTP first: the load balancer has stopped sending requests by now,
		// and the ones still running send events through the bus, which
		// the drain below then publishes.
		if err := shutdownStep(ctx, "http.shutdown", func(ctx context.Context) error {
			return shutdownHTTP(ctx, srv)
		}); err != nil {
			// Error from closing listeners, or context timeout:
			log.Error().Msgf("HTTP server Shutdown: %v", err)
		}
		// Then jobs, which send events through the bus too.
		if jobRunner != nil {
			jobsCtx, cancelJobs := context.WithTimeout(ctx, jobsDrainBudget)
			if err := jobRunner.Drain(jobsCtx); err != nil {
				log.Error().Err(err).Msg("jobs-drain-on-shutdown")
			}
			cancelJobs()
		}
		// Then moves and other socket messages: stop taking them, and
		// finish the ones in progress (see pkg/bus/drain.go).
		drainStart := time.Now()
		if err := pubsubBus.Drain(ctx); err != nil {
			log.Error().Err(err).Msg("bus-drain-on-shutdown")
		}
		log.Info().Dur("took", time.Since(drainStart)).Msg("bus-drained")
		// Games that ended just before the signal may still be uploading.
		if stores.GameHistoryArchiver != nil {
			if err := shutdownStep(ctx, "archive.wait", stores.GameHistoryArchiver.Wait); err != nil {
				log.Error().Err(err).Msg("archive-wait-on-shutdown")
			}
		}
		pubsubCancel()
		// Send what the handlers published before closing the connection.
		if err := shutdownStep(ctx, "nats.flush", func(context.Context) error {
			return natsconn.FlushTimeout(2 * time.Second)
		}); err != nil {
			log.Error().Err(err).Msg("nats-flush-on-shutdown")
		}
		natsconn.Close()
		shutdownSpan.End()
		shutdownCancel()
		close(idleConnsClosed)
	}()
	log.Info().Msg("starting listening...")
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal().Err(err).Msg("")
	}
	// XXX: We need to wait until all goroutines end. Not just the pubsub but possibly the bot,
	// etc.
	<-idleConnsClosed
	log.Info().Msg("server gracefully shutting down")
}

// func customInterceptor() connect.UnaryInterceptorFunc {
// 	interceptor := func(next connect.UnaryFunc) connect.UnaryFunc {
// 		return connect.UnaryFunc(func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
// 			printStackContexts(50) // Adjust the depth as needed to explore the call stack

// 			pc, file, line, ok := runtime.Caller(4)
// 			if !ok {
// 				return next(ctx, req)
// 			}
// 			_, span := tracer.Start(ctx, "custom-context", trace.WithAttributes(
// 				// Capture caller file and line information
// 				attribute.String("code.file", file),
// 				attribute.String("code.func", runtime.FuncForPC(pc).Name()),
// 				attribute.Int("code.line", line),
// 			))
// 			defer span.End()
// 			return next(ctx, req)
// 		})
// 	}
// 	return connect.UnaryInterceptorFunc(interceptor)
// }

// splitList splits a comma-separated flag value, dropping empty items.
func splitList(s string) []string {
	var out []string
	for _, item := range strings.Split(s, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}
