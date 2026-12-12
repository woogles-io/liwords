package analysis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	goversion "github.com/hashicorp/go-version"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	nats "github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	macondo "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/entity"
	owstores "github.com/woogles-io/liwords/pkg/omgwords/stores"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/pkg/user"
	pb "github.com/woogles-io/liwords/rpc/api/proto/analysis_service"
	ipc "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// MinMacondoVersion is the minimum macondo worker version accepted.
// Workers older than this are rejected at ClaimJob.
const MinMacondoVersion = "v1.0.2"

const (
	// maxActiveClaimsPerWorker caps how many jobs one worker holds at once.
	// The macondo worker runs one job at a time; the slack covers a restart
	// while its previous claim is still waiting to be reclaimed.
	maxActiveClaimsPerWorker = 2
	// MaxSubmitResultBytes caps a SubmitResult request. The largest real
	// result is ~1.2 MB of JSON; the cap is applied to the queue service in
	// cmd/liwords-api.
	MaxSubmitResultBytes = 4 << 20
	// maxResultTurns bounds a submitted result; real games top out near 320.
	maxResultTurns              = 500
	dailyAnalysisLimitRegular   = int64(15)
	dailyAnalysisLimitVolunteer = int64(30)
)

// normalizeMacondoVersion strips the git-describe suffix (-N-gHASH) so that
// "v0.12.3-3-gabcdef" (3 commits after v0.12.3) compares as >= "v0.12.3".
// Dev builds that report "dev" or an empty string are allowed through.
func normalizeMacondoVersion(v string) string {
	if v == "" || v == "dev" {
		return "" // treated as missing/invalid
	}
	// git describe produces "v0.12.3-N-gHASH" for commits after a tag.
	// Strip the "-N-gHASH" tail so version comparison works correctly.
	parts := strings.Split(v, "-")
	if len(parts) >= 3 {
		tail := parts[len(parts)-1]
		commitCount := parts[len(parts)-2]
		allDigits := len(commitCount) > 0
		for _, c := range commitCount {
			if c < '0' || c > '9' {
				allDigits = false
				break
			}
		}
		if allDigits && strings.HasPrefix(tail, "g") {
			return strings.Join(parts[:len(parts)-2], "-")
		}
	}
	return v
}

// checkMacondoVersion returns an error if the reported version is older than MinMacondoVersion.
func checkMacondoVersion(reported string) error {
	normalized := normalizeMacondoVersion(reported)
	if normalized == "" {
		return fmt.Errorf("macondo version not reported; build with 'make' to inject version")
	}
	v, err := goversion.NewVersion(normalized)
	if err != nil {
		return fmt.Errorf("unrecognized macondo version %q; build with 'make' to inject version", reported)
	}
	min, _ := goversion.NewVersion(MinMacondoVersion)
	if v.LessThan(min) {
		return fmt.Errorf("macondo version %s is older than minimum required %s", reported, MinMacondoVersion)
	}
	return nil
}

var tracer = otel.Tracer("analysis")

// userRequestPriority is the queue priority of a job a user asked for: ahead
// of automatic league analysis, at 0.
const userRequestPriority = 5

type GameStore interface {
	Get(ctx context.Context, id string) (*entity.Game, error)
	GetMetadata(ctx context.Context, id string) (*ipc.GameInfoResponse, error)
}

// GameDocumentStore reads annotated games, which live as game documents.
type GameDocumentStore interface {
	GetDocument(ctx context.Context, id string) (*ipc.GameDocument, error)
}

type AnalysisService struct {
	userStore user.Store
	gameStore GameStore
	queries   *models.Queries
	natsconn  *nats.Conn
	dbPool    *pgxpool.Pool
	// resultStore holds analysis results; without one, results can be neither
	// stored nor served.
	resultStore ResultStore
	// docStore reads annotated games, to tell whether one was edited after it
	// was analyzed. Without one, no analysis is ever reported out of date.
	docStore GameDocumentStore
}

func NewAnalysisService(userStore user.Store, gameStore GameStore, queries *models.Queries, dbPool *pgxpool.Pool) *AnalysisService {
	return &AnalysisService{
		userStore: userStore,
		gameStore: gameStore,
		queries:   queries,
		dbPool:    dbPool,
	}
}

// SetResultStore sets where analysis results are stored and read from.
func (s *AnalysisService) SetResultStore(rs ResultStore) {
	s.resultStore = rs
}

// SetGameDocumentStore sets where annotated games are read from.
func (s *AnalysisService) SetGameDocumentStore(ds GameDocumentStore) {
	s.docStore = ds
}

// annotatedGame returns the game document of an annotated game, or nil for a
// native game (which has none) or when no document store is configured.
func (s *AnalysisService) annotatedGame(ctx context.Context, gameID string) (*ipc.GameDocument, error) {
	if s.docStore == nil {
		return nil, nil
	}
	doc, err := s.docStore.GetDocument(ctx, gameID)
	if errors.Is(err, owstores.ErrDoesNotExist) {
		return nil, nil
	}
	return doc, err
}

