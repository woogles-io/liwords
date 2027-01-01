package main

import (
	"context"
	"fmt"
	"os"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/woogles-io/liwords/pkg/stores/clickhouse"
	commondb "github.com/woogles-io/liwords/pkg/stores/common"
	"google.golang.org/protobuf/encoding/protojson"

	macondoconfig "github.com/domino14/macondo/config"

	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/puzzles"
	gamestore "github.com/woogles-io/liwords/pkg/stores/game"
	puzzlesstore "github.com/woogles-io/liwords/pkg/stores/puzzles"
	"github.com/woogles-io/liwords/pkg/stores/user"
	"github.com/woogles-io/liwords/pkg/utilities"
	pb "github.com/woogles-io/liwords/rpc/api/proto/puzzle_service"
)

// Example:
// go run . '{"bot_vs_bot":true,"lexicon":"CSW21","letter_distribution":"english","sql_offset":0,"game_consideration_limit":1000000,"game_creation_limit":100,"request":{"buckets":[{"size":50,"includes":["EQUITY"],"excludes":[]}]}}'

func main() {
	req := &pb.PuzzleGenerationJobRequest{}
	err := protojson.Unmarshal([]byte(os.Args[1]), req)
	if err != nil {
		panic(err)
	}
	zerolog.SetGlobalLevel(zerolog.InfoLevel)
	log.Info().Interface("req", req).Msg("requested-job")
	cfg := &config.Config{}
	// Only load config from environment variables:
	cfg.Load(nil)
	cfg.MacondoConfig().Set(macondoconfig.ConfigDefaultLexicon, req.Lexicon)
	cfg.MacondoConfig().Set(macondoconfig.ConfigDefaultLetterDistribution, req.LetterDistribution)
	ctx := context.Background()

	pool, err := commondb.OpenDB(cfg.DBHost, cfg.DBPort, cfg.DBName, cfg.DBUser, cfg.DBPassword, cfg.DBSSLMode)
	if err != nil {
		panic(err)
	}

	us, err := user.NewDBStore(pool)
	if err != nil {
		panic(err)
	}

	tempgs, err := gamestore.NewDBStore(cfg, us, pool)
	if err != nil {
		panic(err)
	}

	gs := tempgs

	ps, err := puzzlesstore.NewDBStore(pool)
	if err != nil {
		panic(err)
	}

	// A finished game's turns are only in its S3 copy.
	if bucket := os.Getenv("GAMEHISTORY_UPLOAD_BUCKET"); bucket != "" {
		awscfg, err := awsconfig.LoadDefaultConfig(ctx)
		if err != nil {
			panic(err)
		}
		gs.SetHistoryFetcher(gamestore.NewHistoryArchiver(bucket, s3.NewFromConfig(awscfg, utilities.CustomClientOptions), nil))
	} else {
		log.Warn().Msg("GAMEHISTORY_UPLOAD_BUCKET is not set: archived games can't be read")
	}

	// Without it the job fails, and its log says why.
	var candidates puzzles.StatsCandidates
	if cfg.ClickHouseAddr != "" {
		candidates.DB, err = clickhouse.Open(ctx, clickhouse.Config{Addr: cfg.ClickHouseAddr,
			Database: cfg.ClickHouseDatabase, User: cfg.ClickHouseReaderUser, Password: cfg.ClickHouseReaderPassword})
		if err != nil {
			panic(err)
		}
		defer candidates.DB.Close()
	}

	id, err := puzzles.Generate(ctx, cfg, gs, ps, candidates, req)
	if err != nil {
		panic(err)
	}
	info, err := puzzles.GetJobInfoString(ctx, ps, id)
	if err != nil {
		panic(err)
	}
	fmt.Println(info)
}
