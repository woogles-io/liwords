package tournament

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/lithammer/shortuuid/v4"
	"github.com/rs/zerolog/log"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/auth/rbac"
	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/entrants"
	"github.com/woogles-io/liwords/pkg/notify"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/pkg/user"
	"github.com/woogles-io/liwords/pkg/utilities"

	ipc "github.com/woogles-io/liwords/rpc/api/proto/ipc"
	ms "github.com/woogles-io/liwords/rpc/api/proto/mod_service"
	pb "github.com/woogles-io/liwords/rpc/api/proto/tournament_service"
)

const maxTournamentsPerWeek = 6

// TournamentService is a service that contains functions that
// allow directors to interact with their tournaments
type TournamentService struct {
	tournamentStore TournamentStore
	userStore       user.Store
	eventChannel    chan *entity.EventWrapper
	cfg             *config.Config
	lambdaClient    *lambda.Client
	queries         *models.Queries
	entrants        *entrants.Client
}

// NewTournamentService creates a TournamentService
func NewTournamentService(ts TournamentStore, us user.Store, cfg *config.Config, lc *lambda.Client, q *models.Queries) *TournamentService {
	return &TournamentService{ts, us, nil, cfg, lc, q, entrants.NewClient(entrants.DefaultSites)}
}

func (ts *TournamentService) SetEventChannel(c chan *entity.EventWrapper) {
	ts.eventChannel = c
}

func (ts *TournamentService) AddDivision(ctx context.Context, req *connect.Request[pb.TournamentDivisionRequest],
) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}
	err = AddDivision(ctx, ts.tournamentStore, req.Msg.Id, req.Msg.Division)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) RemoveDivision(ctx context.Context, req *connect.Request[pb.TournamentDivisionRequest]) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}
	err = RemoveDivision(ctx, ts.tournamentStore, req.Msg.Id, req.Msg.Division)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) RenameDivision(ctx context.Context, req *connect.Request[pb.DivisionRenameRequest]) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}
	err = RenameDivision(ctx, ts.tournamentStore, req.Msg.Id, req.Msg.Division, req.Msg.NewName)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) SetTournamentMetadata(ctx context.Context, req *connect.Request[pb.SetTournamentMetadataRequest]) (*connect.Response[pb.TournamentResponse], error) {
	if req.Msg.Metadata == nil {
		return nil, apiserver.InvalidArg("tournament metadata was empty")
	}
	err := authenticateDirector(ctx, ts, req.Msg.Metadata.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}

	_, oldSlug, oldErr := ts.nameAndSlug(ctx, req.Msg.Metadata.Id)
	err = SetTournamentMetadata(ctx, ts.tournamentStore, req.Msg.Metadata, req.Msg.SetOnlySpecified)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	if oldErr == nil {
		ts.announceSlugChange(ctx, req.Msg.Metadata.Id, oldSlug)
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

// nameAndSlug reads a tournament's name and slug.
func (ts *TournamentService) nameAndSlug(ctx context.Context, id string) (string, string, error) {
	t, err := ts.tournamentStore.GetHeader(ctx, id)
	if err != nil {
		return "", "", err
	}
	return t.Name, t.Slug, nil
}

// announceSlugChange tells the channel that hears of new tournaments when a
// change of metadata moved a tournament to a new slug.
func (ts *TournamentService) announceSlugChange(ctx context.Context, id, oldSlug string) {
	name, newSlug, err := ts.nameAndSlug(ctx, id)
	if err != nil {
		log.Err(err).Str("tournament", id).Msg("slug-change-notice-get")
		return
	}
	if newSlug == oldSlug {
		return
	}
	cfg, err := config.Ctx(ctx)
	if err != nil {
		log.Err(err).Str("tournament", id).Msg("slug-change-notice-nil-config")
		return
	}
	if cfg.DiscordToken == "" {
		return
	}
	user, err := apiserver.AuthUser(ctx, ts.userStore)
	if err != nil {
		log.Err(err).Str("tournament", id).Msg("slug-change-notice-user")
		return
	}
	notify.Post(fmt.Sprintf("A tournament's slug has been changed by %s: %s (from %s to %s)",
		user.Username, name, oldSlug, newSlug), cfg.DiscordToken)
}

func (ts *TournamentService) SetSingleRoundControls(ctx context.Context, req *connect.Request[pb.SingleRoundControlsRequest]) (*connect.Response[pb.SingleRoundControlsResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}
	paired, warnings, err := SetSingleRoundControls(ctx, ts.tournamentStore, req.Msg.Id, req.Msg.Division, int(req.Msg.RoundControls.Round), req.Msg.RoundControls)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.SingleRoundControlsResponse{Paired: paired, Warnings: warnings}), nil
}

func (ts *TournamentService) SetRoundControls(ctx context.Context, req *connect.Request[ipc.DivisionRoundControls]) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}
	err = SetRoundControls(ctx, ts.tournamentStore, req.Msg.Id, req.Msg.Division, req.Msg.RoundControls)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) SetDivisionControls(ctx context.Context, req *connect.Request[ipc.DivisionControls]) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}

	err = SetDivisionControls(ctx, ts.tournamentStore, req.Msg.Id, req.Msg.Division, req.Msg)

	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) NewTournament(ctx context.Context, req *connect.Request[pb.NewTournamentRequest]) (*connect.Response[pb.NewTournamentResponse], error) {
	user, err := apiserver.AuthUser(ctx, ts.userStore)
	if err != nil {
		return nil, err
	}

	allowed, err := rbac.HasPermission(ctx, ts.queries, user.ID, rbac.CanCreateTournaments)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, apiserver.PermissionDenied("not permitted to create tournaments")
	}

	// Rate limit: max maxTournamentsPerWeek per week unless user can manage tournaments (unlimited)
	unlimited, err := rbac.HasPermission(ctx, ts.queries, user.ID, rbac.CanManageTournaments)
	if err != nil {
		return nil, err
	}
	if !unlimited {
		count, err := ts.tournamentStore.CountRecentTournamentsByUser(ctx, user.ID)
		if err != nil {
			return nil, apiserver.InternalErr(err)
		}
		if count >= maxTournamentsPerWeek {
			return nil, apiserver.PermissionDenied(fmt.Sprintf("you have reached the maximum of %d tournament creations per week; please contact us if you need to create more", maxTournamentsPerWeek))
		}
	}

	if len(req.Msg.DirectorUsernames) < 1 {
		return nil, apiserver.InvalidArg("need at least one director id")
	}

	startTimeExists := req.Msg.ScheduledStartTime != nil && req.Msg.ScheduledStartTime.Seconds != 0
	endTimeExists := req.Msg.ScheduledEndTime != nil && req.Msg.ScheduledEndTime.Seconds != 0

	if req.Msg.ScheduledStartTime != nil {
		if req.Msg.ScheduledStartTime.AsTime().Before(time.Now()) {
			return nil, apiserver.InvalidArg("scheduled start time cannot be in the past")
		}
	}
	if endTimeExists {
		if !startTimeExists {
			return nil, apiserver.InvalidArg("scheduled start time is required when scheduled end time is provided")
		}
		if req.Msg.ScheduledEndTime.AsTime().Before(req.Msg.ScheduledStartTime.AsTime()) {
			return nil, apiserver.InvalidArg("scheduled end time cannot be before the start time")
		}
	}

	directors := &ipc.TournamentPersons{
		Persons: []*ipc.TournamentPerson{},
	}
	directorUserIDs := make([]uint, 0, len(req.Msg.DirectorUsernames))
	for _, username := range req.Msg.DirectorUsernames {
		u, err := ts.userStore.Get(ctx, username)
		if err != nil {
			return nil, err
		}
		directors.Persons = append(directors.Persons, &ipc.TournamentPerson{Id: u.TournamentID(), Rating: 0})
		directorUserIDs = append(directorUserIDs, u.ID)
	}

	log.Debug().Interface("directors", directors).Msg("directors")

	tt, err := validateTournamentTypeMatchesSlug(req.Msg.Type, req.Msg.Slug)
	if err != nil {
		return nil, err
	}

	var scheduledStartTime *time.Time
	var scheduledEndTime *time.Time

	if startTimeExists {
		startTime := req.Msg.ScheduledStartTime.AsTime()
		scheduledStartTime = &startTime
	}
	if endTimeExists {
		endTime := req.Msg.ScheduledEndTime.AsTime()
		scheduledEndTime = &endTime
	}

	t, err := NewTournament(ctx, ts.tournamentStore, req.Msg.Name, req.Msg.Description, directors,
		tt, "", req.Msg.Slug, scheduledStartTime, scheduledEndTime, user.ID, req.Msg.IrlMode)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}

	tournNumID, err := ts.queries.GetTournamentNumericID(ctx, pgtype.Text{String: t.UUID, Valid: true})
	if err != nil {
		log.Err(err).Str("tournament", t.UUID).Msg("junction-sync-get-id-failed")
	} else {
		for _, uid := range directorUserIDs {
			if err := ts.queries.AddTournamentDirector(ctx, models.AddTournamentDirectorParams{
				TournamentID: int32(tournNumID),
				UserID:       int32(uid),
				Role:         models.TournamentDirectorRoleDirector,
			}); err != nil {
				log.Err(err).Uint("userID", uid).Msg("junction-sync-add-director-failed")
			}
		}
	}

	config, err := config.Ctx(ctx)
	if err != nil {
		log.Err(err).Str("userID", user.UUID).Msg("notification-nil-config")
		return nil, err
	}
	if config.DiscordToken != "" {
		notify.Post(fmt.Sprintf("A new tournament has been created by %s: %s (%s)",
			user.Username, t.Name, t.Slug), config.DiscordToken)
	}

	return connect.NewResponse(&pb.NewTournamentResponse{
		Id:   t.UUID,
		Slug: t.Slug,
	}), nil
}