// currentAnnotatedGame is annotatedGame for serving an analysis, where the
// game is only used to say more about the result: a game that can't be read
// is logged and treated as native, rather than failing the request.
func (s *AnalysisService) currentAnnotatedGame(ctx context.Context, gameID string) *ipc.GameDocument {
	doc, err := s.annotatedGame(ctx, gameID)
	if err != nil {
		log.Warn().Err(err).Str("game_id", gameID).Msg("could not read annotated game for its analysis")
		return nil
	}
	return doc
}

// recordGameFingerprint stores the fingerprint of the game a worker just
// claimed, which it is about to download and analyze. Taking it now rather
// than on submission can only err one way: an edit landing between the claim
// and the download makes a current analysis look out of date, which costs a
// reanalysis; it never makes an out-of-date one look current.
func (s *AnalysisService) recordGameFingerprint(ctx context.Context, jobID uuid.UUID, gameID string, worker pgtype.Text) {
	var fp pgtype.Text
	doc, err := s.annotatedGame(ctx, gameID)
	if err != nil {
		// Leave it NULL; the result is then checked by lining up its turns.
		log.Warn().Err(err).Str("job_id", jobID.String()).Msg("could not read game to fingerprint it")
	} else if doc != nil {
		fp = pgtype.Text{String: GameFingerprint(doc), Valid: true}
	}
	if err := s.queries.SetJobGameFingerprint(ctx, models.SetJobGameFingerprintParams{
		GameFingerprint:   fp,
		ID:                jobID,
		ClaimedByUserUuid: worker,
	}); err != nil {
		log.Warn().Err(err).Str("job_id", jobID.String()).Msg("could not store game fingerprint")
	}
}

// deleteResult removes an object no job points to, in the background and
// best-effort: a leftover object costs storage, nothing else.
func (s *AnalysisService) deleteResult(ctx context.Context, key string) {
	go func() {
		if err := s.resultStore.Delete(context.WithoutCancel(ctx), key); err != nil {
			log.Warn().Err(err).Str("s3_key", key).Msg("failed to delete unreferenced analysis result")
		}
	}()
}

func (s *AnalysisService) SetNatsConn(nc *nats.Conn) {
	s.natsconn = nc
}

func (s *AnalysisService) ClaimJob(
	ctx context.Context,
	req *connect.Request[pb.ClaimJobRequest],
) (*connect.Response[pb.ClaimJobResponse], error) {

	// Authenticate via API key (from middleware)
	apiKey, err := apiserver.GetAPIKey(ctx)
	if err != nil {
		return nil, apiserver.Unauthenticated("API key required")
	}

	user, err := s.userStore.GetByAPIKey(ctx, apiKey)
	if err != nil {
		return nil, apiserver.Unauthenticated("invalid API key")
	}

	// Reject workers that are too old.
	if err := checkMacondoVersion(req.Msg.MacondoVersion); err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition,
			fmt.Errorf("%w (minimum: %s)", err, MinMacondoVersion))
	}

	// Claim next job
	userUUID := pgtype.Text{String: user.UUID, Valid: true}
	job, err := s.queries.ClaimNextJob(ctx, models.ClaimNextJobParams{
		Worker:    userUUID,
		MaxActive: maxActiveClaimsPerWorker,
	})
	if err != nil {
		// No jobs available, this worker already holds its limit, or another
		// error - treat as no jobs
		return connect.NewResponse(&pb.ClaimJobResponse{
			NoJobs: true,
		}), nil
	}

	// Parse config JSON
	var config pb.AnalysisConfig
	if err := json.Unmarshal(job.ConfigJson, &config); err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("invalid config: %w", err))
	}

	s.recordGameFingerprint(ctx, job.ID, job.GameID, userUUID)

	log.Info().
		Str("job_id", job.ID.String()).
		Str("game_id", job.GameID).
		Str("user", user.Username).
		Msg("job claimed")

	return connect.NewResponse(&pb.ClaimJobResponse{
		NoJobs: false,
		JobId:  job.ID.String(),
		GameId: job.GameID,
		Config: &config,
	}), nil
}

func (s *AnalysisService) Heartbeat(
	ctx context.Context,
	req *connect.Request[pb.HeartbeatRequest],
) (*connect.Response[pb.HeartbeatResponse], error) {

	apiKey, err := apiserver.GetAPIKey(ctx)
	if err != nil {
		return nil, apiserver.Unauthenticated("API key required")
	}

	user, err := s.userStore.GetByAPIKey(ctx, apiKey)
	if err != nil {
		return nil, apiserver.Unauthenticated("invalid API key")
	}

	jobID, err := uuid.Parse(req.Msg.JobId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid job_id")
	}

	userUUID := pgtype.Text{String: user.UUID, Valid: true}
	err = s.queries.UpdateHeartbeat(ctx, models.UpdateHeartbeatParams{
		ID:                jobID,
		ClaimedByUserUuid: userUUID,
	})

	if err != nil {
		// Job was reclaimed or doesn't exist
		return connect.NewResponse(&pb.HeartbeatResponse{
			Continue: false,
		}), nil
	}

	return connect.NewResponse(&pb.HeartbeatResponse{
		Continue: true,
	}), nil
}

