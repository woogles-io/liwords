package puzzles

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	"github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/aws/smithy-go"
	"github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/rs/zerolog/log"
	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/auth/rbac"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/pkg/user"
	pb "github.com/woogles-io/liwords/rpc/api/proto/puzzle_service"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var (
	errNotAuthorized = errors.New("this user is not authorized to perform this action")
)

type PuzzleService struct {
	puzzleStore        PuzzleStore
	userStore          user.Store
	puzzleGenSecretKey string
	puzzleGenTask      ECSTask
	queries            *models.Queries
}

// ECSTask says where the puzzle generation task runs: on Fargate, in these
// subnets and security groups, with a public IP (the VPC has no NAT
// gateway).
type ECSTask struct {
	Cluster        string
	TaskDefinition string
	Subnets        []string
	SecurityGroups []string
}

func NewPuzzleService(ps PuzzleStore, us user.Store, k string, task ECSTask, q *models.Queries) *PuzzleService {
	return &PuzzleService{
		puzzleStore:        ps,
		userStore:          us,
		puzzleGenSecretKey: k,
		puzzleGenTask:      task,
		queries:            q,
	}
}

func (ps *PuzzleService) GetStartPuzzleId(ctx context.Context, req *connect.Request[pb.StartPuzzleIdRequest]) (*connect.Response[pb.StartPuzzleIdResponse], error) {
	puzzleId, pqr, err := GetStartPuzzleId(ctx, ps.puzzleStore, sessionUserUUIDOption(ctx, ps), req.Msg.Lexicon)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.StartPuzzleIdResponse{PuzzleId: puzzleId, QueryResult: pqr}), nil
}

func (ps *PuzzleService) GetNextPuzzleId(ctx context.Context, req *connect.Request[pb.NextPuzzleIdRequest]) (*connect.Response[pb.NextPuzzleIdResponse], error) {
	puzzleId, pqr, err := GetNextPuzzleId(ctx, ps.puzzleStore, sessionUserUUIDOption(ctx, ps), req.Msg.Lexicon)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.NextPuzzleIdResponse{PuzzleId: puzzleId, QueryResult: pqr}), nil
}

func (ps *PuzzleService) GetNextClosestRatingPuzzleId(ctx context.Context, req *connect.Request[pb.NextClosestRatingPuzzleIdRequest]) (*connect.Response[pb.NextClosestRatingPuzzleIdResponse], error) {
	puzzleId, pqr, err := GetNextClosestRatingPuzzleId(ctx, ps.puzzleStore, sessionUserUUIDOption(ctx, ps), req.Msg.Lexicon)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.NextClosestRatingPuzzleIdResponse{PuzzleId: puzzleId, QueryResult: pqr}), nil
}

func (ps *PuzzleService) GetPuzzle(ctx context.Context, req *connect.Request[pb.PuzzleRequest]) (*connect.Response[pb.PuzzleResponse], error) {
	gameHist, beforeText, attempts, status, firstAttemptTime, lastAttemptTime, newPuzzleRating, newUserRating, err := GetPuzzle(ctx, ps.puzzleStore, sessionUserUUIDOption(ctx, ps), req.Msg.PuzzleId)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}

	allTags, err := GetPuzzleTags(ctx, ps.puzzleStore, req.Msg.PuzzleId)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	var categoryTags, descriptiveTags []string
	for _, t := range allTags {
		if categoryTagAllowlist[t] {
			categoryTags = append(categoryTags, t)
		} else {
			descriptiveTags = append(descriptiveTags, t)
		}
	}
	// Descriptive tags reveal solution properties (e.g. BINGO, BLANK_BINGO).
	// Only expose them once the user has a finalized attempt in the DB.
	// We gate on the server-derived status, not the client flag, so dev-tools
	// cannot bypass this by setting include_solution=true on a fresh visit.
	if status == nil {
		descriptiveTags = nil
	}

	var correctAnswer *macondo.GameEvent
	var gameId string
	var turnNumber int32
	var afterText string

	if status != nil && req.Msg.IncludeSolution {
		correctAnswer, gameId, turnNumber, afterText, _, _, err = GetAnswer(ctx, ps.puzzleStore, req.Msg.PuzzleId)
		if err != nil {
			return nil, apiserver.InvalidArg(err.Error())
		}
	}

	npr := int32(0)
	nur := int32(0)

	if newPuzzleRating != nil {
		npr = int32(newPuzzleRating.Rating + 0.5)
	}
	if newUserRating != nil {
		nur = int32(newUserRating.Rating + 0.5)
	}

	return connect.NewResponse(&pb.PuzzleResponse{
		History:         gameHist,
		BeforeText:      beforeText,
		CategoryTags:    categoryTags,
		DescriptiveTags: descriptiveTags,
		Answer: &pb.AnswerResponse{
			Status:           boolPtrToPuzzleStatus(status),
			CorrectAnswer:    correctAnswer,
			GameId:           gameId,
			TurnNumber:       turnNumber,
			AfterText:        afterText,
			Attempts:         attempts,
			NewUserRating:    nur,
			NewPuzzleRating:  npr,
			FirstAttemptTime: timestamppb.New(firstAttemptTime),
			LastAttemptTime:  timestamppb.New(lastAttemptTime),
		},
	}), nil
}