func (ts *TournamentService) GetTournament(ctx context.Context, req *connect.Request[pb.GetTournamentRequest],
) (*connect.Response[ipc.FullTournamentDivisions], error) {
	response, err := GetXHRResponse(ctx, ts.tournamentStore, req.Msg.Id)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(response), nil
}

func (ts *TournamentService) GetTournamentMetadata(ctx context.Context, req *connect.Request[pb.GetTournamentMetadataRequest]) (*connect.Response[pb.TournamentMetadataResponse], error) {
	if req.Msg.Id != "" && req.Msg.Slug != "" {
		return nil, apiserver.InvalidArg("you must provide tournament ID or slug, but not both")
	}
	if req.Msg.Id == "" && req.Msg.Slug == "" {
		return nil, apiserver.InvalidArg("you must provide either a tournament ID, or a slug")
	}

	var t *entity.Tournament
	var err error

	if req.Msg.Id != "" {
		t, err = ts.tournamentStore.GetSummary(ctx, req.Msg.Id)
		if err != nil {
			return nil, apiserver.InvalidArg(err.Error())
		}
	} else if req.Msg.Slug != "" {
		t, err = ts.tournamentStore.GetSummaryBySlug(ctx, req.Msg.Slug)
		if err != nil {
			return nil, apiserver.InvalidArg(err.Error())
		}
	}

	if t == nil {
		return nil, apiserver.InvalidArg("tournament not found")
	}
	metadata, err := dbTournamentToTournamentMetadataResponse(ctx, t)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}

	directors := []string{}
	for n, director := range t.Directors.Persons {
		// Legacy "persons" are stored as just their UUIDs.
		// We later on store them as uuid:username to speed up lookups.
		splitid := strings.Split(director.Id, ":")
		var uuid, username string
		if len(splitid) == 2 {
			username = splitid[1]
			uuid = splitid[0]
		} else if len(splitid) == 1 {
			uuid = splitid[0]
		} else {
			return nil, apiserver.InvalidArg("bad userID: " + director.Id)
		}

		if username == "" {
			u, err := ts.userStore.GetByUUID(ctx, uuid)
			if err != nil {
				return nil, apiserver.InvalidArg(err.Error())
			}
			username = u.Username
		}

		// HACK: Append :readonly suffix for read-only directors (Rating=-1)
		// TODO: Replace with proper permissions field when backend schema is updated
		if director.Rating == -1 {
			username = username + ":readonly"
		}

		if n == 0 {
			directors = append([]string{username}, directors...)
		} else {
			directors = append(directors, username)
		}
	}

	return connect.NewResponse(&pb.TournamentMetadataResponse{
		Metadata:  metadata,
		Directors: directors,
	}), nil

}