func (s *AnalysisService) SubmitResult(
	ctx context.Context,
	req *connect.Request[pb.SubmitResultRequest],
) (*connect.Response[pb.SubmitResultResponse], error) {

	apiKey, err := apiserver.GetAPIKey(ctx)
	if err != nil {
		return nil, apiserver.Unauthenticated("API key required")
	}

	user, err := s.userStore.GetByAPIKey(ctx, apiKey)
	if err != nil {
		return nil, apiserver.Unauthenticated("invalid API key")
	}

	jobID, err := uuid.Parse(req.Msg.JobId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid job_id")
	}

	// Require the typed result field (v2+); reject old workers sending only bytes.
	result := req.Msg.Result
	if result == nil {
		return connect.NewResponse(&pb.SubmitResultResponse{
			Accepted: false,
			Error:    "missing typed result; upgrade macondo worker to >= " + MinMacondoVersion,
		}), nil
	}

	// Reject a submission this worker no longer holds (e.g. the job was
	// reclaimed and finished by another worker) before uploading anything.
	// CompleteJob re-checks this atomically; this check only saves uploads.
	claim, err := s.queries.GetJobClaim(ctx, jobID)
	if err != nil || claim.ClaimedByUserUuid.String != user.UUID ||
		(claim.Status != "claimed" && claim.Status != "processing") {
		return connect.NewResponse(&pb.SubmitResultResponse{
			Accepted: false,
			Error:    "job not found or already completed",
		}), nil
	}

	// Basic validation
	if len(result.Turns) == 0 {
		// Accept if the game itself has no turns (e.g. aborted before any move).
		// Check if this is an annotated game - there are no zero-turn annotated games
		metadata, err := s.gameStore.GetMetadata(ctx, claim.GameID)
		if err == nil && metadata.Type == ipc.GameType_ANNOTATED {
			return connect.NewResponse(&pb.SubmitResultResponse{
				Accepted: false,
				Error:    "annotated games cannot have zero turns",
			}), nil
		}

		// For regular games, verify it actually has no events
		game, err := s.gameStore.Get(ctx, claim.GameID)
		if err != nil || len(game.History().Events) != 0 {
			return connect.NewResponse(&pb.SubmitResultResponse{
				Accepted: false,
				Error:    "result has no turns",
			}), nil
		}
		// Zero-turn game: fall through to CompleteJob with the empty result.
		log.Info().Str("job_id", jobID.String()).Str("game_id", claim.GameID).Msg("accepting empty analysis for zero-turn game")
	}

	if len(result.Turns) != 0 && len(result.PlayerSummaries) != 2 {
		return connect.NewResponse(&pb.SubmitResultResponse{
			Accepted: false,
			Error:    "result must have 2 player summaries",
		}), nil
	}

	if err := checkResultBounds(result); err != nil {
		return connect.NewResponse(&pb.SubmitResultResponse{
			Accepted: false,
			Error:    err.Error(),
		}), nil
	}

	// Store the result. A zero-turn result has nothing worth an object.
	if s.resultStore == nil {
		log.Error().Str("job_id", jobID.String()).Msg("no analysis result store configured (ANALYSIS_UPLOAD_BUCKET)")
		return connect.NewResponse(&pb.SubmitResultResponse{
			Accepted: false,
			Error:    "server cannot store results right now; please retry later",
		}), nil
	}
	var resultKey pgtype.Text
	if len(result.Turns) > 0 {
		key := ResultKey(claim.GameID, jobID)
		if err := s.resultStore.Put(ctx, key, result); err != nil {
			log.Error().Err(err).Str("job_id", jobID.String()).Msg("failed to store analysis result")
			return connect.NewResponse(&pb.SubmitResultResponse{
				Accepted: false,
				Error:    "failed to store result; please retry",
			}), nil
		}
		resultKey = pgtype.Text{String: key, Valid: true}
	}

	userUUID := pgtype.Text{String: user.UUID, Valid: true}
	mi0, mi1, version := SummaryColumns(result)
	completedJob, err := s.queries.CompleteJob(ctx, models.CompleteJobParams{
		ResultS3Key:         resultKey,
		Player0MistakeIndex: mi0,
		Player1MistakeIndex: mi1,
		AnalysisVersion:     version,
		ID:                  jobID,
		ClaimedByUserUuid:   userUUID,
	})

	if err != nil {
		// Lost the job between the claim check and here; the object we just
		// stored is referenced by nothing.
		if resultKey.Valid {
			s.deleteResult(ctx, resultKey.String)
		}
		return connect.NewResponse(&pb.SubmitResultResponse{
			Accepted: false,
			Error:    "job not found or already completed",
		}), nil
	}

	// A reanalysis replaces the job's previous object.
	if prev := completedJob.PreviousS3Key; prev.Valid && prev.String != resultKey.String {
		s.deleteResult(ctx, prev.String)
	}

	log.Info().
		Str("job_id", jobID.String()).
		Str("game_id", completedJob.GameID).
		Str("user", user.Username).
		Int32("duration_ms", completedJob.DurationMs).
		Msg("result accepted")

	// Refresh league standings' mistake index if this is a league game. This runs
	// only after CompleteJob has stored the result, and rebuilds the totals from
	// stored results, so a rejected, duplicate or late submission can't skew them.
	// context.WithoutCancel preserves the otel trace context while detaching from
	// the request cancellation (which fires as soon as we return a response).
	go s.updateLeagueMistakeIndex(context.WithoutCancel(ctx), completedJob.GameID)

	// Notify the requesting user via WebSocket if this was a user-requested analysis.
	if s.natsconn != nil && completedJob.RequestedByUserUuid.Valid {
		evt := entity.WrapEvent(&ipc.AnalysisCompleteEvent{GameId: completedJob.GameID}, ipc.MessageType_ANALYSIS_COMPLETE)
		if bts, err := evt.Serialize(); err == nil {
			if err := s.natsconn.Publish("user."+completedJob.RequestedByUserUuid.String, bts); err != nil {
				log.Err(err).Str("game_id", completedJob.GameID).Msg("failed to publish analysis complete notification")
			}
		}
	}

	return connect.NewResponse(&pb.SubmitResultResponse{
		Accepted: true,
	}), nil
}