func (ps *PuzzleService) GetPreviousPuzzleId(ctx context.Context, req *connect.Request[pb.PreviousPuzzleRequest]) (*connect.Response[pb.PreviousPuzzleResponse], error) {
	user, err := apiserver.AuthUser(ctx, ps.userStore)
	if err != nil {
		return nil, err
	}
	puzzleId, err := GetPreviousPuzzleId(ctx, ps.puzzleStore, user.UUID, req.Msg.PuzzleId)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.PreviousPuzzleResponse{PuzzleId: puzzleId}), nil
}

func (ps *PuzzleService) SubmitAnswer(ctx context.Context, req *connect.Request[pb.SubmissionRequest]) (*connect.Response[pb.SubmissionResponse], error) {
	user, err := apiserver.AuthUser(ctx, ps.userStore)
	if err != nil {
		return nil, err
	}
	userIsCorrect, status, correctAnswer, gameId, turnNumber, afterText, attempts, firstAttemptTime, lastAttemptTime, newPuzzleRating, newUserRating, err := SubmitAnswer(ctx, ps.puzzleStore, user.UUID, req.Msg.PuzzleId, req.Msg.Answer, req.Msg.ShowSolution)
	if err != nil {
		return nil, err
	}

	npr := int32(0)
	nur := int32(0)

	if newPuzzleRating != nil {
		npr = int32(newPuzzleRating.Rating + 0.5)
	}
	if newUserRating != nil {
		nur = int32(newUserRating.Rating + 0.5)
	}

	var descriptiveTags []string
	if status != nil {
		allTags, err := GetPuzzleTags(ctx, ps.puzzleStore, req.Msg.PuzzleId)
		if err != nil {
			return nil, apiserver.InvalidArg(err.Error())
		}
		for _, t := range allTags {
			if !categoryTagAllowlist[t] {
				descriptiveTags = append(descriptiveTags, t)
			}
		}
	}

	return connect.NewResponse(&pb.SubmissionResponse{
		UserIsCorrect:   userIsCorrect,
		DescriptiveTags: descriptiveTags,
		Answer: &pb.AnswerResponse{
			Status:           boolPtrToPuzzleStatus(status),
			CorrectAnswer:    correctAnswer,
			GameId:           gameId,
			TurnNumber:       turnNumber,
			AfterText:        afterText,
			Attempts:         attempts,
			NewUserRating:    nur,
			NewPuzzleRating:  npr,
			FirstAttemptTime: timestamppb.New(firstAttemptTime),
			LastAttemptTime:  timestamppb.New(lastAttemptTime),
		},
	}), nil
}

func (ps *PuzzleService) GetPuzzleAnswer(ctx context.Context, req *connect.Request[pb.PuzzleRequest]) (*connect.Response[pb.AnswerResponse], error) {
	user, err := apiserver.AuthUser(ctx, ps.userStore)
	if err != nil {
		return nil, err
	}
	answer, err := GetPuzzleAnswer(ctx, ps.puzzleStore, user.UUID, req.Msg.PuzzleId)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.AnswerResponse{CorrectAnswer: answer}), nil
}

func (ps *PuzzleService) SetPuzzleVote(ctx context.Context, req *connect.Request[pb.PuzzleVoteRequest]) (*connect.Response[pb.PuzzleVoteResponse], error) {
	user, err := apiserver.AuthUser(ctx, ps.userStore)
	if err != nil {
		return nil, err
	}
	err = SetPuzzleVote(ctx, ps.puzzleStore, user.UUID, req.Msg.PuzzleId, int(req.Msg.Vote))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.PuzzleVoteResponse{}), nil
}