func (ts *TournamentService) AddDirectors(ctx context.Context, req *connect.Request[ipc.TournamentPersons]) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}

	// Pre-resolve user IDs before AddDirectors mutates person.Id to uuid:username format.
	type dirEntry struct {
		id   uint
		role models.TournamentDirectorRole
	}
	dirEntries := make([]dirEntry, 0, len(req.Msg.Persons))
	for _, person := range req.Msg.Persons {
		u, lookupErr := ts.userStore.Get(ctx, person.Id)
		if lookupErr != nil {
			return nil, lookupErr
		}
		role := models.TournamentDirectorRoleDirector
		if person.Rating == -1 {
			role = models.TournamentDirectorRoleReadonlyDirector
		}
		dirEntries = append(dirEntries, dirEntry{id: u.ID, role: role})
	}

	err = AddDirectors(ctx, ts.tournamentStore, ts.userStore, req.Msg.Id, req.Msg)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}

	tournNumID, err := ts.queries.GetTournamentNumericID(ctx, pgtype.Text{String: req.Msg.Id, Valid: true})
	if err != nil {
		log.Err(err).Str("tournament", req.Msg.Id).Msg("junction-sync-get-id-failed")
	} else {
		for _, de := range dirEntries {
			if err := ts.queries.AddTournamentDirector(ctx, models.AddTournamentDirectorParams{
				TournamentID: int32(tournNumID),
				UserID:       int32(de.id),
				Role:         de.role,
			}); err != nil {
				log.Err(err).Uint("userID", de.id).Msg("junction-sync-add-director-failed")
			}
		}
	}

	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) RemoveDirectors(ctx context.Context, req *connect.Request[ipc.TournamentPersons]) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}

	// Pre-resolve user IDs before RemoveDirectors mutates person.Id.
	removeIDs := make([]uint, 0, len(req.Msg.Persons))
	for _, person := range req.Msg.Persons {
		u, lookupErr := ts.userStore.Get(ctx, person.Id)
		if lookupErr != nil {
			return nil, lookupErr
		}
		removeIDs = append(removeIDs, u.ID)
	}

	err = RemoveDirectors(ctx, ts.tournamentStore, ts.userStore, req.Msg.Id, req.Msg)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}

	tournNumID, err := ts.queries.GetTournamentNumericID(ctx, pgtype.Text{String: req.Msg.Id, Valid: true})
	if err != nil {
		log.Err(err).Str("tournament", req.Msg.Id).Msg("junction-sync-get-id-failed")
	} else {
		for _, uid := range removeIDs {
			if err := ts.queries.RemoveTournamentDirector(ctx, models.RemoveTournamentDirectorParams{
				TournamentID: int32(tournNumID),
				UserID:       int32(uid),
			}); err != nil {
				log.Err(err).Uint("userID", uid).Msg("junction-sync-remove-director-failed")
			}
		}
	}

	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) AddPlayers(ctx context.Context, req *connect.Request[ipc.TournamentPersons]) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}

	err = AddPlayers(ctx, ts.tournamentStore, ts.userStore, req.Msg.Id, req.Msg.Division, req.Msg)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

// SyncEntrants syncs an IRL tournament's players from another site, or says
// what that would do.
func (ts *TournamentService) SyncEntrants(ctx context.Context, req *connect.Request[pb.SyncEntrantsRequest],
) (*connect.Response[pb.SyncEntrantsResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}
	resp, err := SyncEntrants(ctx, ts.tournamentStore, ts.entrants, req.Msg)
	var siteErr *entrantsSiteError
	switch {
	case errors.Is(err, entrants.ErrNotFound):
		return nil, apiserver.NotFound(err.Error())
	case errors.As(err, &siteErr):
		log.Ctx(ctx).Err(err).Str("source", req.Msg.Source).Msg("sync-entrants")
		return nil, connect.NewError(connect.CodeUnavailable, err)
	case err != nil:
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(resp), nil
}

func (ts *TournamentService) RemovePlayers(ctx context.Context, req *connect.Request[ipc.TournamentPersons]) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}

	err = RemovePlayers(ctx, ts.tournamentStore, ts.userStore, req.Msg.Id, req.Msg.Division, req.Msg)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) EditPlayer(ctx context.Context, req *connect.Request[pb.EditPlayerRequest]) (*connect.Response[pb.EditPlayerResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}

	err = EditPlayer(ctx, ts.tournamentStore, ts.userStore, req.Msg.Id, req.Msg.Division, req.Msg.PlayerId, req.Msg.Rating, req.Msg.NewName, req.Msg.Team)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.EditPlayerResponse{}), nil
}