// updateLeagueMistakeIndex refreshes league standings' mistake index after an analysis completes.
// Runs asynchronously (best-effort) so failures don't affect the SubmitResult response;
// the next refresh of the division repairs anything a failure leaves behind.
func (s *AnalysisService) updateLeagueMistakeIndex(ctx context.Context, gameID string) {
	ctx, span := tracer.Start(ctx, "analysis.updateLeagueMistakeIndex",
		trace.WithAttributes(attribute.String("game.id", gameID)),
	)
	defer span.End()
	refreshLeagueMistakeIndex(ctx, s.queries, gameID)
}

// refreshLeagueMistakeIndex rebuilds the mistake index totals of the division a game
// belongs to from the stored analysis results. It is idempotent.
func refreshLeagueMistakeIndex(ctx context.Context, queries *models.Queries, gameID string) {
	gameInfo, err := queries.GetGameLeagueInfo(ctx, pgtype.Text{String: gameID, Valid: true})
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Debug().Str("game_id", gameID).Msg("game not found, skipping mistake index update")
		} else {
			log.Error().Err(err).Str("game_id", gameID).Msg("failed to get game league info for mistake index update")
		}
		return
	}
	if !gameInfo.LeagueDivisionID.Valid {
		return // not a league game
	}

	divisionID, err := uuid.FromBytes(gameInfo.LeagueDivisionID.Bytes[:])
	if err != nil {
		log.Error().Err(err).Str("game_id", gameID).Msg("failed to parse division UUID for mistake index")
		return
	}

	if err := queries.RefreshDivisionMistakeIndex(ctx, divisionID); err != nil {
		log.Error().Err(err).
			Str("game_id", gameID).
			Str("division_id", divisionID.String()).
			Msg("failed to refresh league mistake index")
		return
	}

	log.Info().
		Str("game_id", gameID).
		Str("division_id", divisionID.String()).
		Msg("refreshed league standings mistake index")
}

// checkResultBounds rejects results no real analysis could produce. macondo
// analyzes at most one turn per game event, and each turn adds at most 1.0 to
// its player's mistake index (Small 0.2, Medium 0.5, Large 1.0), so a mistake
// index lies between 0 and the number of turns.
func checkResultBounds(result *macondo.GameAnalysisResult) error {
	turns := result.GetTurns()
	if len(turns) > maxResultTurns {
		return fmt.Errorf("result has %d turns; at most %d allowed", len(turns), maxResultTurns)
	}
	for _, t := range turns {
		if t.GetPlayerIndex() != 0 && t.GetPlayerIndex() != 1 {
			return fmt.Errorf("turn %d has invalid player index %d", t.GetTurnNumber(), t.GetPlayerIndex())
		}
	}
	for i, ps := range result.GetPlayerSummaries() {
		mi := ps.GetMistakeIndex()
		if math.IsNaN(mi) || mi < 0 || mi > float64(len(turns)) {
			return fmt.Errorf("player %d mistake index %v is out of range", i, mi)
		}
	}
	return nil
}

// SummaryColumns returns the analysis_jobs summary columns for result: each
// player's mistake index (NULL when that player has no summary, as in a
// zero-turn game) and the analysis version.
func SummaryColumns(result *macondo.GameAnalysisResult) (mi0, mi1 pgtype.Float8, version pgtype.Int4) {
	summaries := result.GetPlayerSummaries()
	if len(summaries) > 0 && summaries[0] != nil {
		mi0 = pgtype.Float8{Float64: summaries[0].GetMistakeIndex(), Valid: true}
	}
	if len(summaries) > 1 && summaries[1] != nil {
		mi1 = pgtype.Float8{Float64: summaries[1].GetMistakeIndex(), Valid: true}
	}
	return mi0, mi1, pgtype.Int4{Int32: result.GetAnalysisVersion(), Valid: true}
}

const maxFailJobErrorLen = 1024

// failJobReason is a worker's reason for a failed job as it is kept (and
// shown to the players): valid UTF-8 (Postgres refuses other text), at most
// maxFailJobErrorLen bytes, cut between characters.
func failJobReason(msg string) string {
	msg = strings.ToValidUTF8(msg, "\uFFFD")
	if len(msg) <= maxFailJobErrorLen {
		return msg
	}
	cut := maxFailJobErrorLen
	for cut > 0 && !utf8.RuneStart(msg[cut]) {
		cut--
	}
	return msg[:cut]
}

