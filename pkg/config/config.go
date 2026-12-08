package config

import (
	"context"
	"errors"
	"net/http"

	"github.com/lithammer/shortuuid/v4"
	"github.com/namsral/flag"

	macondoconfig "github.com/domino14/macondo/config"
	wglconfig "github.com/domino14/word-golib/config"
	"github.com/woogles-io/liwords/pkg/debugserver"
	"github.com/woogles-io/liwords/pkg/stores/common"
)

type ArgonConfig struct {
	Time    int
	Memory  int
	Threads int
	Keylen  int
}

type Config struct {
	macondoConfig *macondoconfig.Config
	ArgonConfig   ArgonConfig

	DBHost           string
	DBPort           string
	DBUser           string
	DBPassword       string
	DBSSLMode        string
	DBName           string
	DBMigrationsPath string
	DBConnUri        string
	DBConnDSN        string

	ListenAddr         string
	DebugAddr          string
	SecretKey          string
	NatsURL            string
	EmailDebugMode     bool
	RedisURL           string
	DiscordToken       string
	LeagueDiscordToken string
	// Puzzles
	PuzzleGenerationSecretKey      string
	ECSClusterName                 string
	PuzzleGenerationTaskDefinition string
	// The puzzle generation task runs on Fargate in these.
	PuzzleGenerationSubnets        string
	PuzzleGenerationSecurityGroups string

	TourneyPDFLambdaFunctionName string
	COPPairLambdaFunctionName    string
	// COPPairJobLambdaFunctionName runs COP for pair_round jobs. Empty: in
	// this process.
	COPPairJobLambdaFunctionName string

	// Integrations
	PatreonClientID     string
	PatreonClientSecret string
	PatreonRedirectURI  string

	TwitchClientID     string
	TwitchClientSecret string
	TwitchRedirectURI  string

	// VDO.Ninja monitoring
	VDOPollingIntervalSeconds int

	// Human check (Cloudflare Turnstile). The endpoint is disabled unless
	// both are set; the cookie key must match the one the CDN edge uses.
	TurnstileSecret     string
	HumanCheckCookieKey string

	// Web push for correspondence turns. Push stays off unless all four are set
	// and valid (pkg/push reads them), so they are strings: a bad value turns
	// push off instead of failing the whole parse.
	VAPIDPublicKey  string
	VAPIDPrivateKey string `json:"-"` // a secret, kept out of the startup log
	VAPIDSubject    string
	PushTTL         string

	Debug                 bool
	SecureCookies         bool
	SkipEmailVerification bool
	RunMigrations         bool
	RunJobs               bool
	QuitAfterMigration    bool

	// Phase 2 migration flags
	DualWriteTurns bool // write events to game_turns alongside history bytea
	ShadowTurns    bool // shadow-compare turns-based reconstruction against history bytea on every Get
	// ShadowTurnsLoad compares on the *load* path rather than the save path:
	// every cache-miss load of a live game is rebuilt from game_turns as well
	// and the two positions are diffed. Nothing is served from it. This is what
	// says whether the turns read path could be turned on, and it also counts
	// how often the AppendTurns/Set race actually tears a read.
	ShadowTurnsLoad bool
	// ShadowReferee has xwordgame decide every move macondo decides, in the
	// background, and logs every disagreement (referee-shadow-mismatch).
	// Nothing it decides is served. Phase 1 of
	// docs/mikado/referee_phase1_plan.md.
	ShadowReferee bool
	// XwordgameReferee says which games xwordgame decides and serves instead
	// of macondo: "off" (none), "realtime" (all but correspondence) or
	// "all". Phase 2 of docs/mikado/referee_phase2_plan.md. See
	// RefereeServes.
	XwordgameReferee string
}

type ctxKey string

const ctxKeyword ctxKey = ctxKey("config")