func (ts *TournamentService) MovePlayer(ctx context.Context, req *connect.Request[pb.MovePlayerRequest]) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}

	err = MovePlayer(ctx, ts.tournamentStore, ts.userStore, req.Msg.Id, req.Msg.SourceDivision, req.Msg.TargetDivision, req.Msg.PlayerId)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) SetPairing(ctx context.Context, req *connect.Request[pb.TournamentPairingsRequest],
) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}

	warnings, err := SetPairings(ctx, ts.tournamentStore, req.Msg.Id, req.Msg.Division, req.Msg.Pairings)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}

	return connect.NewResponse(&pb.TournamentResponse{Warnings: warnings}), nil
}

func (ts *TournamentService) SetResult(ctx context.Context, req *connect.Request[pb.TournamentResultOverrideRequest],
) (*connect.Response[pb.TournamentResponse], error) {

	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		t, err := ts.tournamentStore.GetHeader(ctx, req.Msg.Id)
		if err != nil {
			return nil, apiserver.InternalErr(err)
		}
		if t.ExtraMeta.IRLMode && !req.Msg.Amendment {
			// For now, IRL mode will not require authentication to set results.
			// Of course, this isn't ideal, and people can mess around and set
			// results for ongoing tournaments. We can fix this later with a
			// temporary session or similar. But I doubt people will be messing
			// around too much seeing as how I can barely convince more than one
			// or two people to ever code on this app.
			log.Info().AnErr("auth-error", err).Msg("unauthenticated-but-irlmode")
		} else {
			return nil, err
		}
	}
	err = SetResult(ctx,
		ts.tournamentStore,
		ts.userStore,
		req.Msg.Id,
		req.Msg.Division,
		req.Msg.PlayerOneId,
		req.Msg.PlayerTwoId,
		int(req.Msg.PlayerOneScore),
		int(req.Msg.PlayerTwoScore),
		req.Msg.PlayerOneResult,
		req.Msg.PlayerTwoResult,
		req.Msg.GameEndReason,
		int(req.Msg.Round),
		int(req.Msg.GameIndex),
		req.Msg.Amendment,
		nil,
		ts.queries)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) PairRound(ctx context.Context, req *connect.Request[pb.PairRoundRequest]) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}
	var warnings []string
	if req.Msg.DeletePairings && req.Msg.KeepPairings {
		return nil, apiserver.InvalidArg("cannot both delete and keep the pairings")
	}
	if req.Msg.DeletePairings {
		err = DeletePairings(ctx, ts.tournamentStore, req.Msg.Id, req.Msg.Division, int(req.Msg.Round))
	} else {
		warnings, err = PairRound(ctx, ts.tournamentStore, req.Msg.Id, req.Msg.Division, int(req.Msg.Round), req.Msg.PreserveByes, req.Msg.KeepPairings)
	}
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{Warnings: warnings}), nil
}

func (ts *TournamentService) RecentGames(ctx context.Context, req *connect.Request[pb.RecentGamesRequest]) (*connect.Response[pb.RecentGamesResponse], error) {
	response, err := ts.tournamentStore.GetRecentGames(ctx, req.Msg.Id, int(req.Msg.NumGames), int(req.Msg.Offset))
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	// Censors the response in-place
	err = censorRecentGamesResponse(ctx, ts.userStore, response)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	return connect.NewResponse(response), nil
}

func (ts *TournamentService) FinishTournament(ctx context.Context, req *connect.Request[pb.FinishTournamentRequest]) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}
	err = SetFinished(ctx, ts.tournamentStore, req.Msg.Id)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) UnfinishTournament(ctx context.Context, req *connect.Request[pb.UnfinishTournamentRequest]) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}
	err = SetUnfinished(ctx, ts.tournamentStore, req.Msg.Id)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) StartRoundCountdown(ctx context.Context, req *connect.Request[pb.TournamentStartRoundCountdownRequest]) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}

	if req.Msg.StartAllRounds {
		err = StartAllRoundCountdowns(ctx, ts.tournamentStore, req.Msg.Id, int(req.Msg.Round))
	} else {
		err = StartRoundCountdown(ctx, ts.tournamentStore, req.Msg.Id, req.Msg.Division, int(req.Msg.Round))
	}

	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) CreateClubSession(ctx context.Context, req *connect.Request[pb.NewClubSessionRequest],
) (*connect.Response[pb.ClubSessionResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.ClubId, req.Msg, true)
	if err != nil {
		return nil, err
	}
	// Fetch the club
	club, err := ts.tournamentStore.GetHeader(ctx, req.Msg.ClubId)
	if err != nil {
		return nil, err
	}
	if club.Type != entity.TypeClub {
		return nil, errors.New("club sessions can only be created for clubs")
	}
	// /club/madison/
	slugPrefix := club.Slug + "/"
	slug := slugPrefix + req.Msg.Date.AsTime().Format("2006-01-02-") + shortuuid.New()[2:5]

	sessionDate := req.Msg.Date.AsTime().Format("Mon Jan 2, 2006")

	name := club.Name + " - " + sessionDate

	// TODO: ScheduledStartTime should be required after the front-end
	// is updated to send it.
	if req.Msg.Date != nil {
		if req.Msg.Date.AsTime().Before(time.Now()) {
			return nil, apiserver.InvalidArg("Date cannot be in the past")
		}
	}

	var scheduledStartTime *time.Time
	if req.Msg.Date != nil && req.Msg.Date.Seconds != 0 {
		startTime := req.Msg.Date.AsTime()
		scheduledStartTime = &startTime
	}
	// Create a tournament / club session.
	t, err := NewTournament(ctx, ts.tournamentStore, name, club.Description, club.Directors,
		entity.TypeChild, club.UUID, slug, scheduledStartTime, nil, 0 /*fix me when we ever have club sessions*/, false)

	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.ClubSessionResponse{
		TournamentId: t.UUID,
		Slug:         t.Slug,
	}), nil

}