// FailJob marks a job as permanently failed. Workers call this when they
// recover from a panic on a deterministically corrupt game, or when a turn
// fails again on a fresh engine, so the job doesn't waste its remaining
// retry budget on other volunteers. The reason is shown to the players.
func (s *AnalysisService) FailJob(
	ctx context.Context,
	req *connect.Request[pb.FailJobRequest],
) (*connect.Response[pb.FailJobResponse], error) {

	apiKey, err := apiserver.GetAPIKey(ctx)
	if err != nil {
		return nil, apiserver.Unauthenticated("API key required")
	}

	user, err := s.userStore.GetByAPIKey(ctx, apiKey)
	if err != nil {
		return nil, apiserver.Unauthenticated("invalid API key")
	}

	jobID, err := uuid.Parse(req.Msg.JobId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid job_id")
	}

	errMsg := failJobReason(req.Msg.ErrorMessage)

	userUUID := pgtype.Text{String: user.UUID, Valid: true}
	if err := s.queries.FailJob(ctx, models.FailJobParams{
		ErrorMessage:      pgtype.Text{String: errMsg, Valid: true},
		ID:                jobID,
		ClaimedByUserUuid: userUUID,
	}); err != nil {
		log.Warn().Err(err).Str("job_id", req.Msg.JobId).Str("user", user.Username).Msg("FailJob: job not found or not owned by worker")
		return connect.NewResponse(&pb.FailJobResponse{Accepted: false}), nil
	}

	log.Info().Str("job_id", req.Msg.JobId).Str("user", user.Username).Str("error", errMsg).Msg("job marked as failed by worker")
	return connect.NewResponse(&pb.FailJobResponse{Accepted: true}), nil
}

// ReclaimStaleJobs gives back analysis jobs whose workers stopped reporting,
// so another worker can take them. A job; its schedule is in
// cmd/liwords-api/jobs.go.
func (s *AnalysisService) ReclaimStaleJobs(ctx context.Context) error {
	return s.queries.ReclaimStaleJobs(ctx)
}