func (ps *PuzzleService) StartPuzzleGenJob(ctx context.Context, req *connect.Request[pb.APIPuzzleGenerationJobRequest]) (*connect.Response[pb.APIPuzzleGenerationJobResponse], error) {
	user, err := apiserver.AuthUser(ctx, ps.userStore)
	if err != nil {
		return nil, err
	}
	allowed, err := ps.queries.HasPermission(ctx, models.HasPermissionParams{
		UserID:     int32(user.ID),
		Permission: string(rbac.CanCreatePuzzles),
	})
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, apiserver.Unauthenticated(errNotAuthorized.Error())
	}
	log.Debug().Msgf("keys %s %s", req.Msg.SecretKey, ps.puzzleGenSecretKey)
	if req.Msg.SecretKey != ps.puzzleGenSecretKey {
		return nil, apiserver.PermissionDenied("must include puzzle generation secret key")
	}
	bts, err := protojson.Marshal(req.Msg.Request)
	if err != nil {
		return nil, err
	}
	// This message is meant to be copy-pasted from the terminal
	// when run locally. On production, though, it will try to execute
	// an ECS task.
	fmt.Printf("docker compose run --rm -w /opt/program/cmd/puzzlegen app go run . '%s'\n", string(bts))

	err = invokeECSPuzzleGen(ctx, string(bts), "", ps.puzzleGenTask)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	return connect.NewResponse(&pb.APIPuzzleGenerationJobResponse{}), nil
}

func (ps *PuzzleService) GetPuzzleJobLogs(ctx context.Context, req *connect.Request[pb.PuzzleJobLogsRequest]) (*connect.Response[pb.PuzzleJobLogsResponse], error) {
	user, err := apiserver.AuthUser(ctx, ps.userStore)
	if err != nil {
		return nil, err
	}
	allowed, err := ps.queries.HasPermission(ctx, models.HasPermissionParams{
		UserID:     int32(user.ID),
		Permission: string(rbac.CanCreatePuzzles),
	})
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, apiserver.Unauthenticated(errNotAuthorized.Error())
	}
	logs, err := GetPuzzleJobLogs(ctx, ps.puzzleStore, int(req.Msg.Limit), int(req.Msg.Offset))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.PuzzleJobLogsResponse{Logs: logs}), nil
}

// invokeECSPuzzleGen starts a puzzle generation task with request arg. ECS
// starts only one task for the same non-empty token (for a day).
func invokeECSPuzzleGen(ctx context.Context, arg, token string, task ECSTask) error {
	cfg, err := config.LoadDefaultConfig(ctx, config.WithClientLogMode(aws.LogRetries|aws.LogRequestWithBody))
	if err != nil {
		return err
	}
	svc := ecs.NewFromConfig(cfg)
	input := puzzleGenRunTaskInput(arg, task)
	if token != "" {
		input.ClientToken = aws.String(token)
	}
	result, err := svc.RunTask(ctx, input)
	if err != nil {
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) {
			code := apiErr.ErrorCode()
			message := apiErr.ErrorMessage()
			return fmt.Errorf("aws error: code: %s, message: %s", code, message)
		} else {
			return err
		}
	}
	// A task ECS could not place is reported here, not as an error.
	if len(result.Failures) > 0 {
		f := result.Failures[0]
		return fmt.Errorf("ecs did not start the task: %s: %s", aws.ToString(f.Reason), aws.ToString(f.Detail))
	}
	log.Info().Msgf("run-ecs-task-result: %v", result)
	return nil
}

// Returns the UUID of the user if they are logged in
// or an empty string if the user is not logged in
func sessionUserUUIDOption(ctx context.Context, ps *PuzzleService) string {
	userUUID := ""
	user, err := apiserver.AuthUser(ctx, ps.userStore)
	if err == nil {
		userUUID = user.UUID
	}
	return userUUID
}

func boolPtrToPuzzleStatus(b *bool) pb.PuzzleStatus {
	status := pb.PuzzleStatus_UNANSWERED
	if b != nil {
		if *b {
			status = pb.PuzzleStatus_CORRECT
		} else {
			status = pb.PuzzleStatus_INCORRECT
		}
	}
	return status
}

func puzzleGenRunTaskInput(arg string, task ECSTask) *ecs.RunTaskInput {
	return &ecs.RunTaskInput{
		Cluster:        aws.String(task.Cluster),
		TaskDefinition: aws.String(task.TaskDefinition),
		LaunchType:     types.LaunchTypeFargate,
		NetworkConfiguration: &types.NetworkConfiguration{
			AwsvpcConfiguration: &types.AwsVpcConfiguration{
				Subnets:        task.Subnets,
				SecurityGroups: task.SecurityGroups,
				AssignPublicIp: types.AssignPublicIpEnabled,
			},
		},
		Overrides: &types.TaskOverride{
			ContainerOverrides: []types.ContainerOverride{
				{
					Command: []string{
						"/opt/puzzle-generator",
						arg,
					},
					Name: aws.String("liwords-puzzlegen"),
				},
			},
		},
	}
}