// The most rows GetPastTournaments and GetRecentClubSessions return. Each past
// tournament is loaded in full.
const (
	maxPastTournaments = 100
	maxClubSessions    = 100
)

func (ts *TournamentService) GetRecentClubSessions(ctx context.Context, req *connect.Request[pb.RecentClubSessionsRequest]) (*connect.Response[pb.ClubSessionsResponse], error) {
	count := req.Msg.Count
	if count <= 0 || count > maxClubSessions {
		count = maxClubSessions
	}
	offset := max(req.Msg.Offset, 0)
	response, err := ts.tournamentStore.GetRecentClubSessions(ctx, req.Msg.Id, int(count), int(offset))
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	return connect.NewResponse(response), nil
}

func (ts *TournamentService) GetRecentAndUpcomingTournaments(ctx context.Context, req *connect.Request[pb.GetRecentAndUpcomingTournamentsRequest]) (*connect.Response[pb.GetRecentAndUpcomingTournamentsResponse], error) {
	tournaments, err := ts.tournamentStore.GetRecentAndUpcomingTournaments(ctx)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	response := &pb.GetRecentAndUpcomingTournamentsResponse{
		Tournaments: make([]*pb.TournamentMetadata, len(tournaments)),
	}
	for i, t := range tournaments {
		if t == nil {
			return nil, apiserver.InternalErr(errors.New("tournament is nil"))
		}
		tMeta, err := dbTournamentToTournamentMetadataResponse(ctx, t)
		if err != nil {
			return nil, apiserver.InternalErr(err)
		}
		response.Tournaments[i] = tMeta
	}
	return connect.NewResponse(response), nil
}

func (ts *TournamentService) GetPastTournaments(ctx context.Context, req *connect.Request[pb.GetPastTournamentsRequest]) (*connect.Response[pb.GetPastTournamentsResponse], error) {
	limit := req.Msg.Limit
	if limit <= 0 || limit > maxPastTournaments {
		limit = maxPastTournaments
	}
	tournaments, err := ts.tournamentStore.GetPastTournaments(ctx, limit)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	response := &pb.GetPastTournamentsResponse{
		Tournaments: make([]*pb.TournamentMetadata, len(tournaments)),
	}
	for i, t := range tournaments {
		if t == nil {
			return nil, apiserver.InternalErr(errors.New("tournament is nil"))
		}
		tMeta, err := dbTournamentToTournamentMetadataResponse(ctx, t)
		if err != nil {
			return nil, apiserver.InternalErr(err)
		}
		response.Tournaments[i] = tMeta
	}
	return connect.NewResponse(response), nil
}

// GetMyTournaments lists the tournaments and clubs the caller directs or, for
// a caller who can see private user data (the admin user lookup), those that
// the user named in the request directs.
func (ts *TournamentService) GetMyTournaments(ctx context.Context, req *connect.Request[pb.GetMyTournamentsRequest]) (*connect.Response[pb.GetMyTournamentsResponse], error) {
	user, err := apiserver.AuthUser(ctx, ts.userStore)
	if err != nil {
		return nil, err
	}
	director, err := listedUser(ctx, ts.userStore, user, req.Msg.Username, func() (bool, error) {
		return rbac.HasPermission(ctx, ts.queries, user.ID, rbac.CanSeePrivateUserData)
	})
	if err != nil {
		return nil, err
	}

	tournaments, err := ts.tournamentStore.GetTournamentsByDirector(ctx, director.ID)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	response := &pb.GetMyTournamentsResponse{
		Tournaments: make([]*pb.TournamentMetadata, len(tournaments)),
	}
	for i, t := range tournaments {
		if t == nil {
			return nil, apiserver.InternalErr(errors.New("tournament is nil"))
		}
		tMeta, err := dbTournamentToTournamentMetadataResponse(ctx, t)
		if err != nil {
			return nil, apiserver.InternalErr(err)
		}
		response.Tournaments[i] = tMeta
	}
	return connect.NewResponse(response), nil
}

// listedUser picks whose tournaments to list: the viewer's own when no
// other username is given, else that user's, if the viewer can see private
// user data.
func listedUser(ctx context.Context, us user.Store, viewer *entity.User,
	username string, canSeePrivateUserData func() (bool, error)) (*entity.User, error) {
	if username == "" || strings.EqualFold(username, viewer.Username) {
		return viewer, nil
	}
	allowed, err := canSeePrivateUserData()
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if !allowed {
		return nil, apiserver.PermissionDenied("you can only list your own tournaments")
	}
	target, err := us.Get(ctx, username)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return target, nil
}