// RequestAnalysis handles user request to analyze their game
func (s *AnalysisService) RequestAnalysis(
	ctx context.Context,
	req *connect.Request[pb.RequestAnalysisRequest],
) (*connect.Response[pb.RequestAnalysisResponse], error) {

	// Get authenticated user
	user, err := apiserver.AuthUser(ctx, s.userStore)
	if err != nil {
		return nil, err
	}

	gameID := req.Msg.GameId
	if gameID == "" {
		return nil, apiserver.InvalidArg("game_id is required")
	}

	// Fetch game metadata first to check game type and basic info
	metadata, err := s.gameStore.GetMetadata(ctx, gameID)
	if err != nil {
		return nil, apiserver.InvalidArg("game not found")
	}

	// Check if game has ended
	// For annotated games, query the JSON document's endReason field
	gameHasEnded := false
	if metadata.Type == ipc.GameType_ANNOTATED {
		// Query just the endReason field from the JSON document column
		// The JSON stores endReason as a string enum value like "STANDARD", "TIME", etc.
		var endReasonStr string
		err := s.dbPool.QueryRow(ctx,
			`SELECT document->>'endReason' FROM game_documents WHERE game_id = $1`,
			gameID).Scan(&endReasonStr)
		if err != nil {
			if err == pgx.ErrNoRows {
				return nil, apiserver.InvalidArg("annotated game document not found")
			}
			return nil, err
		}
		// Game has ended if endReason is not "NONE" (or empty/null)
		gameHasEnded = endReasonStr != "" && endReasonStr != "NONE"
	} else {
		// For regular games, use metadata's GameEndReason
		gameHasEnded = metadata.GameEndReason != ipc.GameEndReason_NONE
	}

	if !gameHasEnded {
		return connect.NewResponse(&pb.RequestAnalysisResponse{
			Status:  pb.RequestAnalysisResponse_GAME_NOT_ENDED,
			Message: "Game must be completed before requesting analysis",
		}), nil
	}

	// Authorization check removed - anyone can request analysis for any completed game

	// Check if variant is supported (only classic for now)
	variantName := ""
	if metadata.GameRequest != nil && metadata.GameRequest.Rules != nil {
		variantName = metadata.GameRequest.Rules.VariantName
	}
	if variantName != "classic" && variantName != "" {
		return connect.NewResponse(&pb.RequestAnalysisResponse{
			Status:  pb.RequestAnalysisResponse_INVALID_VARIANT,
			Message: "Analysis is only available for classic games",
		}), nil
	}

	// Check for existing analysis job
	existingJob, err := s.queries.GetJobByGameID(ctx, gameID)
	if err == nil {
		// Job exists - check if we should allow re-requesting
		if existingJob.Status == "failed" {
			// Always allow re-requesting failed jobs
			log.Info().
				Str("game_id", gameID).
				Str("previous_job_id", existingJob.ID.String()).
				Msg("re-requesting analysis for previously failed job")
		} else if req.Msg.Force && existingJob.Status == "completed" {
			// Force re-analysis is allowed for legacy (v0) results, and for
			// games edited since they were analyzed.
			if existingJob.AnalysisVersion.Int32 >= 2 {
				if !s.completedJobGameChanged(ctx, existingJob) {
					return connect.NewResponse(&pb.RequestAnalysisResponse{
						Status:  pb.RequestAnalysisResponse_ALREADY_REQUESTED,
						Message: "Analysis is already up to date",
						JobId:   existingJob.ID.String(),
					}), nil
				}
				return s.requeueChangedGame(ctx, user, existingJob)
			}
			// Legacy result — reset the existing job back to pending (same as admin RequeueAnalysis)
			// Keep the old result: standings keep counting it until the new analysis lands
			if err := s.queries.ResetAnalysisJobKeepResult(ctx, existingJob.ID); err != nil {
				log.Error().Err(err).Str("job_id", existingJob.ID.String()).Msg("failed to reset legacy job for re-analysis")
				return nil, apiserver.InternalErr(fmt.Errorf("failed to reset legacy job: %w", err))
			}
			log.Info().
				Str("game_id", gameID).
				Str("previous_job_id", existingJob.ID.String()).
				Msg("reset legacy v0 analysis job for re-analysis")
			queuePos, err := s.queries.GetQueuePosition(ctx, existingJob.ID)
			if err != nil {
				queuePos = 1
			}
			return connect.NewResponse(&pb.RequestAnalysisResponse{
				Status:        pb.RequestAnalysisResponse_SUCCESS,
				Message:       fmt.Sprintf("Re-analysis queued! You are #%d in the queue.", queuePos),
				JobId:         existingJob.ID.String(),
				QueuePosition: queuePos,
			}), nil
		} else {
			// Job is pending, processing, or completed (not force)
			queuePos := int32(0)
			if existingJob.Status == "pending" {
				pos, err := s.queries.GetQueuePosition(ctx, existingJob.ID)
				if err == nil {
					queuePos = int32(pos)
				}
			}

			return connect.NewResponse(&pb.RequestAnalysisResponse{
				Status:        pb.RequestAnalysisResponse_ALREADY_REQUESTED,
				Message:       "Analysis has already been requested for this game",
				JobId:         existingJob.ID.String(),
				QueuePosition: queuePos,
			}), nil
		}
	}

	if limited, err := s.rateLimited(ctx, user); err != nil || limited != nil {
		return limited, err
	}

	// Create analysis job with higher priority for user requests
	config := map[string]interface{}{
		"sim_plays_early_mid":        40,
		"sim_plies_early_mid":        5,
		"sim_stop_early_mid":         99,
		"sim_plays_early_preendgame": 80,
		"sim_plies_early_preendgame": 10,
		"sim_stop_early_preendgame":  99,
		"peg_early_cutoff":           true,
		"threads":                    0,
	}

	configJSON, err := json.Marshal(config)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to marshal config: %w", err))
	}

	priority := pgtype.Int4{Int32: userRequestPriority, Valid: true}
	requestedBy := pgtype.Text{String: user.UUID, Valid: true}

	jobID, err := s.queries.CreateUserRequestedJob(ctx, models.CreateUserRequestedJobParams{
		GameID:              gameID,
		ConfigJson:          configJSON,
		Priority:            priority,
		RequestedByUserUuid: requestedBy,
	})

	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to create analysis job: %w", err))
	}

	// Record the request for rate limiting
	err = s.queries.RecordUserAnalysisRequest(ctx, models.RecordUserAnalysisRequestParams{
		UserUuid: user.UUID,
		GameID:   gameID,
		JobID:    pgtype.UUID{Bytes: jobID, Valid: true},
	})
	if err != nil {
		log.Error().Err(err).Msg("failed to record user analysis request")
		// Don't fail the request, job was created successfully
	}

	// Get queue position
	queuePos, err := s.queries.GetQueuePosition(ctx, jobID)
	if err != nil {
		queuePos = 1 // fallback
	}

	log.Info().
		Str("job_id", jobID.String()).
		Str("game_id", gameID).
		Str("user", user.Username).
		Int32("queue_position", queuePos).
		Msg("user requested analysis")

	return connect.NewResponse(&pb.RequestAnalysisResponse{
		Status:        pb.RequestAnalysisResponse_SUCCESS,
		Message:       fmt.Sprintf("Analysis queued successfully! You are #%d in the queue.", queuePos),
		JobId:         jobID.String(),
		QueuePosition: queuePos,
	}), nil
}

// rateLimited returns a RATE_LIMITED response if the user has used up today's
// analysis requests, and nil if they may make another.
// Volunteers (users who have completed analysis jobs) get 30 per day.
// Regular users get 15 per day.
func (s *AnalysisService) rateLimited(ctx context.Context, user *entity.User) (*connect.Response[pb.RequestAnalysisResponse], error) {
	requestCount, err := s.queries.GetUserRequestCountToday(ctx, user.UUID)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to check rate limit: %w", err))
	}

	// Check if user has contributed to analysis (completed any jobs)
	jobCount, err := s.queries.GetUserJobCount(ctx, pgtype.Text{String: user.UUID, Valid: true})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to check contributor status: %w", err))
	}

	isContributor := jobCount > 0
	dailyLimit := dailyAnalysisLimitRegular
	if isContributor {
		dailyLimit = dailyAnalysisLimitVolunteer
	}

	if requestCount < dailyLimit {
		return nil, nil
	}
	message := fmt.Sprintf("You have reached the daily limit of %d analysis requests. Please try again tomorrow.", dailyLimit)
	if !isContributor {
		message += fmt.Sprintf(" Volunteers who run the analysis worker get %d requests per day!", dailyAnalysisLimitVolunteer)
	}
	return connect.NewResponse(&pb.RequestAnalysisResponse{
		Status:  pb.RequestAnalysisResponse_RATE_LIMITED,
		Message: message,
	}), nil
}