// Load loads the configs from the given arguments
func (c *Config) Load(args []string) error {
	c.macondoConfig = &macondoconfig.Config{}
	err := c.macondoConfig.Load(nil)
	if err != nil {
		return err
	}

	fs := flag.NewFlagSet("liwords", flag.ContinueOnError)

	fs.BoolVar(&c.Debug, "debug", false, "debug logging on")
	fs.BoolVar(&c.SecureCookies, "secure-cookies", false, "use Secure flag on cookies (set to true for HTTPS/production)")
	fs.BoolVar(&c.SkipEmailVerification, "skip-email-verification", false, "skip email verification for new user registrations (for dev/testing)")
	fs.BoolVar(&c.RunMigrations, "run-migrations", false, "run database migrations on startup")
	fs.BoolVar(&c.RunJobs, "run-jobs", true, "run background jobs (pkg/jobs) in this process")
	fs.BoolVar(&c.QuitAfterMigration, "quit-after-migration", false, "quit after running migrations (for dedicated migration tasks)")
	fs.BoolVar(&c.DualWriteTurns, "dual-write-turns", false, "dual-write game events to game_turns alongside history bytea (migration phase 2)")
	fs.BoolVar(&c.ShadowTurnsLoad, "shadow-turns-load", false, "on every live-game load, also rebuild from game_turns and compare; never served (migration phase 3)")
	fs.StringVar(&c.XwordgameReferee, "xwordgame-referee", "off", "which games xwordgame decides and serves instead of macondo: off, realtime or all (referee phase 2)")
	fs.BoolVar(&c.ShadowReferee, "shadow-referee", false, "have xwordgame decide every move alongside macondo and log disagreements; never served (referee phase 1)")
	fs.BoolVar(&c.ShadowTurns, "shadow-turns", false, "shadow-compare turns-based reconstruction against history bytea on every Get (migration phase 2)")

	fs.StringVar(&c.DBHost, "db-host", "", "the database host")
	fs.StringVar(&c.DBPort, "db-port", "", "the database port")
	fs.StringVar(&c.DBUser, "db-user", "", "the database user")
	fs.StringVar(&c.DBPassword, "db-password", "", "the database password")
	fs.StringVar(&c.DBSSLMode, "db-ssl-mode", "", "the database SSL mode")
	fs.StringVar(&c.DBName, "db-name", "", "the database name")
	fs.StringVar(&c.ListenAddr, "listen-addr", ":8001", "listen on this address")
	fs.StringVar(&c.DebugAddr, "debug-addr", debugserver.DefaultAddr, "serve pprof and expvar on this address (empty: off)")
	fs.StringVar(&c.SecretKey, "secret-key", "", "secret key must be a random unguessable string")
	fs.StringVar(&c.NatsURL, "nats-url", "nats://localhost:4222", "the NATS server URL")
	fs.BoolVar(&c.EmailDebugMode, "email-debug", false, "print emails to stdout instead of sending via SES")
	fs.StringVar(&c.RedisURL, "redis-url", "", "the Redis URL")
	fs.StringVar(&c.DiscordToken, "discord-token", "", "the token used for moderator action discord notifications")
	fs.StringVar(&c.LeagueDiscordToken, "league-discord-token", "", "the webhook URL for league notifications to #woogleague channel")
	fs.StringVar(&c.DBMigrationsPath, "db-migrations-path", "", "the path where migrations are stored")
	fs.StringVar(&c.PuzzleGenerationSecretKey, "puzzle-generation-secret-key", shortuuid.New(), "a secret key used for generating puzzles")
	fs.StringVar(&c.ECSClusterName, "ecs-cluster-name", "", "the ECS cluster this runs on")
	fs.StringVar(&c.PuzzleGenerationTaskDefinition, "puzzle-generation-task-definition", "", "the task definition for the puzzle generation ECS task")
	fs.StringVar(&c.PuzzleGenerationSubnets, "puzzle-generation-subnets", "", "comma-separated subnets the puzzle generation task runs in (Fargate)")
	fs.StringVar(&c.PuzzleGenerationSecurityGroups, "puzzle-generation-security-groups", "", "comma-separated security groups for the puzzle generation task")
	fs.StringVar(&c.TourneyPDFLambdaFunctionName, "tourney-pdf-lambda-function-name", "", "the name of the TourneyPDF lambda function")
	fs.StringVar(&c.COPPairLambdaFunctionName, "cop-pair-lambda-function-name", "", "the name of the COPPair lambda function")
	fs.StringVar(&c.COPPairJobLambdaFunctionName, "cop-pair-job-lambda-function-name", "", "the Lambda function that runs COP for tournament rounds (pair_round jobs); empty runs it in this process")
	fs.StringVar(&c.PatreonClientID, "patreon-client-id", "", "The Patreon Integration Client ID")
	fs.StringVar(&c.PatreonClientSecret, "patreon-client-secret", "", "The Patreon Integration Client secret")
	fs.StringVar(&c.PatreonRedirectURI, "patreon-redirect-uri", "", "The Patreon redirect URI")
	fs.StringVar(&c.TwitchClientID, "twitch-client-id", "", "The Twitch Integration Client ID")
	fs.StringVar(&c.TwitchClientSecret, "twitch-client-secret", "", "The Twitch Integration Client secret")
	fs.StringVar(&c.TwitchRedirectURI, "twitch-redirect-uri", "", "The Twitch redirect URI")

	// VDO.Ninja monitoring
	fs.IntVar(&c.VDOPollingIntervalSeconds, "vdo-polling-interval-seconds", 60, "VDO.Ninja stream polling interval in seconds: whole seconds dividing a minute, or whole minutes dividing an hour; the poll runs 17s past each boundary")

	// Human check (Cloudflare Turnstile)
	fs.StringVar(&c.TurnstileSecret, "turnstile-secret", "", "Cloudflare Turnstile secret key for the human check")
	fs.StringVar(&c.HumanCheckCookieKey, "human-check-cookie-key", "", "HMAC key for the cookie set after a passed human check")

	// Web push (VAPID)
	fs.StringVar(&c.VAPIDPublicKey, "vapid-public-key", "", "the VAPID public key for web push, made by cmd/vapid-keys")
	fs.StringVar(&c.VAPIDPrivateKey, "vapid-private-key", "", "the VAPID private key for web push, made by cmd/vapid-keys")
	fs.StringVar(&c.VAPIDSubject, "vapid-subject", "", "the mailto: or https: contact that push services see")
	fs.StringVar(&c.PushTTL, "push-ttl", "", "how long a push service keeps a turn notification for an offline device, as a Go duration")

	// For password hashing:
	fs.IntVar(&c.ArgonConfig.Keylen, "argon-key-len", 32, "the Argon key length")
	fs.IntVar(&c.ArgonConfig.Time, "argon-time", 1, "the Argon time")
	fs.IntVar(&c.ArgonConfig.Memory, "argon-memory", 64*1024, "the Argon memory (KB)")
	fs.IntVar(&c.ArgonConfig.Threads, "argon-threads", 1, "the Argon threads")
	err = fs.Parse(args)
	// build the DB conn string from the passed-in DB arguments
	c.DBConnUri = common.PostgresConnUri(c.DBHost, c.DBPort, c.DBName, c.DBUser, c.DBPassword, c.DBSSLMode)
	c.DBConnDSN = common.PostgresConnDSN(c.DBHost, c.DBPort, c.DBName, c.DBUser, c.DBPassword, c.DBSSLMode)

	return err
}