func authenticateDirector(ctx context.Context, ts *TournamentService, id string, req proto.Message, requireFullDirector bool) error {
	user, err := apiserver.AuthUser(ctx, ts.userStore)
	if err != nil {
		return err
	}
	// If the user has the manage_tournaments permission, they can manage any
	// tournaments. This permission should not be given out willy-nilly.
	allowed, err := rbac.HasPermission(ctx, ts.queries, user.ID, rbac.CanManageTournaments)
	if err != nil {
		return err
	}

	log.Info().
		Str("requester", user.TournamentID()).
		Str("tournament-id", id).
		Interface("req", req).
		Str("req-name", string(req.ProtoReflect().Type().Descriptor().FullName())).
		Bool("rbac-allowed", allowed).
		Bool("require-full-director", requireFullDirector).
		Msg("attempting-to-authenticate-tournament-request")

	if allowed {
		return nil
	}

	role, err := ts.queries.GetTournamentDirectorByUUID(ctx, models.GetTournamentDirectorByUUIDParams{
		Uuid:   pgtype.Text{String: id, Valid: true},
		UserID: int32(user.ID),
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return apiserver.InternalErr(err)
	}

	if errors.Is(err, pgx.ErrNoRows) {
		// Junction table row missing: fall back to JSON directors for the transition
		// period between migration and full data sync. Remove once JSON column is dropped.
		t, err := ts.tournamentStore.GetHeader(ctx, id)
		if err != nil {
			return apiserver.InternalErr(err)
		}
		fullID := user.TournamentID()
		authorized := false
		isReadOnly := false
		for _, director := range t.Directors.Persons {
			if director.Id == fullID {
				authorized = true
				if director.Rating == -1 {
					isReadOnly = true
				}
				break
			}
		}
		if !authorized {
			return apiserver.Unauthenticated("this user is not an authorized director for this event")
		}
		if requireFullDirector && isReadOnly {
			return apiserver.PermissionDenied("this operation requires full director permissions")
		}
		return nil
	}

	if requireFullDirector && role == models.TournamentDirectorRoleReadonlyDirector {
		return apiserver.PermissionDenied("this operation requires full director permissions")
	}

	return nil
}

func censorRecentGamesResponse(ctx context.Context, us user.Store, rgr *pb.RecentGamesResponse) error {
	uuids := []string{}
	seen := map[string]bool{}
	for _, game := range rgr.Games {
		for _, p := range game.Players {
			if p.UserId == "" {
				// Games without a stored user ID; look it up by username.
				u, err := us.Get(ctx, p.Username)
				if err != nil {
					return err
				}
				p.UserId = u.UUID
			}
			if !seen[p.UserId] {
				seen[p.UserId] = true
				uuids = append(uuids, p.UserId)
			}
		}
	}
	userActions, err := us.GetActionsBatch(ctx, uuids)
	if err != nil {
		return err
	}
	// Same rule as mod.IsCensorable: only permanent suspensions are censored.
	censorable := func(uuid string) bool {
		a, ok := userActions[uuid][ms.ModActionType_SUSPEND_ACCOUNT.String()]
		return ok && a.EndTime == nil
	}
	censor := func(p *ipc.TournamentGameEndedEvent_Player, name string) {
		p.Username = name
		p.UserId = name
	}

	for _, game := range rgr.Games {
		playerOneCensored := censorable(game.Players[0].UserId)
		playerTwoCensored := censorable(game.Players[1].UserId)
		if playerOneCensored {
			censor(game.Players[0], utilities.CensoredUsername)
		}
		if playerTwoCensored {
			name := utilities.CensoredUsername
			if playerOneCensored {
				name = utilities.AnotherCensoredUsername
			}
			censor(game.Players[1], name)
		}
	}
	return nil
}

func (ts *TournamentService) OpenRegistration(ctx context.Context, req *connect.Request[pb.OpenRegistrationRequest]) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}
	err = OpenRegistration(ctx, ts.tournamentStore, req.Msg.Id)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) CloseRegistration(ctx context.Context, req *connect.Request[pb.CloseRegistrationRequest]) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}
	err = CloseRegistration(ctx, ts.tournamentStore, req.Msg.Id)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) Register(ctx context.Context, req *connect.Request[pb.RegisterRequest]) (*connect.Response[pb.TournamentResponse], error) {
	user, err := apiserver.AuthUser(ctx, ts.userStore)
	if err != nil {
		return nil, err
	}
	err = Register(ctx, ts.tournamentStore, req.Msg.Id, req.Msg.Division, user.TournamentID())
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

// CheckIn does not require director permission.
func (ts *TournamentService) CheckIn(ctx context.Context, req *connect.Request[pb.CheckinRequest]) (*connect.Response[pb.TournamentResponse], error) {
	user, err := apiserver.AuthUser(ctx, ts.userStore)
	if err != nil {
		return nil, err
	}
	if req.Msg.Checkin {
		err = CheckIn(ctx, ts.tournamentStore, req.Msg.Id, user.TournamentID())
	} else {
		err = UncheckIn(ctx, ts.tournamentStore, req.Msg.Id, user.TournamentID())
	}
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) UncheckAllIn(ctx context.Context, req *connect.Request[pb.UncheckAllInRequest]) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}
	err = UncheckAllIn(ctx, ts.tournamentStore, req.Msg.Id)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) OpenCheckins(ctx context.Context, req *connect.Request[pb.OpenCheckinsRequest]) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}
	err = OpenCheckins(ctx, ts.tournamentStore, req.Msg.Id)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) CloseCheckins(ctx context.Context, req *connect.Request[pb.CloseCheckinsRequest]) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}
	err = CloseCheckins(ctx, ts.tournamentStore, req.Msg.Id)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) RemoveAllPlayersNotCheckedIn(ctx context.Context, req *connect.Request[pb.RemoveAllPlayersNotCheckedInRequest]) (*connect.Response[pb.TournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}
	err = RemoveAllPlayersNotCheckedIn(ctx, ts.tournamentStore, req.Msg.Id)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) UnstartTournament(ctx context.Context, req *connect.Request[pb.UnstartTournamentRequest]) (*connect.Response[pb.TournamentResponse], error) {
	// Unstarting a tournament rolls the round back to zero, and deletes all game info,
	// but does not delete the players or divisions.
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}

	t, lk, err := ts.tournamentStore.LockForChange(ctx, req.Msg.Id)
	if err != nil {
		return nil, err
	}
	defer lk.Release()

	for division := range t.Divisions {
		dm := t.Divisions[division].DivisionManager
		if dm == nil {
			return nil, fmt.Errorf("cannot reset division %s because it has a nil division manager", division)
		}
		err = dm.ResetToBeginning()
		if err != nil {
			return nil, err
		}
	}
	t.IsStarted = false
	t.IsFinished = false
	t.ExtraMeta.CheckinsOpen = false
	t.ExtraMeta.RegistrationOpen = false

	err = lk.Save(ctx)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) ExportTournament(ctx context.Context, req *connect.Request[pb.ExportTournamentRequest]) (*connect.Response[pb.ExportTournamentResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}

	t, err := ts.tournamentStore.Get(ctx, req.Msg.Id)
	if err != nil {
		return nil, err
	}
	if req.Msg.Format == "" {
		return nil, apiserver.InvalidArg("must provide a format")
	}
	opts := &ExportOptions{
		UseRealNames: req.Msg.UseRealNames,
		Queries:      ts.queries,
	}
	ret, err := ExportTournament(ctx, t, ts.userStore, req.Msg.Format, opts)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.ExportTournamentResponse{Exported: ret}), nil
}