// completedJobGameChanged reports whether an annotated game was edited since
// its completed analysis in a way that changes the analysis. The result is only
// read when the job has no fingerprint to compare, so a fingerprinted job costs
// no result-store read.
func (s *AnalysisService) completedJobGameChanged(ctx context.Context, job models.GetJobByGameIDRow) bool {
	doc := s.currentAnnotatedGame(ctx, job.GameID)
	if doc == nil {
		return false
	}
	var result *macondo.GameAnalysisResult
	if !job.GameFingerprint.Valid {
		r, err := s.loadResult(ctx, job)
		if err != nil {
			log.Warn().Err(err).Str("game_id", job.GameID).Msg("could not load analysis result to check it is current")
			return false
		}
		result = r
	}
	return gameChanged(job.GameFingerprint.String, doc, result)
}

// requeueChangedGame reanalyzes a game edited since its analysis. It is a new
// request as far as the user's daily limit goes, since it runs a whole new
// analysis. The old result stays in place until the new one replaces it.
func (s *AnalysisService) requeueChangedGame(ctx context.Context, user *entity.User, job models.GetJobByGameIDRow) (*connect.Response[pb.RequestAnalysisResponse], error) {
	if limited, err := s.rateLimited(ctx, user); err != nil || limited != nil {
		return limited, err
	}
	if err := s.queries.RequeueChangedGameJob(ctx, models.RequeueChangedGameJobParams{
		Priority:            userRequestPriority,
		RequestedByUserUuid: pgtype.Text{String: user.UUID, Valid: true},
		ID:                  job.ID,
	}); err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to requeue analysis: %w", err))
	}
	if err := s.queries.RecordUserAnalysisRequest(ctx, models.RecordUserAnalysisRequestParams{
		UserUuid: user.UUID,
		GameID:   job.GameID,
		JobID:    pgtype.UUID{Bytes: job.ID, Valid: true},
	}); err != nil {
		log.Error().Err(err).Msg("failed to record user analysis request")
	}
	queuePos, err := s.queries.GetQueuePosition(ctx, job.ID)
	if err != nil {
		queuePos = 1
	}
	log.Info().
		Str("job_id", job.ID.String()).
		Str("game_id", job.GameID).
		Str("user", user.Username).
		Int32("queue_position", queuePos).
		Msg("requeued analysis of a game edited since its analysis")
	return connect.NewResponse(&pb.RequestAnalysisResponse{
		Status:        pb.RequestAnalysisResponse_SUCCESS,
		Message:       fmt.Sprintf("Re-analysis queued! You are #%d in the queue.", queuePos),
		JobId:         job.ID.String(),
		QueuePosition: queuePos,
	}), nil
}

// GetAnalysisStatus returns the status of an analysis job for a game
func (s *AnalysisService) GetAnalysisStatus(
	ctx context.Context,
	req *connect.Request[pb.GetAnalysisStatusRequest],
) (*connect.Response[pb.GetAnalysisStatusResponse], error) {

	gameID := req.Msg.GameId
	if gameID == "" {
		return nil, apiserver.InvalidArg("game_id is required")
	}

	job, err := s.queries.GetJobByGameID(ctx, gameID)
	if err != nil {
		return connect.NewResponse(&pb.GetAnalysisStatusResponse{
			Status: pb.GetAnalysisStatusResponse_NOT_FOUND,
		}), nil
	}

	var status pb.GetAnalysisStatusResponse_JobStatus
	switch job.Status {
	case "pending":
		status = pb.GetAnalysisStatusResponse_PENDING
	case "claimed", "processing":
		status = pb.GetAnalysisStatusResponse_PROCESSING
	case "completed":
		status = pb.GetAnalysisStatusResponse_COMPLETED
	case "failed":
		status = pb.GetAnalysisStatusResponse_FAILED
	default:
		status = pb.GetAnalysisStatusResponse_NOT_FOUND
	}

	queuePos := int32(0)
	if job.Status == "pending" {
		pos, err := s.queries.GetQueuePosition(ctx, job.ID)
		if err == nil {
			queuePos = int32(pos)
		}
	}

	errorMsg := ""
	if job.ErrorMessage.Valid {
		errorMsg = job.ErrorMessage.String
	}

	var analysisVersion int32
	if job.Status == "completed" {
		analysisVersion = job.AnalysisVersion.Int32
	}

	return connect.NewResponse(&pb.GetAnalysisStatusResponse{
		Status:          status,
		JobId:           job.ID.String(),
		QueuePosition:   queuePos,
		ErrorMessage:    errorMsg,
		AnalysisVersion: analysisVersion,
	}), nil
}