// RefereeServes reports whether xwordgame decides a game's moves rather than
// macondo, by XwordgameReferee. Correspondence games go last: a bad
// real-time game is over in twenty minutes, a bad correspondence game carries
// a broken position for weeks. Anything but "realtime" or "all" is off.
func (c *Config) RefereeServes(correspondence bool) bool {
	switch c.XwordgameReferee {
	case "all":
		return true
	case "realtime":
		return !correspondence
	}
	return false
}

// WithContext stores the config in the passed-in context, returning a new context. Context.
func (c *Config) WithContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, ctxKeyword, c)
}

func (c *Config) MacondoConfig() *macondoconfig.Config {
	return c.macondoConfig
}

func (c *Config) WGLConfig() *wglconfig.Config {
	return c.macondoConfig.WGLConfig()
}

// ctx gets the config from the context, or an error if no config is found.
func Ctx(ctx context.Context) (*Config, error) {
	ctxConfig, ok := ctx.Value(ctxKeyword).(*Config)
	if !ok {
		return nil, errors.New("config in context is not ok")
	}
	if ctxConfig == nil {
		return nil, errors.New("config in context is nil")
	}
	return ctxConfig, nil
}

var defaultConfig = &Config{
	macondoConfig: macondoconfig.DefaultConfig(),
}

func DefaultConfig() *Config {
	return defaultConfig
}

func CtxMiddlewareGenerator(config *Config) (mw func(http.Handler) http.Handler) {
	mw = func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := config.WithContext(r.Context())
			r = r.WithContext(ctx)
			h.ServeHTTP(w, r)
		})
	}
	return
}