func (ts *TournamentService) GetTournamentScorecards(ctx context.Context, req *connect.Request[pb.TournamentScorecardRequest],
) (*connect.Response[pb.TournamentScorecardResponse], error) {

	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}

	request, err := protojson.Marshal(req.Msg)
	if err != nil {
		return nil, err
	}

	out, err := ts.lambdaClient.Invoke(ctx, &lambda.InvokeInput{
		FunctionName:   aws.String(ts.cfg.TourneyPDFLambdaFunctionName),
		InvocationType: types.InvocationTypeRequestResponse,
		Payload:        request,
	})
	if err != nil {
		return nil, err
	}

	type lambdaOutput struct {
		StatusCode int    `json:"statusCode"`
		Body       string `json:"body"`
		Payload    string `json:"payload"`
	}

	lo := &lambdaOutput{}
	err = json.Unmarshal(out.Payload, lo)
	if err != nil {
		return nil, err
	}
	if lo.StatusCode != 200 {
		return nil, apiserver.InternalErr(errors.New(lo.Body))
	}
	bts, err := base64.StdEncoding.DecodeString(lo.Payload)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.TournamentScorecardResponse{
		PdfZip: bts,
	}), nil
}

func (ts *TournamentService) RunCOP(ctx context.Context, req *connect.Request[pb.RunCopRequest],
) (*connect.Response[ipc.PairResponse], error) {

	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, true)
	if err != nil {
		return nil, err
	}

	return connect.NewResponse(&ipc.PairResponse{}), nil
}

func (ts *TournamentService) PreviewPairings(ctx context.Context, req *connect.Request[pb.PreviewPairingsRequest],
) (*connect.Response[pb.PreviewPairingsResponse], error) {
	err := authenticateDirector(ctx, ts, req.Msg.Id, req.Msg, false)
	if err != nil {
		return nil, err
	}
	if req.Msg.Rounds < 1 || req.Msg.Rounds > 50 || req.Msg.ExpectedPlayers > 200 ||
		req.Msg.RoundsPerOpponent < 0 || req.Msg.RoundsPerOpponent > 10 {
		return nil, apiserver.InvalidArg("pre-pair between 1 and 50 rounds, for at most 200 players, at most 10 rounds against each opponent")
	}
	resp, err := PreviewPairings(ctx, ts.tournamentStore, req.Msg.Id, req.Msg.Division, int(req.Msg.Rounds),
		int(req.Msg.ExpectedPlayers), req.Msg.Intent, int(req.Msg.RoundsPerOpponent))
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return connect.NewResponse(resp), nil
}

func (ts *TournamentService) InitializeMonitoringKeys(ctx context.Context, req *connect.Request[pb.InitializeMonitoringKeysRequest],
) (*connect.Response[pb.TournamentResponse], error) {

	user, err := apiserver.AuthUser(ctx, ts.userStore)
	if err != nil {
		return nil, err
	}

	// Check if user is registered in this tournament
	t, err := ts.tournamentStore.GetSummary(ctx, req.Msg.TournamentId)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}

	userIsParticipant := false
	userID := user.TournamentID()

	for _, division := range t.Divisions {
		if division.DivisionManager != nil {
			players := division.DivisionManager.GetPlayers()
			for _, p := range players.Persons {
				if p.Id == userID {
					userIsParticipant = true
					break
				}
			}
			if userIsParticipant {
				break
			}
		}
	}

	if !userIsParticipant {
		return nil, apiserver.PermissionDenied("you are not registered in this tournament")
	}

	err = InitializeMonitoringKeys(ctx, ts.tournamentStore, req.Msg.TournamentId, user.TournamentID())
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}

	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) RequestMonitoringStream(ctx context.Context, req *connect.Request[pb.RequestMonitoringStreamRequest],
) (*connect.Response[pb.TournamentResponse], error) {

	user, err := apiserver.AuthUser(ctx, ts.userStore)
	if err != nil {
		return nil, err
	}

	// Check if user is registered in this tournament
	t, err := ts.tournamentStore.GetSummary(ctx, req.Msg.TournamentId)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}

	userIsParticipant := false
	userID := user.TournamentID()

	for _, division := range t.Divisions {
		if division.DivisionManager != nil {
			players := division.DivisionManager.GetPlayers()
			for _, p := range players.Persons {
				if p.Id == userID {
					userIsParticipant = true
					break
				}
			}
			if userIsParticipant {
				break
			}
		}
	}

	if !userIsParticipant {
		return nil, apiserver.PermissionDenied("you are not registered in this tournament")
	}

	err = RequestMonitoringStream(ctx, ts.tournamentStore, req.Msg.TournamentId, user.TournamentID(), req.Msg.StreamType)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}

	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) ResetMonitoringStream(ctx context.Context, req *connect.Request[pb.ResetMonitoringStreamRequest],
) (*connect.Response[pb.TournamentResponse], error) {

	// Only directors can reset streams (read-only directors are allowed)
	err := authenticateDirector(ctx, ts, req.Msg.TournamentId, req.Msg, false)
	if err != nil {
		return nil, err
	}

	err = ResetMonitoringStream(ctx, ts.tournamentStore, req.Msg.TournamentId, req.Msg.UserId, req.Msg.StreamType)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}

	return connect.NewResponse(&pb.TournamentResponse{}), nil
}