// GetAnalysisResult returns the completed analysis result
func (s *AnalysisService) GetAnalysisResult(
	ctx context.Context,
	req *connect.Request[pb.GetAnalysisResultRequest],
) (*connect.Response[pb.GetAnalysisResultResponse], error) {

	gameID := req.Msg.GameId
	if gameID == "" {
		return nil, apiserver.InvalidArg("game_id is required")
	}

	job, err := s.queries.GetJobByGameID(ctx, gameID)
	if err != nil || job.Status != "completed" {
		return connect.NewResponse(&pb.GetAnalysisResultResponse{
			Found: false,
		}), nil
	}

	result, err := s.loadResult(ctx, job)
	if err != nil {
		log.Error().Err(err).Str("game_id", gameID).Msg("failed to load analysis result")
		return nil, apiserver.InternalErr(fmt.Errorf("failed to load analysis result: %w", err))
	}

	// Only annotated games can change once over.
	changed := false
	if doc := s.currentAnnotatedGame(ctx, gameID); doc != nil {
		changed = gameChanged(job.GameFingerprint.String, doc, result)
		relabelPlayers(result, doc)
	}

	return connect.NewResponse(&pb.GetAnalysisResultResponse{
		Found:       true,
		Result:      result,
		RunInfo:     runInfoForJob(job),
		GameChanged: changed,
	}), nil
}

// loadResult reads a completed job's result from the result store. A
// completed job without an object is a zero-turn game, whose result is empty.
func (s *AnalysisService) loadResult(ctx context.Context, job models.GetJobByGameIDRow) (*macondo.GameAnalysisResult, error) {
	if !job.ResultS3Key.Valid {
		return &macondo.GameAnalysisResult{}, nil
	}
	if s.resultStore == nil {
		return nil, errors.New("no analysis result store configured (ANALYSIS_UPLOAD_BUCKET)")
	}
	return s.resultStore.Get(ctx, job.ResultS3Key.String)
}

// runInfoForJob summarizes how a completed job was produced. Every timestamp is
// nullable in the schema -- jobs predating worker tracking have no claimed_at --
// so each derived value is reported as 0 rather than a bogus duration when the
// inputs are missing.
func runInfoForJob(job models.GetJobByGameIDRow) *pb.AnalysisRunInfo {
	info := &pb.AnalysisRunInfo{
		AnalyzedByUsername: job.AnalyzedByUsername,
	}
	if job.CompletedAt.Valid {
		info.CompletedAtMs = job.CompletedAt.Time.UnixMilli()
		if job.ClaimedAt.Valid {
			info.DurationMs = job.CompletedAt.Time.Sub(job.ClaimedAt.Time).Milliseconds()
		}
	}
	if job.ClaimedAt.Valid && job.CreatedAt.Valid {
		info.QueueWaitMs = job.ClaimedAt.Time.Sub(job.CreatedAt.Time).Milliseconds()
	}
	return info
}

// maxAnalysisStatusGames is the most games GetGamesAnalysisStatus checks at
// once. The profile page sends the games it has loaded, a few pages' worth.
const maxAnalysisStatusGames = 500

func (s *AnalysisService) GetGamesAnalysisStatus(
	ctx context.Context,
	req *connect.Request[pb.GetGamesAnalysisStatusRequest],
) (*connect.Response[pb.GetGamesAnalysisStatusResponse], error) {

	if len(req.Msg.GameIds) == 0 {
		return connect.NewResponse(&pb.GetGamesAnalysisStatusResponse{}), nil
	}
	if len(req.Msg.GameIds) > maxAnalysisStatusGames {
		return nil, apiserver.InvalidArg(fmt.Sprintf("at most %d games per request", maxAnalysisStatusGames))
	}

	rows, err := s.queries.GetAnalyzedGames(ctx, req.Msg.GameIds)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get analyzed games: %w", err))
	}

	resp := &pb.GetGamesAnalysisStatusResponse{}
	for _, r := range rows {
		resp.AnalyzedGameIds = append(resp.AnalyzedGameIds, r.GameID)
		resp.Games = append(resp.Games, &pb.GameMistakeIndexes{
			GameId:              r.GameID,
			Player0MistakeIndex: optFloat(r.Player0MistakeIndex),
			Player1MistakeIndex: optFloat(r.Player1MistakeIndex),
		})
	}
	return connect.NewResponse(resp), nil
}

// optFloat is a nullable column as an optional proto field.
func optFloat(f pgtype.Float8) *float64 {
	if !f.Valid {
		return nil
	}
	return &f.Float64
}

// EnqueueGameForAnalysis creates an analysis job for a completed game
func EnqueueGameForAnalysis(ctx context.Context, queries *models.Queries, gameID string, priority int) error {
	// Default analysis configuration
	config := map[string]interface{}{
		"sim_plays_early_mid":        40,
		"sim_plies_early_mid":        5,
		"sim_stop_early_mid":         99,
		"sim_plays_early_preendgame": 80,
		"sim_plies_early_preendgame": 10,
		"sim_stop_early_preendgame":  99,
		"peg_early_cutoff":           true,
		"threads":                    0, // worker chooses
	}

	configJSON, err := json.Marshal(config)
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}

	priorityPG := pgtype.Int4{Int32: int32(priority), Valid: true}
	jobID, err := queries.CreateAnalysisJob(ctx, models.CreateAnalysisJobParams{
		GameID:     gameID,
		ConfigJson: configJSON,
		Priority:   priorityPG,
	})

	if err != nil {
		return fmt.Errorf("failed to create analysis job: %w", err)
	}

	log.Info().
		Str("job_id", jobID.String()).
		Str("game_id", gameID).
		Int("priority", priority).
		Msg("enqueued game for analysis")

	return nil
}