func (ts *TournamentService) GetTournamentMonitoring(ctx context.Context, req *connect.Request[pb.GetTournamentMonitoringRequest],
) (*connect.Response[pb.GetTournamentMonitoringResponse], error) {

	user, err := apiserver.AuthUser(ctx, ts.userStore)
	if err != nil {
		return nil, err
	}

	// Check if user is a director (no error means they are - including read-only)
	err = authenticateDirector(ctx, ts, req.Msg.TournamentId, req.Msg, false)
	isDirector := (err == nil)

	participants, err := GetTournamentMonitoring(ctx, ts.tournamentStore, req.Msg.TournamentId)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}

	// If not a director, filter to only the current user's data
	if !isDirector {
		filteredParticipants := []*ipc.MonitoringData{}
		userID := user.UUID // Use UUID only, not TournamentID() which includes username
		for _, p := range participants {
			if p.UserId == userID {
				filteredParticipants = append(filteredParticipants, p)
				break
			}
		}
		participants = filteredParticipants
	}

	return connect.NewResponse(&pb.GetTournamentMonitoringResponse{
		Participants: participants,
	}), nil
}

// competitionTType is a tournament's type as the API names it.
func competitionTType(ct entity.CompetitionType) (pb.TType, error) {
	switch ct {
	case entity.TypeStandard:
		return pb.TType_STANDARD, nil
	case entity.TypeChild:
		return pb.TType_CHILD, nil
	case entity.TypeClub:
		return pb.TType_CLUB, nil
	case entity.TypeLegacy:
		return pb.TType_LEGACY, nil
	}
	return pb.TType_STANDARD, fmt.Errorf("unrecognized tournament type: %v", ct)
}

func dbTournamentToTournamentMetadataResponse(ctx context.Context, t *entity.Tournament) (*pb.TournamentMetadata, error) {
	tt, err := competitionTType(t.Type)
	if err != nil {
		return nil, err
	}

	var scheduledStartTime *timestamppb.Timestamp
	if t.ScheduledStartTime != nil {
		scheduledStartTime = timestamppb.New(*t.ScheduledStartTime)
	}
	var scheduledEndTime *timestamppb.Timestamp
	if t.ScheduledEndTime != nil {
		scheduledEndTime = timestamppb.New(*t.ScheduledEndTime)
	}

	// Get first director username
	var firstDirector string
	if t.Directors != nil && len(t.Directors.Persons) > 0 {
		// Director ID format is "uuid:username", extract username
		firstDirectorID := t.Directors.Persons[0].Id
		parts := strings.Split(firstDirectorID, ":")
		if len(parts) == 2 {
			firstDirector = parts[1]
		} else {
			firstDirector = firstDirectorID
		}
	}

	// Calculate total registrant count and build division summaries
	var registrantCount int32
	var divisionSummaries []*pb.TournamentDivisionSummary
	for divName, division := range t.Divisions {
		if division.DivisionManager == nil {
			continue
		}
		players := division.DivisionManager.GetPlayers()
		if players != nil {
			registrantCount += int32(len(players.Persons))
		}
		controls := division.DivisionManager.GetDivisionControls()
		summary := &pb.TournamentDivisionSummary{
			Name:             divName,
			RoundControls:    division.DivisionManager.GetRoundControls(),
			DivisionControls: controls,
		}
		if controls != nil {
			summary.GameRequest = controls.GameRequest
		}
		divisionSummaries = append(divisionSummaries, summary)
	}

	metadata := &pb.TournamentMetadata{
		Id:                        t.UUID,
		Name:                      t.Name,
		Description:               t.Description,
		Slug:                      t.Slug,
		Type:                      tt,
		Disclaimer:                t.ExtraMeta.Disclaimer,
		TileStyle:                 t.ExtraMeta.TileStyle,
		BoardStyle:                t.ExtraMeta.BoardStyle,
		DefaultClubSettings:       t.ExtraMeta.DefaultClubSettings,
		FreeformClubSettingFields: t.ExtraMeta.FreeformClubSettingFields,
		Password:                  t.ExtraMeta.Password,
		Logo:                      t.ExtraMeta.Logo,
		Color:                     t.ExtraMeta.Color,
		PrivateAnalysis:           t.ExtraMeta.PrivateAnalysis,
		IrlMode:                   t.ExtraMeta.IRLMode,
		Monitored:                 t.ExtraMeta.Monitored,
		ScheduledStartTime:        scheduledStartTime,
		ScheduledEndTime:          scheduledEndTime,
		CheckinsOpen:              t.ExtraMeta.CheckinsOpen,
		RegistrationOpen:          t.ExtraMeta.RegistrationOpen,
		FirstDirector:             firstDirector,
		RegistrantCount:           registrantCount,
		Divisions:                 divisionSummaries,
	}

	return metadata, nil
}
