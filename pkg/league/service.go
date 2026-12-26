package league

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/rs/zerolog/log"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/auth/rbac"
	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/finishedgames"
	"github.com/woogles-io/liwords/pkg/gameplay"
	"github.com/woogles-io/liwords/pkg/stores"
	"github.com/woogles-io/liwords/pkg/stores/league"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/pkg/user"

	ipc "github.com/woogles-io/liwords/rpc/api/proto/ipc"
	pb "github.com/woogles-io/liwords/rpc/api/proto/league_service"
)

// LeagueService implements the LeagueService RPC interface
type LeagueService struct {
	store       league.Store
	userStore   user.Store
	cfg         *config.Config
	queries     *models.Queries
	stores      *stores.Stores
	gameCreator GameCreator
}

// authenticateLeaguePromoterOrAdmin checks if user has either CanManageLeagues or CanInviteToLeagues permission.
// This allows League Promoters to access read-only league management endpoints.
func (ls *LeagueService) authenticateLeaguePromoterOrAdmin(ctx context.Context) error {
	// First try CanManageLeagues (admins/managers)
	_, err := apiserver.AuthenticateWithPermission(ctx, ls.userStore, ls.queries, rbac.CanManageLeagues)
	if err == nil {
		return nil
	}
	// Fall back to CanInviteToLeagues (league promoters)
	_, err = apiserver.AuthenticateWithPermission(ctx, ls.userStore, ls.queries, rbac.CanInviteToLeagues)
	return err
}

// NewLeagueService creates a new LeagueService
func NewLeagueService(store league.Store, userStore user.Store, cfg *config.Config, queries *models.Queries,
	allStores *stores.Stores, gameCreator GameCreator) *LeagueService {
	return &LeagueService{
		store:       store,
		userStore:   userStore,
		cfg:         cfg,
		queries:     queries,
		stores:      allStores,
		gameCreator: gameCreator,
	}
}

// gameStats looks up finished games' stats: in the stats database, or for
// games not in it, from their turns or S3 copies.
func (ls *LeagueService) gameStats() GameStatsSource {
	var histories finishedgames.HistoryFetcher
	if ls.stores.GameHistoryArchiver != nil {
		histories = ls.stores.GameHistoryArchiver
	}
	return finishedgames.NewLookup(ls.queries, ls.stores.ClickHouseReader, histories, ls.cfg.WGLConfig())
}

// BootstrapSeason creates the first season for a league with explicit dates and status.
// This can only be used when the league has zero seasons.
func (ls *LeagueService) BootstrapSeason(
	ctx context.Context,
	req *connect.Request[pb.BootstrapSeasonRequest],
) (*connect.Response[pb.SeasonResponse], error) {
	// Authenticate - requires can_manage_leagues permission
	_, err := apiserver.AuthenticateWithPermission(ctx, ls.userStore, ls.queries, rbac.CanManageLeagues)
	if err != nil {
		return nil, err
	}

	// Parse league ID (could be UUID or slug)
	var leagueID uuid.UUID

	// Try parsing as UUID first
	leagueID, err = uuid.Parse(req.Msg.LeagueId)
	if err != nil {
		// Not a UUID, try as slug
		dbLeague, err := ls.store.GetLeagueBySlug(ctx, req.Msg.LeagueId)
		if err != nil {
			return nil, apiserver.InvalidArg(fmt.Sprintf("league not found: %s", req.Msg.LeagueId))
		}
		leagueID = dbLeague.Uuid
	}

	// Verify league exists
	_, err = ls.store.GetLeagueByUUID(ctx, leagueID)
	if err != nil {
		return nil, apiserver.InvalidArg(fmt.Sprintf("league not found: %s", leagueID))
	}

	// Check that no seasons exist (bootstrap only)
	existingSeasons, err := ls.store.GetSeasonsByLeague(ctx, leagueID)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to check existing seasons: %w", err))
	}
	if len(existingSeasons) > 0 {
		return nil, apiserver.InvalidArg("BootstrapSeason can only be used when league has zero seasons")
	}

	// Validate dates
	if req.Msg.StartDate == nil || req.Msg.EndDate == nil {
		return nil, apiserver.InvalidArg("start_date and end_date are required")
	}
	startTime := req.Msg.StartDate.AsTime()
	endTime := req.Msg.EndDate.AsTime()
	if endTime.Before(startTime) {
		return nil, apiserver.InvalidArg("end_date must be after start_date")
	}

	// Validate status
	if req.Msg.Status == ipc.SeasonStatus_SEASON_CANCELLED {
		return nil, apiserver.InvalidArg("cannot bootstrap season with CANCELLED status")
	}

	// Create the first season
	seasonID := uuid.New()
	season, err := ls.store.CreateSeason(ctx, models.CreateSeasonParams{
		Uuid:             seasonID,
		LeagueID:         leagueID,
		SeasonNumber:     1,
		StartDate:        pgtype.Timestamptz{Time: startTime, Valid: true},
		EndDate:          pgtype.Timestamptz{Time: endTime, Valid: true},
		Status:           int32(req.Msg.Status),
		PromotionFormula: int32(ipc.PromotionFormula_PROMO_N_DIV_6), // Default formula
	})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to create season: %w", err))
	}

	// If status is ACTIVE, set as current season
	// (REGISTRATION_OPEN and SCHEDULED seasons should not be set as current)
	if req.Msg.Status == ipc.SeasonStatus_SEASON_ACTIVE {
		err = ls.store.SetCurrentSeason(ctx, models.SetCurrentSeasonParams{
			Uuid:            leagueID,
			CurrentSeasonID: pgtype.UUID{Bytes: seasonID, Valid: true},
		})
		if err != nil {
			return nil, apiserver.InternalErr(fmt.Errorf("failed to set current season: %w", err))
		}
	}

	log.Info().
		Str("leagueID", leagueID.String()).
		Str("seasonID", seasonID.String()).
		Str("status", req.Msg.Status.String()).
		Time("startDate", startTime).
		Time("endDate", endTime).
		Msg("bootstrapped-first-season")

	// Convert to proto response
	protoSeason := &ipc.Season{
		Uuid:         season.Uuid.String(),
		LeagueId:     season.LeagueID.String(),
		SeasonNumber: season.SeasonNumber,
		StartDate:    timestamppb.New(season.StartDate.Time),
		EndDate:      timestamppb.New(season.EndDate.Time),
		Status:       ipc.SeasonStatus(season.Status),
		Divisions:    []*ipc.Division{}, // No divisions yet
	}

	return connect.NewResponse(&pb.SeasonResponse{
		Season: protoSeason,
	}), nil
}

// UpdateSeasonDates updates the start and end dates of a season.
// Works for seasons in any state (admin use only).
func (ls *LeagueService) UpdateSeasonDates(
	ctx context.Context,
	req *connect.Request[pb.UpdateSeasonDatesRequest],
) (*connect.Response[pb.SeasonResponse], error) {
	// Authenticate - requires can_manage_leagues permission
	_, err := apiserver.AuthenticateWithPermission(ctx, ls.userStore, ls.queries, rbac.CanManageLeagues)
	if err != nil {
		return nil, err
	}

	// Validate input
	if req.Msg.SeasonId == "" {
		return nil, apiserver.InvalidArg("season_id is required")
	}
	if req.Msg.StartDate == nil || req.Msg.EndDate == nil {
		return nil, apiserver.InvalidArg("start_date and end_date are required")
	}

	// Parse season ID
	seasonID, err := uuid.Parse(req.Msg.SeasonId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid season_id")
	}

	// Verify the season exists
	_, err = ls.store.GetSeason(ctx, seasonID)
	if err != nil {
		return nil, apiserver.InvalidArg(fmt.Sprintf("season not found: %s", req.Msg.SeasonId))
	}

	// Validate dates
	startTime := req.Msg.StartDate.AsTime()
	endTime := req.Msg.EndDate.AsTime()
	if endTime.Before(startTime) {
		return nil, apiserver.InvalidArg("end_date must be after start_date")
	}

	// Update the season dates
	err = ls.store.UpdateSeasonDates(ctx, models.UpdateSeasonDatesParams{
		Uuid:      seasonID,
		StartDate: pgtype.Timestamptz{Time: startTime, Valid: true},
		EndDate:   pgtype.Timestamptz{Time: endTime, Valid: true},
	})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to update season dates: %w", err))
	}

	log.Info().
		Str("seasonID", seasonID.String()).
		Time("startDate", startTime).
		Time("endDate", endTime).
		Msg("season-dates-updated")

	// Fetch updated season
	updatedSeason, err := ls.store.GetSeason(ctx, seasonID)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to fetch updated season: %w", err))
	}

	// Convert to proto response
	protoSeason := &ipc.Season{
		Uuid:         updatedSeason.Uuid.String(),
		LeagueId:     updatedSeason.LeagueID.String(),
		SeasonNumber: updatedSeason.SeasonNumber,
		StartDate:    timestamppb.New(updatedSeason.StartDate.Time),
		EndDate:      timestamppb.New(updatedSeason.EndDate.Time),
		Status:       ipc.SeasonStatus(updatedSeason.Status),
		Divisions:    []*ipc.Division{},
	}

	if updatedSeason.ActualEndDate.Valid {
		protoSeason.ActualEndDate = timestamppb.New(updatedSeason.ActualEndDate.Time)
	}

	return connect.NewResponse(&pb.SeasonResponse{
		Season: protoSeason,
	}), nil
}

func (ls *LeagueService) UpdateSeasonPromotionFormula(
	ctx context.Context,
	req *connect.Request[pb.UpdateSeasonPromotionFormulaRequest],
) (*connect.Response[pb.SeasonResponse], error) {
	// Authenticate - requires can_manage_leagues permission
	_, err := apiserver.AuthenticateWithPermission(ctx, ls.userStore, ls.queries, rbac.CanManageLeagues)
	if err != nil {
		return nil, err
	}

	// Validate input
	if req.Msg.SeasonId == "" {
		return nil, apiserver.InvalidArg("season_id is required")
	}

	// Parse season ID
	seasonID, err := uuid.Parse(req.Msg.SeasonId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid season_id")
	}

	// Get the season
	season, err := ls.store.GetSeason(ctx, seasonID)
	if err != nil {
		return nil, apiserver.InvalidArg(fmt.Sprintf("season not found: %s", req.Msg.SeasonId))
	}

	// Only allow updating formula when season is not COMPLETED
	status := ipc.SeasonStatus(season.Status)
	if status == ipc.SeasonStatus_SEASON_COMPLETED {
		return nil, apiserver.InvalidArg(fmt.Sprintf("cannot update promotion formula for a season with status %s", status.String()))
	}

	// Update the season promotion formula
	err = ls.store.UpdateSeasonPromotionFormula(ctx, models.UpdateSeasonPromotionFormulaParams{
		Uuid:             seasonID,
		PromotionFormula: int32(req.Msg.PromotionFormula),
	})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to update season promotion formula: %w", err))
	}

	log.Info().
		Str("seasonID", seasonID.String()).
		Str("promotionFormula", req.Msg.PromotionFormula.String()).
		Msg("season-promotion-formula-updated")

	// Fetch updated season
	updatedSeason, err := ls.store.GetSeason(ctx, seasonID)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to fetch updated season: %w", err))
	}

	// Convert to proto response
	protoSeason := &ipc.Season{
		Uuid:             updatedSeason.Uuid.String(),
		LeagueId:         updatedSeason.LeagueID.String(),
		SeasonNumber:     updatedSeason.SeasonNumber,
		StartDate:        timestamppb.New(updatedSeason.StartDate.Time),
		EndDate:          timestamppb.New(updatedSeason.EndDate.Time),
		Status:           ipc.SeasonStatus(updatedSeason.Status),
		PromotionFormula: ipc.PromotionFormula(updatedSeason.PromotionFormula),
		Divisions:        []*ipc.Division{},
	}

	if updatedSeason.ActualEndDate.Valid {
		protoSeason.ActualEndDate = timestamppb.New(updatedSeason.ActualEndDate.Time)
	}

	return connect.NewResponse(&pb.SeasonResponse{
		Season: protoSeason,
	}), nil
}

// RecalculateSeasonExtendedStats recalculates extended stats (avg scores, bingos, etc.)
// for all divisions in a season from all finished games, to repair them.
func (ls *LeagueService) RecalculateSeasonExtendedStats(
	ctx context.Context,
	req *connect.Request[pb.SeasonRequest],
) (*connect.Response[pb.RecalculateExtendedStatsResponse], error) {
	// Authenticate - requires can_manage_leagues permission
	_, err := apiserver.AuthenticateWithPermission(ctx, ls.userStore, ls.queries, rbac.CanManageLeagues)
	if err != nil {
		return nil, err
	}

	// Validate input
	seasonID, err := uuid.Parse(req.Msg.SeasonId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid season_id format")
	}

	// Verify season exists
	season, err := ls.store.GetSeason(ctx, seasonID)
	if err != nil {
		return nil, apiserver.InvalidArg(fmt.Sprintf("season not found: %s", req.Msg.SeasonId))
	}

	// Get all divisions for this season to count them
	divisions, err := ls.store.GetDivisionsBySeason(ctx, seasonID)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get divisions: %w", err))
	}

	// Perform the recalculation
	standingsManager := NewStandingsManager(ls.store)
	if err := standingsManager.RecalculateSeasonExtendedStats(ctx, seasonID, ls.gameStats()); err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to recalculate extended stats: %w", err))
	}

	// Also rebuild mistake index from the stored analysis results
	if err := standingsManager.RecalculateSeasonMistakeIndex(ctx, seasonID); err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to recalculate mistake index: %w", err))
	}

	log.Info().
		Str("seasonID", seasonID.String()).
		Int32("seasonNumber", season.SeasonNumber).
		Int("divisions", len(divisions)).
		Msg("recalculated-season-extended-stats")

	return connect.NewResponse(&pb.RecalculateExtendedStatsResponse{
		Success:            true,
		DivisionsProcessed: int32(len(divisions)),
		Message:            fmt.Sprintf("Successfully recalculated extended stats for season %d (%d divisions)", season.SeasonNumber, len(divisions)),
	}), nil
}

// Stub implementations for other RPC methods
// These will be implemented in future phases

func (ls *LeagueService) CreateLeague(
	ctx context.Context,
	req *connect.Request[pb.CreateLeagueRequest],
) (*connect.Response[pb.LeagueResponse], error) {
	// Authenticate - requires can_manage_leagues permission
	user, err := apiserver.AuthenticateWithPermission(ctx, ls.userStore, ls.queries, rbac.CanManageLeagues)
	if err != nil {
		return nil, err
	}

	// Validate input
	if req.Msg.Name == "" {
		return nil, apiserver.InvalidArg("name is required")
	}
	if req.Msg.Slug == "" {
		return nil, apiserver.InvalidArg("slug is required")
	}
	if req.Msg.Settings == nil {
		return nil, apiserver.InvalidArg("settings is required")
	}

	// Marshal settings to JSON
	settingsJSON, err := json.Marshal(req.Msg.Settings)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to marshal settings: %w", err))
	}

	// Create league
	leagueID := uuid.New()

	// Convert user UUID to int64 for createdBy
	userIDInt, err := ls.userStore.GetByUUID(ctx, user.UUID)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get user: %w", err))
	}

	league, err := ls.store.CreateLeague(ctx, models.CreateLeagueParams{
		Uuid:        leagueID,
		Name:        req.Msg.Name,
		Description: pgtype.Text{String: req.Msg.Description, Valid: req.Msg.Description != ""},
		Slug:        req.Msg.Slug,
		Settings:    settingsJSON,
		IsActive:    pgtype.Bool{Bool: true, Valid: true},
		CreatedBy:   pgtype.Int8{Int64: int64(userIDInt.ID), Valid: true},
	})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to create league: %w", err))
	}

	log.Info().
		Str("leagueID", leagueID.String()).
		Str("slug", req.Msg.Slug).
		Str("createdBy", user.UUID).
		Msg("league-created")

	// Convert to proto
	description := ""
	if league.Description.Valid {
		description = league.Description.String
	}
	isActive := false
	if league.IsActive.Valid {
		isActive = league.IsActive.Bool
	}

	protoLeague := &ipc.League{
		Uuid:        league.Uuid.String(),
		Name:        league.Name,
		Description: description,
		Slug:        league.Slug,
		Settings:    req.Msg.Settings,
		IsActive:    isActive,
	}

	return connect.NewResponse(&pb.LeagueResponse{League: protoLeague}), nil
}

func (ls *LeagueService) GetLeague(
	ctx context.Context,
	req *connect.Request[pb.LeagueRequest],
) (*connect.Response[pb.LeagueResponse], error) {
	// Parse league ID (UUID or slug)
	var league models.League
	var err error

	leagueID, err := uuid.Parse(req.Msg.LeagueId)
	if err != nil {
		// Try as slug
		league, err = ls.store.GetLeagueBySlug(ctx, req.Msg.LeagueId)
		if err != nil {
			return nil, apiserver.InvalidArg(fmt.Sprintf("league not found: %s", req.Msg.LeagueId))
		}
	} else {
		// Parse as UUID
		league, err = ls.store.GetLeagueByUUID(ctx, leagueID)
		if err != nil {
			return nil, apiserver.InvalidArg(fmt.Sprintf("league not found: %s", req.Msg.LeagueId))
		}
	}

	// Unmarshal settings
	var settings ipc.LeagueSettings
	if err := json.Unmarshal(league.Settings, &settings); err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to unmarshal settings: %w", err))
	}

	// Convert to proto
	description := ""
	if league.Description.Valid {
		description = league.Description.String
	}
	currentSeasonID := ""
	if league.CurrentSeasonID.Valid {
		currentSeasonUUID, err := uuid.FromBytes(league.CurrentSeasonID.Bytes[:])
		if err == nil {
			currentSeasonID = currentSeasonUUID.String()
		}
	}
	isActive := false
	if league.IsActive.Valid {
		isActive = league.IsActive.Bool
	}

	protoLeague := &ipc.League{
		Uuid:            league.Uuid.String(),
		Name:            league.Name,
		Description:     description,
		Slug:            league.Slug,
		Settings:        &settings,
		CurrentSeasonId: currentSeasonID,
		IsActive:        isActive,
	}

	return connect.NewResponse(&pb.LeagueResponse{League: protoLeague}), nil
}

func (ls *LeagueService) GetAllLeagues(
	ctx context.Context,
	req *connect.Request[pb.GetAllLeaguesRequest],
) (*connect.Response[pb.GetAllLeaguesResponse], error) {
	// Get all leagues
	dbLeagues, err := ls.store.GetAllLeagues(ctx, req.Msg.ActiveOnly)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get leagues: %w", err))
	}

	// Convert to proto
	protoLeagues := make([]*ipc.League, len(dbLeagues))
	for i, dbLeague := range dbLeagues {
		var settings ipc.LeagueSettings
		if err := json.Unmarshal(dbLeague.Settings, &settings); err != nil {
			return nil, apiserver.InternalErr(fmt.Errorf("failed to unmarshal settings: %w", err))
		}

		description := ""
		if dbLeague.Description.Valid {
			description = dbLeague.Description.String
		}
		currentSeasonID := ""
		if dbLeague.CurrentSeasonID.Valid {
			currentSeasonUUID, err := uuid.FromBytes(dbLeague.CurrentSeasonID.Bytes[:])
			if err == nil {
				currentSeasonID = currentSeasonUUID.String()
			}
		}
		isActive := false
		if dbLeague.IsActive.Valid {
			isActive = dbLeague.IsActive.Bool
		}

		protoLeagues[i] = &ipc.League{
			Uuid:            dbLeague.Uuid.String(),
			Name:            dbLeague.Name,
			Description:     description,
			Slug:            dbLeague.Slug,
			Settings:        &settings,
			CurrentSeasonId: currentSeasonID,
			IsActive:        isActive,
		}
	}

	return connect.NewResponse(&pb.GetAllLeaguesResponse{Leagues: protoLeagues}), nil
}

func (ls *LeagueService) UpdateLeagueSettings(
	ctx context.Context,
	req *connect.Request[pb.UpdateLeagueSettingsRequest],
) (*connect.Response[pb.LeagueResponse], error) {
	// Authenticate - requires can_manage_leagues permission
	_, err := apiserver.AuthenticateWithPermission(ctx, ls.userStore, ls.queries, rbac.CanManageLeagues)
	if err != nil {
		return nil, err
	}

	// Validate input
	if req.Msg.LeagueId == "" {
		return nil, apiserver.InvalidArg("league_id is required")
	}
	if req.Msg.Settings == nil {
		return nil, apiserver.InvalidArg("settings is required")
	}

	// Parse league ID
	leagueID, err := uuid.Parse(req.Msg.LeagueId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid league_id")
	}

	// Marshal settings to JSON
	settingsJSON, err := json.Marshal(req.Msg.Settings)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to marshal settings: %w", err))
	}

	// Update league settings
	err = ls.queries.UpdateLeagueSettings(ctx, models.UpdateLeagueSettingsParams{
		Uuid:     leagueID,
		Settings: settingsJSON,
	})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to update league settings: %w", err))
	}

	log.Info().
		Str("leagueID", leagueID.String()).
		Msg("league-settings-updated")

	// Fetch and return updated league
	league, err := ls.store.GetLeagueByUUID(ctx, leagueID)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to fetch updated league: %w", err))
	}

	// Convert to proto
	description := ""
	if league.Description.Valid {
		description = league.Description.String
	}
	isActive := false
	if league.IsActive.Valid {
		isActive = league.IsActive.Bool
	}

	protoLeague := &ipc.League{
		Uuid:        league.Uuid.String(),
		Name:        league.Name,
		Description: description,
		Slug:        league.Slug,
		Settings:    req.Msg.Settings,
		IsActive:    isActive,
	}

	return connect.NewResponse(&pb.LeagueResponse{League: protoLeague}), nil
}

func (ls *LeagueService) UpdateLeagueMetadata(
	ctx context.Context,
	req *connect.Request[pb.UpdateLeagueMetadataRequest],
) (*connect.Response[pb.LeagueResponse], error) {
	// Authenticate - requires can_manage_leagues permission
	_, err := apiserver.AuthenticateWithPermission(ctx, ls.userStore, ls.queries, rbac.CanManageLeagues)
	if err != nil {
		return nil, err
	}

	// Validate input
	if req.Msg.LeagueId == "" {
		return nil, apiserver.InvalidArg("league_id is required")
	}
	if req.Msg.Name == "" {
		return nil, apiserver.InvalidArg("name is required")
	}

	// Parse league ID
	leagueID, err := uuid.Parse(req.Msg.LeagueId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid league_id")
	}

	// Update league metadata
	err = ls.queries.UpdateLeagueMetadata(ctx, models.UpdateLeagueMetadataParams{
		Uuid:        leagueID,
		Name:        req.Msg.Name,
		Description: pgtype.Text{String: req.Msg.Description, Valid: req.Msg.Description != ""},
	})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to update league metadata: %w", err))
	}

	log.Info().
		Str("leagueID", leagueID.String()).
		Str("name", req.Msg.Name).
		Msg("league-metadata-updated")

	// Fetch and return updated league
	league, err := ls.store.GetLeagueByUUID(ctx, leagueID)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to fetch updated league: %w", err))
	}

	// Unmarshal settings
	var settings ipc.LeagueSettings
	if err := json.Unmarshal(league.Settings, &settings); err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to unmarshal settings: %w", err))
	}

	// Convert to proto
	description := ""
	if league.Description.Valid {
		description = league.Description.String
	}
	isActive := false
	if league.IsActive.Valid {
		isActive = league.IsActive.Bool
	}

	protoLeague := &ipc.League{
		Uuid:        league.Uuid.String(),
		Name:        league.Name,
		Description: description,
		Slug:        league.Slug,
		Settings:    &settings,
		IsActive:    isActive,
	}

	return connect.NewResponse(&pb.LeagueResponse{League: protoLeague}), nil
}

func (ls *LeagueService) GetSeason(
	ctx context.Context,
	req *connect.Request[pb.SeasonRequest],
) (*connect.Response[pb.SeasonResponse], error) {
	// Parse season ID
	seasonID, err := uuid.Parse(req.Msg.SeasonId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid season_id")
	}

	// Get season
	season, err := ls.store.GetSeason(ctx, seasonID)
	if err != nil {
		return nil, apiserver.InvalidArg(fmt.Sprintf("season not found: %s", req.Msg.SeasonId))
	}

	// Convert to proto
	protoSeason := &ipc.Season{
		Uuid:         season.Uuid.String(),
		LeagueId:     season.LeagueID.String(),
		SeasonNumber: season.SeasonNumber,
		StartDate:    timestamppb.New(season.StartDate.Time),
		EndDate:      timestamppb.New(season.EndDate.Time),
		Status:       ipc.SeasonStatus(season.Status),
		Divisions:    []*ipc.Division{}, // TODO: optionally load divisions
	}

	if season.ActualEndDate.Valid {
		protoSeason.ActualEndDate = timestamppb.New(season.ActualEndDate.Time)
	}

	return connect.NewResponse(&pb.SeasonResponse{Season: protoSeason}), nil
}

func (ls *LeagueService) GetCurrentSeason(
	ctx context.Context,
	req *connect.Request[pb.LeagueRequest],
) (*connect.Response[pb.SeasonResponse], error) {
	// Parse league ID (UUID or slug)
	var leagueID uuid.UUID
	var err error

	leagueID, err = uuid.Parse(req.Msg.LeagueId)
	if err != nil {
		// Try as slug
		league, err := ls.store.GetLeagueBySlug(ctx, req.Msg.LeagueId)
		if err != nil {
			return nil, apiserver.InvalidArg(fmt.Sprintf("league not found: %s", req.Msg.LeagueId))
		}
		leagueID = league.Uuid
	}

	// Get current season
	season, err := ls.store.GetCurrentSeason(ctx, leagueID)
	if err != nil {
		return nil, apiserver.InvalidArg(fmt.Sprintf("no current season found for league: %s", req.Msg.LeagueId))
	}

	// Convert to proto
	protoSeason := &ipc.Season{
		Uuid:         season.Uuid.String(),
		LeagueId:     season.LeagueID.String(),
		SeasonNumber: season.SeasonNumber,
		StartDate:    timestamppb.New(season.StartDate.Time),
		EndDate:      timestamppb.New(season.EndDate.Time),
		Status:       ipc.SeasonStatus(season.Status),
		Divisions:    []*ipc.Division{}, // TODO: optionally load divisions
	}

	if season.ActualEndDate.Valid {
		protoSeason.ActualEndDate = timestamppb.New(season.ActualEndDate.Time)
	}

	return connect.NewResponse(&pb.SeasonResponse{Season: protoSeason}), nil
}

func (ls *LeagueService) GetPastSeasons(
	ctx context.Context,
	req *connect.Request[pb.LeagueRequest],
) (*connect.Response[pb.PastSeasonsResponse], error) {
	// Parse league ID (UUID or slug)
	var leagueID uuid.UUID
	var err error

	leagueID, err = uuid.Parse(req.Msg.LeagueId)
	if err != nil {
		// Try as slug
		league, err := ls.store.GetLeagueBySlug(ctx, req.Msg.LeagueId)
		if err != nil {
			return nil, apiserver.InvalidArg(fmt.Sprintf("league not found: %s", req.Msg.LeagueId))
		}
		leagueID = league.Uuid
	}

	// Get past seasons
	dbSeasons, err := ls.store.GetPastSeasons(ctx, leagueID)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get past seasons: %w", err))
	}

	// Convert to proto
	protoSeasons := make([]*ipc.Season, len(dbSeasons))
	for i, season := range dbSeasons {
		protoSeasons[i] = &ipc.Season{
			Uuid:         season.Uuid.String(),
			LeagueId:     season.LeagueID.String(),
			SeasonNumber: season.SeasonNumber,
			StartDate:    timestamppb.New(season.StartDate.Time),
			EndDate:      timestamppb.New(season.EndDate.Time),
			Status:       ipc.SeasonStatus(season.Status),
			Divisions:    []*ipc.Division{},
		}

		if season.ActualEndDate.Valid {
			protoSeasons[i].ActualEndDate = timestamppb.New(season.ActualEndDate.Time)
		}
	}

	return connect.NewResponse(&pb.PastSeasonsResponse{Seasons: protoSeasons}), nil
}

func (ls *LeagueService) GetAllSeasons(
	ctx context.Context,
	req *connect.Request[pb.LeagueRequest],
) (*connect.Response[pb.AllSeasonsResponse], error) {
	// Parse league ID (UUID or slug)
	var leagueID uuid.UUID
	var err error

	leagueID, err = uuid.Parse(req.Msg.LeagueId)
	if err != nil {
		// Try as slug
		league, err := ls.store.GetLeagueBySlug(ctx, req.Msg.LeagueId)
		if err != nil {
			return nil, apiserver.InvalidArg(fmt.Sprintf("league not found: %s", req.Msg.LeagueId))
		}
		leagueID = league.Uuid
	}

	// Get all seasons (regardless of status)
	dbSeasons, err := ls.store.GetSeasonsByLeague(ctx, leagueID)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get all seasons: %w", err))
	}

	// Convert to proto
	protoSeasons := make([]*ipc.Season, len(dbSeasons))
	for i, season := range dbSeasons {
		protoSeasons[i] = &ipc.Season{
			Uuid:             season.Uuid.String(),
			LeagueId:         season.LeagueID.String(),
			SeasonNumber:     season.SeasonNumber,
			StartDate:        timestamppb.New(season.StartDate.Time),
			EndDate:          timestamppb.New(season.EndDate.Time),
			Status:           ipc.SeasonStatus(season.Status),
			PromotionFormula: ipc.PromotionFormula(season.PromotionFormula),
			Divisions:        []*ipc.Division{},
		}

		if season.ActualEndDate.Valid {
			protoSeasons[i].ActualEndDate = timestamppb.New(season.ActualEndDate.Time)
		}
	}

	return connect.NewResponse(&pb.AllSeasonsResponse{Seasons: protoSeasons}), nil
}

// maxRecentSeasons is the most seasons GetRecentSeasons returns.
const maxRecentSeasons int32 = 50

func (ls *LeagueService) GetRecentSeasons(
	ctx context.Context,
	req *connect.Request[pb.GetRecentSeasonsRequest],
) (*connect.Response[pb.RecentSeasonsResponse], error) {
	// Parse league ID (UUID or slug)
	var leagueID uuid.UUID
	var err error

	leagueID, err = uuid.Parse(req.Msg.LeagueId)
	if err != nil {
		// Try as slug
		league, err := ls.store.GetLeagueBySlug(ctx, req.Msg.LeagueId)
		if err != nil {
			return nil, apiserver.InvalidArg(fmt.Sprintf("league not found: %s", req.Msg.LeagueId))
		}
		leagueID = league.Uuid
	}

	// Default to 2 if no limit specified
	limit := req.Msg.Limit
	if limit <= 0 {
		limit = 2
	}
	if limit > maxRecentSeasons {
		limit = maxRecentSeasons
	}

	// Get recent seasons
	dbSeasons, err := ls.store.GetRecentSeasons(ctx, models.GetRecentSeasonsParams{
		LeagueID: leagueID,
		Limit:    limit,
	})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get recent seasons: %w", err))
	}

	// Convert to proto - include champion info for completed seasons
	protoSeasons := make([]*ipc.Season, len(dbSeasons))
	for i, season := range dbSeasons {
		protoSeasons[i] = &ipc.Season{
			Uuid:             season.Uuid.String(),
			LeagueId:         season.LeagueID.String(),
			SeasonNumber:     season.SeasonNumber,
			StartDate:        timestamppb.New(season.StartDate.Time),
			EndDate:          timestamppb.New(season.EndDate.Time),
			Status:           ipc.SeasonStatus(season.Status),
			PromotionFormula: ipc.PromotionFormula(season.PromotionFormula),
			Divisions:        []*ipc.Division{},
		}

		if season.ActualEndDate.Valid {
			protoSeasons[i].ActualEndDate = timestamppb.New(season.ActualEndDate.Time)
		}

		// For completed seasons, fetch champion directly
		if season.Status == int32(ipc.SeasonStatus_SEASON_COMPLETED) {
			champion, err := ls.store.GetSeasonChampion(ctx, season.Uuid)
			if err == nil {
				// Add a division with just the champion standing
				protoSeasons[i].Divisions = []*ipc.Division{
					{
						DivisionNumber: 1,
						Standings: []*ipc.LeaguePlayerStanding{
							{
								UserId:   champion.UserUuid,
								Username: champion.Username,
								Result:   ipc.StandingResult_RESULT_CHAMPION,
							},
						},
					},
				}
			}
		}
	}

	return connect.NewResponse(&pb.RecentSeasonsResponse{Seasons: protoSeasons}), nil
}

// OpenRegistration opens registration for a specific season
func (ls *LeagueService) OpenRegistration(
	ctx context.Context,
	req *connect.Request[pb.OpenRegistrationRequest],
) (*connect.Response[pb.SeasonResponse], error) {
	// Authenticate - requires can_manage_leagues permission
	_, err := apiserver.AuthenticateWithPermission(ctx, ls.userStore, ls.queries, rbac.CanManageLeagues)
	if err != nil {
		return nil, err
	}

	// season_id is required
	if req.Msg.SeasonId == "" {
		return nil, apiserver.InvalidArg("season_id is required")
	}

	seasonID, err := uuid.Parse(req.Msg.SeasonId)
	if err != nil {
		return nil, apiserver.InvalidArg(fmt.Sprintf("invalid season_id: %s", req.Msg.SeasonId))
	}

	lifecycleMgr := NewSeasonLifecycleManager(ls.stores, RealClock{})
	result, err := lifecycleMgr.OpenRegistrationForSeason(ctx, seasonID)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to open registration: %w", err))
	}

	// Get the season
	season, err := ls.store.GetSeason(ctx, result.NextSeasonID)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get season: %w", err))
	}

	// Convert to proto response
	protoSeason := &ipc.Season{
		Uuid:         season.Uuid.String(),
		LeagueId:     season.LeagueID.String(),
		SeasonNumber: season.SeasonNumber,
		StartDate:    timestamppb.New(season.StartDate.Time),
		EndDate:      timestamppb.New(season.EndDate.Time),
		Status:       ipc.SeasonStatus(season.Status),
		Divisions:    []*ipc.Division{}, // No divisions created yet
	}

	log.Info().
		Str("leagueID", result.LeagueID.String()).
		Str("seasonID", result.NextSeasonID.String()).
		Int32("seasonNumber", result.NextSeasonNumber).
		Msg("registration-opened")

	return connect.NewResponse(&pb.SeasonResponse{Season: protoSeason}), nil
}

func (ls *LeagueService) GetDivisionStandings(
	ctx context.Context,
	req *connect.Request[pb.DivisionRequest],
) (*connect.Response[pb.DivisionStandingsResponse], error) {
	// Parse division ID
	divisionID, err := uuid.Parse(req.Msg.DivisionId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid division_id")
	}

	// Get division
	division, err := ls.store.GetDivision(ctx, divisionID)
	if err != nil {
		return nil, apiserver.InvalidArg(fmt.Sprintf("division not found: %s", req.Msg.DivisionId))
	}

	// Get standings
	standings, err := ls.store.GetStandings(ctx, divisionID)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get standings: %w", err))
	}

	// Sort standings by points, spread, username
	SortStandingsByRank(standings)

	// Convert standings to proto
	protoStandings := make([]*ipc.LeaguePlayerStanding, len(standings))
	for i, standing := range standings {
		// Use user info from the JOIN (no need to query separately)
		userUUID := standing.UserUuid
		username := standing.Username
		if username == "" {
			username = "Unknown"
		}

		resultValue := ipc.StandingResult_RESULT_NONE
		if standing.Result.Valid {
			resultValue = ipc.StandingResult(standing.Result.Int32)
		}

		protoStandings[i] = &ipc.LeaguePlayerStanding{
			UserId:                   userUUID,
			Username:                 username,
			Rank:                     int32(i + 1), // Rank is position in sorted array
			Wins:                     standing.Wins.Int32,
			Losses:                   standing.Losses.Int32,
			Draws:                    standing.Draws.Int32,
			Spread:                   standing.Spread.Int32,
			GamesPlayed:              standing.GamesPlayed.Int32,
			GamesRemaining:           standing.GamesRemaining.Int32,
			Result:                   resultValue,
			TotalScore:               standing.TotalScore.Int32,
			TotalOpponentScore:       standing.TotalOpponentScore.Int32,
			TotalBingos:              standing.TotalBingos.Int32,
			TotalOpponentBingos:      standing.TotalOpponentBingos.Int32,
			TotalTurns:               standing.TotalTurns.Int32,
			HighTurn:                 standing.HighTurn.Int32,
			HighGame:                 standing.HighGame.Int32,
			Timeouts:                 standing.Timeouts.Int32,
			BlanksPlayed:             standing.BlanksPlayed.Int32,
			TotalTilesPlayed:         standing.TotalTilesPlayed.Int32,
			TotalOpponentTilesPlayed: standing.TotalOpponentTilesPlayed.Int32,
		}
	}

	// Compute possible rank bounds using actual remaining pairings
	unfinished, err := ls.store.GetUnfinishedDivisionGames(ctx, divisionID)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get unfinished games: %w", err))
	}
	standingInfos := make([]standingInfo, len(standings))
	for i, s := range standings {
		standingInfos[i] = StandingInfoFromRow(
			s.UserID, s.Wins.Int32, s.Draws.Int32,
			s.Spread.Int32, s.GamesRemaining.Int32,
		)
	}
	ufGames := make([]unfinishedGame, len(unfinished))
	for i, uf := range unfinished {
		ufGames[i] = UnfinishedGameFromRow(uf.Player0ID, uf.Player1ID)
	}
	rankBounds := CalculatePossibleRanks(standingInfos, ufGames)
	for i := range protoStandings {
		protoStandings[i].BestRank = int32(rankBounds[i].BestRank)
		protoStandings[i].WorstRank = int32(rankBounds[i].WorstRank)
	}

	// Build division proto
	divisionName := ""
	if division.DivisionName.Valid {
		divisionName = division.DivisionName.String
	}
	isComplete := false
	if division.IsComplete.Valid {
		isComplete = division.IsComplete.Bool
	}

	protoDivision := &ipc.Division{
		Uuid:           division.Uuid.String(),
		SeasonId:       division.SeasonID.String(),
		DivisionNumber: division.DivisionNumber,
		DivisionName:   divisionName,
		Standings:      protoStandings,
		IsComplete:     isComplete,
	}

	return connect.NewResponse(&pb.DivisionStandingsResponse{Division: protoDivision}), nil
}

func (ls *LeagueService) GetAllDivisionStandings(
	ctx context.Context,
	req *connect.Request[pb.SeasonRequest],
) (*connect.Response[pb.AllDivisionStandingsResponse], error) {
	// Parse season ID
	seasonID, err := uuid.Parse(req.Msg.SeasonId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid season_id")
	}

	// Fetch the whole season's divisions, standings, registrations, and
	// unfinished games in one repeatable-read transaction. A consistent snapshot
	// is required for correct rank bounds: CalculatePossibleRanks correlates each
	// player's games remaining (from standings) with the unfinished pairing list,
	// so a game finishing between two reads would desync them into impossible
	// bounds. It also collapses the old per-division N*3 query fan-out into three
	// batched queries.
	snapshot, err := ls.store.GetSeasonStandingsSnapshot(ctx, seasonID)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get season standings: %w", err))
	}

	// Average opponent mistake index per player (users.id), over the same
	// analyzed games as the player's own average.
	oppMIRows, err := ls.store.GetSeasonOpponentMistakeIndex(ctx, seasonID)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get opponent mistake index: %w", err))
	}
	avgOpponentMistakeIndex := make(map[int32]float64, len(oppMIRows))
	for _, r := range oppMIRows {
		if r.N > 0 {
			avgOpponentMistakeIndex[r.UserID] = r.Total / float64(r.N)
		}
	}
	divisions := snapshot.Divisions

	// Split the batched, division_number-ordered rows into per-division buckets
	// aligned to divisions. The standings and registration row shapes match the
	// single-division queries, so convert them and reuse the assembly below.
	divIDs := make([]uuid.UUID, len(divisions))
	for i, division := range divisions {
		divisionUUID, err := uuid.FromBytes(division.Uuid[:])
		if err != nil {
			return nil, apiserver.InternalErr(fmt.Errorf("failed to parse division UUID: %w", err))
		}
		divIDs[i] = divisionUUID
	}
	allStandings := make([]models.GetStandingsRow, len(snapshot.Standings))
	for i, r := range snapshot.Standings {
		allStandings[i] = models.GetStandingsRow(r)
	}
	allRegistrations := make([]models.GetDivisionRegistrationsRow, len(snapshot.Registrations))
	for i, r := range snapshot.Registrations {
		allRegistrations[i] = models.GetDivisionRegistrationsRow(r)
	}
	standingsByDivision := groupByDivision(divIDs, allStandings,
		func(r models.GetStandingsRow) uuid.UUID { return r.DivisionID })
	registrationsByDivision := groupByDivision(divIDs, allRegistrations,
		func(r models.GetDivisionRegistrationsRow) uuid.UUID { return uuid.UUID(r.DivisionID.Bytes) })
	unfinishedByDivision := groupByDivision(divIDs, snapshot.Unfinished,
		func(r models.GetUnfinishedGamesForDivisionsRow) uuid.UUID { return uuid.UUID(r.DivisionID.Bytes) })

	// Divisions are independent, so run the per-division assembly concurrently;
	// the CPU-bound CalculatePossibleRanks call dominates on large divisions near
	// mid-season and bounds wall-clock at max-per-division instead of sum. All DB
	// I/O is already done above, so these goroutines are pure CPU.
	protoDivisions := make([]*ipc.Division, len(divisions))
	var eg errgroup.Group
	for i, division := range divisions {
		divisionUUID := divIDs[i]
		standings := standingsByDivision[i]
		registrations := registrationsByDivision[i]
		unfinished := unfinishedByDivision[i]
		eg.Go(func() error {
			// Build a map of existing standings by user ID
			standingsMap := make(map[int32]models.GetStandingsRow)
			for _, standing := range standings {
				standingsMap[standing.UserID] = standing
			}

			// Build a map of registrations by user ID to get placement status
			registrationMap := make(map[int32]models.GetDivisionRegistrationsRow)
			for _, reg := range registrations {
				registrationMap[reg.UserID] = reg
			}

			// Calculate expected games per player based on division size
			expectedGames := CalculateExpectedGamesPerPlayer(len(registrations))

			// Merge standings with registrations - show all registered players
			// Use actual standings where available, zeros for others
			mergedStandings := make([]models.GetStandingsRow, len(registrations))
			for j, reg := range registrations {
				if existing, ok := standingsMap[reg.UserID]; ok {
					mergedStandings[j] = existing
				} else {
					// Player has no standings yet (no finished games) - show zeros with expected games remaining
					mergedStandings[j] = models.GetStandingsRow{
						UserID:         reg.UserID,
						UserUuid:       reg.UserUuid, // From JOIN
						Username:       reg.Username, // From JOIN, needed for sort tiebreaker
						Wins:           pgtype.Int4{Int32: 0, Valid: true},
						Losses:         pgtype.Int4{Int32: 0, Valid: true},
						Draws:          pgtype.Int4{Int32: 0, Valid: true},
						Spread:         pgtype.Int4{Int32: 0, Valid: true},
						GamesPlayed:    pgtype.Int4{Int32: 0, Valid: true},
						GamesRemaining: pgtype.Int4{Int32: int32(expectedGames), Valid: true},
						Result:         pgtype.Int4{Valid: false},
					}
				}
			}

			standings = mergedStandings

			// Sort standings by points, spread, username
			SortStandingsByRank(standings)

			// Convert standings to proto
			protoStandings := make([]*ipc.LeaguePlayerStanding, len(standings))
			for j, standing := range standings {
				userUUID := standing.UserUuid
				username := standing.Username
				if username == "" {
					username = "Unknown"
				}

				resultValue := ipc.StandingResult_RESULT_NONE
				if standing.Result.Valid {
					resultValue = ipc.StandingResult(standing.Result.Int32)
				}

				// Get placement status from registration
				placementStatus := ipc.PlacementStatus_PLACEMENT_NONE
				if reg, ok := registrationMap[standing.UserID]; ok && reg.PlacementStatus.Valid {
					placementStatus = ipc.PlacementStatus(reg.PlacementStatus.Int32)
				}

				var avgMistakeIndex float64
				if standing.GamesAnalyzed.Valid && standing.GamesAnalyzed.Int32 > 0 && standing.TotalMistakeIndex.Valid {
					avgMistakeIndex = standing.TotalMistakeIndex.Float64 / float64(standing.GamesAnalyzed.Int32)
				}

				// Set only for players with analyzed games, so a client can
				// tell "none" from 0.
				var avgOpponentMI *float64
				if v, ok := avgOpponentMistakeIndex[standing.UserID]; ok {
					avgOpponentMI = &v
				}

				protoStandings[j] = &ipc.LeaguePlayerStanding{
					UserId:                   userUUID,
					Username:                 username,
					Rank:                     int32(j + 1), // Rank is position in sorted array
					Wins:                     standing.Wins.Int32,
					Losses:                   standing.Losses.Int32,
					Draws:                    standing.Draws.Int32,
					Spread:                   standing.Spread.Int32,
					GamesPlayed:              standing.GamesPlayed.Int32,
					GamesRemaining:           standing.GamesRemaining.Int32,
					Result:                   resultValue,
					TotalScore:               standing.TotalScore.Int32,
					TotalOpponentScore:       standing.TotalOpponentScore.Int32,
					TotalBingos:              standing.TotalBingos.Int32,
					TotalOpponentBingos:      standing.TotalOpponentBingos.Int32,
					TotalTurns:               standing.TotalTurns.Int32,
					HighTurn:                 standing.HighTurn.Int32,
					HighGame:                 standing.HighGame.Int32,
					Timeouts:                 standing.Timeouts.Int32,
					BlanksPlayed:             standing.BlanksPlayed.Int32,
					TotalTilesPlayed:         standing.TotalTilesPlayed.Int32,
					TotalOpponentTilesPlayed: standing.TotalOpponentTilesPlayed.Int32,
					PlacementStatus:          placementStatus,
					AvgMistakeIndex:          avgMistakeIndex,
					AvgOpponentMistakeIndex:  avgOpponentMI,
					GamesAnalyzed:            standing.GamesAnalyzed.Int32,
				}
			}

			// Compute possible rank bounds using actual remaining pairings
			standingInfos := make([]standingInfo, len(standings))
			for j, s := range standings {
				standingInfos[j] = StandingInfoFromRow(
					s.UserID, s.Wins.Int32, s.Draws.Int32,
					s.Spread.Int32, s.GamesRemaining.Int32,
				)
			}
			ufGames := make([]unfinishedGame, len(unfinished))
			for j, uf := range unfinished {
				ufGames[j] = UnfinishedGameFromRow(uf.Player0ID, uf.Player1ID)
			}
			rankBounds := CalculatePossibleRanks(standingInfos, ufGames)
			for j := range protoStandings {
				protoStandings[j].BestRank = int32(rankBounds[j].BestRank)
				protoStandings[j].WorstRank = int32(rankBounds[j].WorstRank)
			}

			divisionName := ""
			if division.DivisionName.Valid {
				divisionName = division.DivisionName.String
			}
			isComplete := false
			if division.IsComplete.Valid {
				isComplete = division.IsComplete.Bool
			}

			protoDivisions[i] = &ipc.Division{
				Uuid:           divisionUUID.String(),
				SeasonId:       division.SeasonID.String(),
				DivisionNumber: division.DivisionNumber,
				DivisionName:   divisionName,
				Standings:      protoStandings,
				IsComplete:     isComplete,
			}
			return nil
		})
	}
	if err := eg.Wait(); err != nil {
		return nil, err
	}

	return connect.NewResponse(&pb.AllDivisionStandingsResponse{Divisions: protoDivisions}), nil
}

func (ls *LeagueService) GetDivisionTimeBankWarnings(
	ctx context.Context,
	req *connect.Request[ipc.GetDivisionTimeBankWarningsRequest],
) (*connect.Response[ipc.GetDivisionTimeBankWarningsResponse], error) {
	// Parse division ID
	divisionID, err := uuid.Parse(req.Msg.DivisionId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid division_id")
	}

	// Default to 24 hours if not specified
	thresholdHours := req.Msg.ThresholdHours
	if thresholdHours <= 0 {
		thresholdHours = 24
	}

	// Convert hours to milliseconds for the query
	thresholdMs := int64(thresholdHours) * 60 * 60 * 1000
	nowMs := time.Now().UnixMilli()

	// Query time bank status
	rows, err := ls.queries.GetDivisionTimeBankStatus(ctx, models.GetDivisionTimeBankStatusParams{
		DivisionID:  pgtype.UUID{Bytes: divisionID, Valid: true},
		NowMs:       nowMs,
		ThresholdMs: thresholdMs,
	})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get time bank status: %w", err))
	}

	// Convert to proto
	warnings := make([]*ipc.TimeBankWarning, 0, len(rows))
	for _, row := range rows {
		warnings = append(warnings, &ipc.TimeBankWarning{
			UserId:               row.UserUuid,
			Username:             row.Username,
			LowTimebankGameCount: int32(row.LowTimebankGameCount),
		})
	}

	return connect.NewResponse(&ipc.GetDivisionTimeBankWarningsResponse{
		Warnings: warnings,
	}), nil
}

func (ls *LeagueService) RegisterForSeason(
	ctx context.Context,
	req *connect.Request[pb.RegisterRequest],
) (*connect.Response[pb.RegisterResponse], error) {
	// Authenticate - requires user to be logged in
	user, err := apiserver.AuthUser(ctx, ls.userStore)
	if err != nil {
		return nil, err
	}

	// Check if user has can_play_leagues permission
	hasPermission, err := rbac.HasPermission(ctx, ls.queries, uint(user.ID), rbac.CanPlayLeagues)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to check league permissions: %w", err))
	}
	if !hasPermission {
		return nil, apiserver.PermissionDenied("You need permission to play in leagues. Please contact a League Promoter for access.")
	}

	// Parse season ID (required)
	if req.Msg.SeasonId == "" {
		return nil, apiserver.InvalidArg("season_id is required")
	}
	seasonID, err := uuid.Parse(req.Msg.SeasonId)
	if err != nil {
		return nil, apiserver.InvalidArg(fmt.Sprintf("invalid season_id: %s", req.Msg.SeasonId))
	}

	// Get the season
	season, err := ls.store.GetSeason(ctx, seasonID)
	if err != nil {
		return nil, apiserver.InvalidArg(fmt.Sprintf("season not found: %s", req.Msg.SeasonId))
	}

	// Validate that registration is open (only REGISTRATION_OPEN status)
	if season.Status != int32(ipc.SeasonStatus_SEASON_REGISTRATION_OPEN) {
		return nil, apiserver.InvalidArg(fmt.Sprintf("registration is not open for this season (current status: %s)", ipc.SeasonStatus(season.Status).String()))
	}

	// Register the player
	regMgr := NewRegistrationManager(ls.store, RealClock{}, ls.stores)
	err = regMgr.RegisterPlayer(ctx, int32(user.ID), season.Uuid)
	if errors.Is(err, ErrBotsCantPlayLeagues) {
		return nil, apiserver.PermissionDenied(err.Error())
	}
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to register player: %w", err))
	}

	log.Info().
		Str("userID", user.UUID).
		Str("seasonID", season.Uuid.String()).
		Str("leagueID", season.LeagueID.String()).
		Msg("player-registered-for-season")

	// Send registration confirmation email
	league, err := ls.store.GetLeagueByUUID(ctx, season.LeagueID)
	if err == nil && user.Email != "" {
		cfg, err := config.Ctx(ctx)
		if err == nil {
			SendRegistrationConfirmationEmail(ctx, cfg, user.Email, user.Username, league.Name, league.Slug, int(season.SeasonNumber))
		}
	}

	return connect.NewResponse(&pb.RegisterResponse{
		Success:  true,
		SeasonId: season.Uuid.String(),
	}), nil
}

func (ls *LeagueService) UnregisterFromSeason(
	ctx context.Context,
	req *connect.Request[pb.UnregisterRequest],
) (*connect.Response[pb.UnregisterResponse], error) {
	// Authenticate - requires user to be logged in
	user, err := apiserver.AuthUser(ctx, ls.userStore)
	if err != nil {
		return nil, err
	}

	// Parse season ID
	seasonID, err := uuid.Parse(req.Msg.SeasonId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid season_id")
	}

	// Get the season to check status
	season, err := ls.store.GetSeason(ctx, seasonID)
	if err != nil {
		return nil, apiserver.InvalidArg(fmt.Sprintf("season not found: %s", req.Msg.SeasonId))
	}

	// Validate that season is not active
	if season.Status == int32(ipc.SeasonStatus_SEASON_ACTIVE) {
		return nil, apiserver.InvalidArg("cannot unregister from an active season")
	}

	// Allow user to specify different user_id only if they have manage or promoter permission
	userDBIDToUnregister := int32(user.ID)
	userUUIDForLogging := user.UUID
	if req.Msg.UserId != "" && req.Msg.UserId != user.UUID {
		// Check if user has manage or league promoter permission
		if err := ls.authenticateLeaguePromoterOrAdmin(ctx); err != nil {
			return nil, apiserver.PermissionDenied("cannot unregister other users")
		}

		// Look up the target user to get their database ID
		targetUser, err := ls.userStore.GetByUUID(ctx, req.Msg.UserId)
		if err != nil {
			return nil, apiserver.InvalidArg(fmt.Sprintf("user not found: %s", req.Msg.UserId))
		}
		userDBIDToUnregister = int32(targetUser.ID)
		userUUIDForLogging = targetUser.UUID
	}

	// Unregister the player
	err = ls.store.UnregisterPlayer(ctx, models.UnregisterPlayerParams{
		SeasonID: seasonID,
		UserID:   userDBIDToUnregister,
	})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to unregister player: %w", err))
	}

	log.Info().
		Str("userID", userUUIDForLogging).
		Str("seasonID", seasonID.String()).
		Msg("player-unregistered-from-season")

	// Send unregistration confirmation email
	league, err := ls.store.GetLeagueByUUID(ctx, season.LeagueID)
	if err == nil {
		// Get user email (might be different from logged-in user if promoter unregistering someone)
		targetUser, err := ls.userStore.GetByUUID(ctx, userUUIDForLogging)
		if err == nil && targetUser.Email != "" {
			cfg, err := config.Ctx(ctx)
			if err == nil {
				SendUnregistrationConfirmationEmail(ctx, cfg, targetUser.Email, targetUser.Username, league.Name, league.Slug, int(season.SeasonNumber))
			}
		}
	}

	return connect.NewResponse(&pb.UnregisterResponse{Success: true}), nil
}

func (ls *LeagueService) GetSeasonRegistrations(
	ctx context.Context,
	req *connect.Request[pb.SeasonRequest],
) (*connect.Response[pb.SeasonRegistrationsResponse], error) {
	// Parse season ID
	seasonID, err := uuid.Parse(req.Msg.SeasonId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid season_id")
	}

	// Get all registrations for the season
	rm := NewRegistrationManager(ls.store, RealClock{}, ls.stores)
	registrations, err := rm.GetSeasonRegistrations(ctx, seasonID)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get season registrations: %w", err))
	}

	// Convert to proto
	protoRegistrations := make([]*pb.SeasonRegistration, len(registrations))
	for i, reg := range registrations {
		// Get user info from query result (already joined)
		username := "Unknown"
		if reg.Username != "" {
			username = reg.Username
		}

		divisionID := ""
		divisionNumber := int32(0)
		if reg.DivisionID.Valid {
			divUUID, err := uuid.FromBytes(reg.DivisionID.Bytes[:])
			if err == nil {
				divisionID = divUUID.String()
			}
		}
		// Division number comes from the query JOIN (no extra query needed!)
		if reg.DivisionNumber.Valid {
			divisionNumber = reg.DivisionNumber.Int32
		}

		protoRegistrations[i] = &pb.SeasonRegistration{
			UserId:         reg.UserUuid,
			Username:       username,
			SeasonId:       reg.SeasonID.String(),
			DivisionId:     divisionID,
			DivisionNumber: divisionNumber,
		}
	}

	return connect.NewResponse(&pb.SeasonRegistrationsResponse{
		Registrations: protoRegistrations,
	}), nil
}

func (ls *LeagueService) InviteUserToLeagues(
	ctx context.Context,
	req *connect.Request[pb.InviteUserRequest],
) (*connect.Response[pb.InviteUserResponse], error) {
	// Authenticate and check for can_invite_to_leagues permission
	inviter, err := apiserver.AuthenticateWithPermission(ctx, ls.userStore, ls.queries, rbac.CanInviteToLeagues)
	if err != nil {
		return nil, err
	}

	// Validate user_id
	if req.Msg.UserId == "" {
		return nil, apiserver.InvalidArg("user_id is required")
	}

	// Get the target user
	targetUser, err := ls.userStore.GetByUUID(ctx, req.Msg.UserId)
	if err != nil {
		return nil, apiserver.InvalidArg(fmt.Sprintf("user not found: %s", req.Msg.UserId))
	}

	// Assign the League Player role (which grants can_play_leagues permission)
	err = ls.queries.AssignRole(ctx, models.AssignRoleParams{
		Username: targetUser.Username,
		RoleName: string(rbac.LeaguePlayer),
	})
	if err != nil {
		// Check if this is a duplicate key error (user already has the role)
		if strings.Contains(err.Error(), "duplicate key value violates unique constraint") ||
			strings.Contains(err.Error(), "user_roles_pkey") {
			return connect.NewResponse(&pb.InviteUserResponse{
				Success: true,
				Message: fmt.Sprintf("%s already has league access", targetUser.Username),
			}), nil
		}
		return nil, apiserver.InternalErr(fmt.Errorf("failed to assign league player role: %w", err))
	}

	log.Info().
		Str("inviterID", inviter.UUID).
		Str("inviterUsername", inviter.Username).
		Str("invitedUserID", targetUser.UUID).
		Str("invitedUsername", targetUser.Username).
		Msg("user-invited-to-leagues")

	return connect.NewResponse(&pb.InviteUserResponse{
		Success: true,
		Message: fmt.Sprintf("%s has been granted access to leagues", targetUser.Username),
	}), nil
}

func (ls *LeagueService) RevokeUserFromLeagues(
	ctx context.Context,
	req *connect.Request[pb.InviteUserRequest],
) (*connect.Response[pb.InviteUserResponse], error) {
	revoker, err := apiserver.AuthenticateWithPermission(ctx, ls.userStore, ls.queries, rbac.CanRevokeFromLeagues)
	if err != nil {
		return nil, err
	}

	if req.Msg.UserId == "" {
		return nil, apiserver.InvalidArg("user_id is required")
	}

	targetUser, err := ls.userStore.GetByUUID(ctx, req.Msg.UserId)
	if err != nil {
		return nil, apiserver.InvalidArg(fmt.Sprintf("user not found: %s", req.Msg.UserId))
	}

	rows, err := ls.queries.UnassignRole(ctx, models.UnassignRoleParams{
		Username: targetUser.Username,
		RoleName: string(rbac.LeaguePlayer),
	})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to revoke league player role: %w", err))
	}

	log.Info().
		Str("revokerID", revoker.UUID).
		Str("revokerUsername", revoker.Username).
		Str("revokedUserID", targetUser.UUID).
		Str("revokedUsername", targetUser.Username).
		Int64("rowsAffected", rows).
		Msg("user-revoked-from-leagues")

	if rows == 0 {
		return connect.NewResponse(&pb.InviteUserResponse{
			Success: true,
			Message: fmt.Sprintf("%s did not have league access", targetUser.Username),
		}), nil
	}

	return connect.NewResponse(&pb.InviteUserResponse{
		Success: true,
		Message: fmt.Sprintf("%s's league access has been revoked", targetUser.Username),
	}), nil
}

func (ls *LeagueService) GetPlayerLeagueHistory(
	ctx context.Context,
	req *connect.Request[pb.PlayerHistoryRequest],
) (*connect.Response[pb.PlayerHistoryResponse], error) {
	// Resolve user UUID to internal ID
	if req.Msg.UserId == "" {
		return nil, apiserver.InvalidArg("user_id is required")
	}
	u, err := ls.userStore.GetByUUID(ctx, req.Msg.UserId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid user_id")
	}

	// Parse optional league_id filter
	leagueID := uuid.Nil
	if req.Msg.LeagueId != "" {
		leagueID, err = uuid.Parse(req.Msg.LeagueId)
		if err != nil {
			return nil, apiserver.InvalidArg("invalid league_id")
		}
	}

	// Query season history
	rows, err := ls.store.GetPlayerSeasonHistory(ctx, models.GetPlayerSeasonHistoryParams{
		UserID:   int32(u.ID),
		LeagueID: leagueID,
	})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get player season history: %w", err))
	}

	// Cache league names to avoid repeated lookups
	leagueNames := make(map[uuid.UUID]string)

	seasons := make([]*pb.SeasonSummary, 0, len(rows))
	for _, row := range rows {
		// Look up league name (cached)
		leagueName, ok := leagueNames[row.LeagueID]
		if !ok {
			lg, err := ls.store.GetLeagueByUUID(ctx, row.LeagueID)
			if err != nil {
				log.Warn().Err(err).Str("leagueID", row.LeagueID.String()).Msg("failed to get league name")
				leagueName = "Unknown"
			} else {
				leagueName = lg.Name
			}
			leagueNames[row.LeagueID] = leagueName
		}

		// Look up division number
		divisionNumber := int32(0)
		var divUUID uuid.UUID
		if row.DivisionID.Valid {
			divUUID, err = uuid.FromBytes(row.DivisionID.Bytes[:])
			if err == nil {
				div, err := ls.store.GetDivision(ctx, divUUID)
				if err == nil {
					divisionNumber = div.DivisionNumber
				}
			}
		}

		// Get standings for this division + user if division is assigned
		var standing *ipc.LeaguePlayerStanding
		if row.DivisionID.Valid && divUUID != uuid.Nil {
			st, err := ls.store.GetPlayerStanding(ctx, models.GetPlayerStandingParams{
				DivisionID: divUUID,
				UserID:     int32(u.ID),
			})
			if err == nil {
				resultValue := ipc.StandingResult_RESULT_NONE
				if st.Result.Valid {
					resultValue = ipc.StandingResult(st.Result.Int32)
				}
				avgMistakeIndex := float64(0)
				if st.GamesAnalyzed.Valid && st.GamesAnalyzed.Int32 > 0 && st.TotalMistakeIndex.Valid {
					avgMistakeIndex = st.TotalMistakeIndex.Float64 / float64(st.GamesAnalyzed.Int32)
				}
				standing = &ipc.LeaguePlayerStanding{
					UserId:                   req.Msg.UserId,
					Username:                 u.Username,
					Rank:                     st.Rank.Int32,
					Wins:                     st.Wins.Int32,
					Losses:                   st.Losses.Int32,
					Draws:                    st.Draws.Int32,
					Spread:                   st.Spread.Int32,
					GamesPlayed:              st.GamesPlayed.Int32,
					GamesRemaining:           st.GamesRemaining.Int32,
					Result:                   resultValue,
					TotalScore:               st.TotalScore.Int32,
					TotalOpponentScore:       st.TotalOpponentScore.Int32,
					TotalBingos:              st.TotalBingos.Int32,
					TotalOpponentBingos:      st.TotalOpponentBingos.Int32,
					TotalTurns:               st.TotalTurns.Int32,
					HighTurn:                 st.HighTurn.Int32,
					HighGame:                 st.HighGame.Int32,
					Timeouts:                 st.Timeouts.Int32,
					BlanksPlayed:             st.BlanksPlayed.Int32,
					TotalTilesPlayed:         st.TotalTilesPlayed.Int32,
					TotalOpponentTilesPlayed: st.TotalOpponentTilesPlayed.Int32,
					AvgMistakeIndex:          avgMistakeIndex,
					GamesAnalyzed:            st.GamesAnalyzed.Int32,
				}
			}
		}

		seasons = append(seasons, &pb.SeasonSummary{
			SeasonId:       row.SeasonID.String(),
			SeasonNumber:   row.SeasonNumber,
			LeagueName:     leagueName,
			DivisionNumber: divisionNumber,
			Standing:       standing,
		})
	}

	return connect.NewResponse(&pb.PlayerHistoryResponse{
		Seasons: seasons,
	}), nil
}

func (ls *LeagueService) GetPlayerSeasonGames(
	ctx context.Context,
	req *connect.Request[pb.GetPlayerSeasonGamesRequest],
) (*connect.Response[pb.GetPlayerSeasonGamesResponse], error) {
	// Parse season ID
	seasonID, err := uuid.Parse(req.Msg.SeasonId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid season_id")
	}

	// User ID is required
	userID := req.Msg.UserId
	if userID == "" {
		return nil, apiserver.InvalidArg("user_id is required")
	}

	// Query finished games from game_players table (fast)
	finishedGameRows, err := ls.queries.GetPlayerSeasonGames(ctx, models.GetPlayerSeasonGamesParams{
		SeasonID: pgtype.UUID{Bytes: seasonID, Valid: true},
		UserUuid: userID,
	})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get player season games: %w", err))
	}

	// Query in-progress games from games table (fast, indexed)
	inProgressGameRows, err := ls.queries.GetPlayerSeasonInProgressGames(ctx, models.GetPlayerSeasonInProgressGamesParams{
		SeasonID: pgtype.UUID{Bytes: seasonID, Valid: true},
		UserUuid: userID,
	})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get player in-progress games: %w", err))
	}

	// Convert finished games to proto
	allGames := make([]*pb.PlayerSeasonGame, 0, len(finishedGameRows)+len(inProgressGameRows))
	for _, row := range finishedGameRows {
		// Determine result from the won field and game_end_reason
		result := "in_progress"
		playerScore := int32(0)
		opponentScore := int32(0)

		if row.GameEndReason != 0 { // Game is finished
			playerScore = row.PlayerScore
			opponentScore = row.OpponentScore

			if row.Won.Valid {
				if row.Won.Bool {
					result = "win"
				} else {
					result = "loss"
				}
			} else {
				result = "draw"
			}
		}

		game := &pb.PlayerSeasonGame{
			GameId:           row.GameUuid,
			OpponentUserId:   row.OpponentUuid,
			OpponentUsername: row.OpponentUsername,
			PlayerScore:      playerScore,
			OpponentScore:    opponentScore,
			Result:           result,
			GameDate:         timestamppb.New(row.UpdatedAt.Time),
			Round:            0,
			GameEndReason:    ipc.GameEndReason(row.GameEndReason),
		}
		// Populated only for games with completed BestBot analysis; left unset
		// (not 0) otherwise, so the client can distinguish "not yet analyzed"
		// from a genuine perfect game.
		if row.HasMistakeIndex {
			mi := row.PlayerMistakeIndex
			game.MistakeIndex = &mi
		}
		if row.HasOpponentMistakeIndex {
			omi := row.OpponentMistakeIndex
			game.OpponentMistakeIndex = &omi
		}
		allGames = append(allGames, game)
	}

	// Convert in-progress games to proto
	for _, row := range inProgressGameRows {
		// Determine opponent and player index based on which player the user is
		opponentUuid := row.Player1Uuid
		opponentUsername := row.Player1Username
		userIsPlayer0 := true
		if row.Player1Uuid == userID {
			opponentUuid = row.Player0Uuid
			opponentUsername = row.Player0Username
			userIsPlayer0 = false
		}

		// The running scores and tiles, from the ongoing row.
		scores := [2]int32{row.Score0, row.Score1}
		tilesPlayed := [2]int32{int32(row.TilesPlayed0), int32(row.TilesPlayed1)}
		tilesUnplayed := int32(row.TilesUnplayed)
		var playerScore, opponentScore int32
		userIsOnTurn := false
		if userIsPlayer0 {
			playerScore = scores[0]
			opponentScore = scores[1]
			userIsOnTurn = row.PlayerOnTurn.Valid && row.PlayerOnTurn.Int16 == 0
		} else {
			playerScore = scores[1]
			opponentScore = scores[0]
			userIsOnTurn = row.PlayerOnTurn.Valid && row.PlayerOnTurn.Int16 == 1
		}

		result := "in_progress"
		if userIsOnTurn {
			result = "turn"
		}

		psg := &pb.PlayerSeasonGame{
			GameId:           row.GameUuid.String,
			OpponentUserId:   opponentUuid,
			OpponentUsername: opponentUsername,
			PlayerScore:      playerScore,
			OpponentScore:    opponentScore,
			Result:           result,
			GameDate:         timestamppb.New(row.UpdatedAt.Time),
			Round:            0,
			GameEndReason:    ipc.GameEndReason_NONE,
		}

		// Populate the live clock anchor so clients can tick the on-turn
		// player's deadline.
		psg.LastUpdate = timestamppb.New(time.UnixMilli(row.Timers.TimeOfLastUpdate))
		if row.GameRequest.GameRequest != nil {
			psg.IncrementSecs = row.GameRequest.GameRequest.IncrementSeconds
		}
		if row.PlayerOnTurn.Valid {
			onTurn := int(row.PlayerOnTurn.Int16)
			if onTurn >= 0 && onTurn < len(row.Timers.TimeBank) {
				psg.OnTurnTimeBankMs = row.Timers.TimeBank[onTurn]
			}
			if userIsPlayer0 {
				psg.PlayerTilesPlayed, psg.OpponentTilesPlayed = tilesPlayed[0], tilesPlayed[1]
			} else {
				psg.PlayerTilesPlayed, psg.OpponentTilesPlayed = tilesPlayed[1], tilesPlayed[0]
			}
			psg.TilesUnplayed = tilesUnplayed
		}

		allGames = append(allGames, psg)
	}

	// Sort by updated time descending (most recent first)
	sort.Slice(allGames, func(i, j int) bool {
		cmp := allGames[j].GameDate.AsTime().Compare(allGames[i].GameDate.AsTime())
		if cmp == 0 {
			// Tiebreak for stability
			cmp = strings.Compare(allGames[i].GameId, allGames[j].GameId)
		}
		return cmp < 0
	})

	return connect.NewResponse(&pb.GetPlayerSeasonGamesResponse{
		Games: allGames,
	}), nil
}

func (ls *LeagueService) GetLeagueRoster(
	ctx context.Context,
	req *connect.Request[pb.LeagueRequest],
) (*connect.Response[pb.LeagueRosterResponse], error) {
	leagueUUID, err := uuid.Parse(req.Msg.LeagueId)
	if err != nil {
		dbLeague, err := ls.store.GetLeagueBySlug(ctx, req.Msg.LeagueId)
		if err != nil {
			return nil, apiserver.InvalidArg(fmt.Sprintf("league not found: %s", req.Msg.LeagueId))
		}
		leagueUUID = dbLeague.Uuid
	}

	rows, err := ls.store.GetLeagueRoster(ctx, leagueUUID)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get league roster: %w", err))
	}

	// Group rows by (season, division) to compute ranks, and by player.
	seasonNumSet := make(map[int32]bool)
	type divKey struct {
		season, division int32
	}
	divGroups := make(map[divKey][]models.GetLeagueRosterRow)
	type playerKey struct {
		uuid, username string
	}
	playerOrder := []playerKey{}
	playerSeasonMap := make(map[playerKey]map[int32]*models.GetLeagueRosterRow)
	for i, row := range rows {
		uid := row.UserUuid
		uname := row.Username
		pk := playerKey{uid, uname}
		seasonNumSet[row.SeasonNumber] = true
		if _, ok := playerSeasonMap[pk]; !ok {
			playerOrder = append(playerOrder, pk)
			playerSeasonMap[pk] = make(map[int32]*models.GetLeagueRosterRow)
		}
		playerSeasonMap[pk][row.SeasonNumber] = &rows[i]
		if row.DivisionNumber > 0 {
			dk := divKey{row.SeasonNumber, row.DivisionNumber}
			divGroups[dk] = append(divGroups[dk], row)
		}
	}

	// Compute rank within each (season, division) group using canonical sort.
	type rankKey struct {
		season   int32
		userUUID string
	}
	ranks := make(map[rankKey]int32)
	for dk, group := range divGroups {
		sort.Slice(group, func(i, j int) bool {
			pi := int(group[i].Wins)*2 + int(group[i].Draws)
			pj := int(group[j].Wins)*2 + int(group[j].Draws)
			if pi != pj {
				return pi > pj
			}
			if group[i].Spread != group[j].Spread {
				return group[i].Spread > group[j].Spread
			}
			return strings.ToLower(group[i].Username) < strings.ToLower(group[j].Username)
		})
		for i, row := range group {
			ranks[rankKey{dk.season, row.UserUuid}] = int32(i + 1)
		}
	}

	seasonNums := make([]int32, 0, len(seasonNumSet))
	for sn := range seasonNumSet {
		seasonNums = append(seasonNums, sn)
	}
	sort.Slice(seasonNums, func(i, j int) bool { return seasonNums[i] < seasonNums[j] })

	players := make([]*pb.LeagueRosterPlayer, len(playerOrder))
	for i, pk := range playerOrder {
		seasons := make([]*pb.LeagueRosterSeason, 0, len(playerSeasonMap[pk]))
		for _, sn := range seasonNums {
			row, ok := playerSeasonMap[pk][sn]
			if !ok {
				continue
			}
			seasons = append(seasons, &pb.LeagueRosterSeason{
				SeasonNumber:   row.SeasonNumber,
				DivisionNumber: row.DivisionNumber,
				Rank:           ranks[rankKey{sn, pk.uuid}],
				Wins:           row.Wins,
				Losses:         row.Losses,
				Draws:          row.Draws,
				Spread:         row.Spread,
				Result:         ipc.StandingResult(row.Result),
				Timeouts:       proto.Int32(row.Timeouts),
			})
		}
		players[i] = &pb.LeagueRosterPlayer{
			UserId:   pk.uuid,
			Username: pk.username,
			Seasons:  seasons,
		}
	}

	return connect.NewResponse(&pb.LeagueRosterResponse{
		Players:       players,
		SeasonNumbers: seasonNums,
	}), nil
}

func (ls *LeagueService) GetPlayerLeagueH2H(
	ctx context.Context,
	req *connect.Request[pb.GetPlayerLeagueH2HRequest],
) (*connect.Response[pb.GetPlayerLeagueH2HResponse], error) {
	userID := req.Msg.UserId
	if userID == "" {
		return nil, apiserver.InvalidArg("user_id is required")
	}

	// Resolve league UUID from slug or UUID
	leagueUUID, err := uuid.Parse(req.Msg.LeagueId)
	if err != nil {
		dbLeague, err := ls.store.GetLeagueBySlug(ctx, req.Msg.LeagueId)
		if err != nil {
			return nil, apiserver.InvalidArg(fmt.Sprintf("league not found: %s", req.Msg.LeagueId))
		}
		leagueUUID = dbLeague.Uuid
	}

	rows, err := ls.store.GetPlayerLeagueH2H(ctx, models.GetPlayerLeagueH2HParams{
		UserUuid: userID,
		LeagueID: leagueUUID,
	})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get h2h records: %w", err))
	}

	// Fetch per-season game details
	perSeasonRows, err := ls.store.GetPlayerLeagueH2HPerSeason(ctx, models.GetPlayerLeagueH2HPerSeasonParams{
		UserUuid: userID,
		LeagueID: leagueUUID,
	})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get per-season h2h: %w", err))
	}

	// Build map of opponent UUID -> []*H2HSeasonGame
	seasonGamesMap := make(map[string][]*pb.H2HSeasonGame)
	for _, row := range perSeasonRows {
		oppUUID := row.OpponentUuid
		game := &pb.H2HSeasonGame{
			SeasonNumber:  row.SeasonNumber,
			Won:           row.Won.Bool,
			Draw:          !row.Won.Valid,
			PlayerScore:   row.PlayerScore,
			OpponentScore: row.OpponentScore,
			GameEndReason: int32(row.GameEndReason),
		}
		seasonGamesMap[oppUUID] = append(seasonGamesMap[oppUUID], game)
	}

	records := make([]*pb.H2HRecord, len(rows))
	for i, row := range rows {
		records[i] = &pb.H2HRecord{
			OpponentUserId:   row.OpponentUuid,
			OpponentUsername: row.OpponentUsername,
			Wins:             row.Wins,
			Losses:           row.Losses,
			Draws:            row.Draws,
			Spread:           row.Spread,
			SeasonGames:      seasonGamesMap[row.OpponentUuid],
		}
	}

	return connect.NewResponse(&pb.GetPlayerLeagueH2HResponse{
		Records: records,
	}), nil
}

func (ls *LeagueService) GetLeagueStatistics(
	ctx context.Context,
	req *connect.Request[pb.LeagueRequest],
) (*connect.Response[pb.LeagueStatisticsResponse], error) {
	return nil, connect.NewError(connect.CodeUnimplemented, fmt.Errorf("GetLeagueStatistics not yet implemented"))
}

func (ls *LeagueService) MovePlayerToDivision(
	ctx context.Context,
	req *connect.Request[pb.MovePlayerToDivisionRequest],
) (*connect.Response[pb.MovePlayerToDivisionResponse], error) {
	// Authenticate - requires can_manage_leagues permission (admin only)
	_, err := apiserver.AuthenticateWithPermission(ctx, ls.userStore, ls.queries, rbac.CanManageLeagues)
	if err != nil {
		return nil, err
	}

	// Validate input
	if req.Msg.UserId == "" {
		return nil, apiserver.InvalidArg("user_id is required")
	}
	if req.Msg.SeasonId == "" {
		return nil, apiserver.InvalidArg("season_id is required")
	}
	if req.Msg.FromDivisionId == "" {
		return nil, apiserver.InvalidArg("from_division_id is required")
	}
	if req.Msg.ToDivisionId == "" {
		return nil, apiserver.InvalidArg("to_division_id is required")
	}

	// Parse UUIDs
	seasonID, err := uuid.Parse(req.Msg.SeasonId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid season_id")
	}
	fromDivID, err := uuid.Parse(req.Msg.FromDivisionId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid from_division_id")
	}
	toDivID, err := uuid.Parse(req.Msg.ToDivisionId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid to_division_id")
	}

	// Get the season to check status
	season, err := ls.store.GetSeason(ctx, seasonID)
	if err != nil {
		return nil, apiserver.InvalidArg(fmt.Sprintf("season not found: %s", req.Msg.SeasonId))
	}

	// Only allow moving players when season is SCHEDULED
	if season.Status != int32(ipc.SeasonStatus_SEASON_SCHEDULED) {
		return nil, apiserver.InvalidArg(fmt.Sprintf("can only move players when season is SCHEDULED (current status: %s)", ipc.SeasonStatus(season.Status).String()))
	}

	// Use the ManualDivisionManager to move the player
	mdm := NewManualDivisionManager(ls.stores)
	result, err := mdm.MovePlayer(ctx, req.Msg.UserId, season.LeagueID, seasonID, fromDivID, toDivID)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to move player: %w", err))
	}

	log.Info().
		Str("userID", result.UserID).
		Str("seasonID", seasonID.String()).
		Str("fromDivisionID", result.PreviousDivisionID.String()).
		Str("toDivisionID", result.NewDivisionID.String()).
		Msg("player-moved-to-division")

	return connect.NewResponse(&pb.MovePlayerToDivisionResponse{
		Success: true,
		Message: fmt.Sprintf("Player successfully moved to new division"),
	}), nil
}

func (ls *LeagueService) CreateDivision(
	ctx context.Context,
	req *connect.Request[pb.CreateDivisionRequest],
) (*connect.Response[pb.CreateDivisionResponse], error) {
	// Authenticate - requires can_manage_leagues permission (admin only)
	_, err := apiserver.AuthenticateWithPermission(ctx, ls.userStore, ls.queries, rbac.CanManageLeagues)
	if err != nil {
		return nil, err
	}

	// Validate input
	if req.Msg.SeasonId == "" {
		return nil, apiserver.InvalidArg("season_id is required")
	}
	if req.Msg.DivisionNumber < 1 {
		return nil, apiserver.InvalidArg("division_number must be >= 1")
	}

	// Parse UUIDs
	seasonID, err := uuid.Parse(req.Msg.SeasonId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid season_id")
	}

	// Get the season to check status
	season, err := ls.store.GetSeason(ctx, seasonID)
	if err != nil {
		return nil, apiserver.InvalidArg(fmt.Sprintf("season not found: %s", req.Msg.SeasonId))
	}

	// Only allow creating divisions when season is SCHEDULED, same guard as MovePlayerToDivision/DeleteDivision.
	if season.Status != int32(ipc.SeasonStatus_SEASON_SCHEDULED) {
		return nil, apiserver.InvalidArg(fmt.Sprintf("can only create divisions when season is SCHEDULED (current status: %s)", ipc.SeasonStatus(season.Status).String()))
	}

	// Use the ManualDivisionManager to create the division
	mdm := NewManualDivisionManager(ls.stores)
	div, err := mdm.CreateDivision(ctx, seasonID, req.Msg.DivisionNumber, req.Msg.DivisionName)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to create division: %w", err))
	}

	log.Info().
		Str("seasonID", seasonID.String()).
		Str("divisionID", div.Uuid.String()).
		Int32("divisionNumber", div.DivisionNumber).
		Msg("division-created")

	return connect.NewResponse(&pb.CreateDivisionResponse{
		Success:    true,
		Message:    "Division created",
		DivisionId: div.Uuid.String(),
	}), nil
}

func (ls *LeagueService) DeleteDivision(
	ctx context.Context,
	req *connect.Request[pb.DeleteDivisionRequest],
) (*connect.Response[pb.DeleteDivisionResponse], error) {
	// Authenticate - requires can_manage_leagues permission (admin only)
	_, err := apiserver.AuthenticateWithPermission(ctx, ls.userStore, ls.queries, rbac.CanManageLeagues)
	if err != nil {
		return nil, err
	}

	// Validate input
	if req.Msg.SeasonId == "" {
		return nil, apiserver.InvalidArg("season_id is required")
	}
	if req.Msg.DivisionId == "" {
		return nil, apiserver.InvalidArg("division_id is required")
	}

	// Parse UUIDs
	seasonID, err := uuid.Parse(req.Msg.SeasonId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid season_id")
	}
	divisionID, err := uuid.Parse(req.Msg.DivisionId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid division_id")
	}

	// Get the season to check status
	season, err := ls.store.GetSeason(ctx, seasonID)
	if err != nil {
		return nil, apiserver.InvalidArg(fmt.Sprintf("season not found: %s", req.Msg.SeasonId))
	}

	// Only allow deleting divisions when season is SCHEDULED, same guard as MovePlayerToDivision.
	if season.Status != int32(ipc.SeasonStatus_SEASON_SCHEDULED) {
		return nil, apiserver.InvalidArg(fmt.Sprintf("can only delete divisions when season is SCHEDULED (current status: %s)", ipc.SeasonStatus(season.Status).String()))
	}

	// Use the ManualDivisionManager to delete the division
	mdm := NewManualDivisionManager(ls.stores)
	result, err := mdm.DeleteEmptyDivision(ctx, seasonID, divisionID)
	if err != nil {
		if errors.Is(err, ErrDivisionNotEmpty) {
			return nil, apiserver.InvalidArg(err.Error())
		}
		return nil, apiserver.InternalErr(fmt.Errorf("failed to delete division: %w", err))
	}

	log.Info().
		Str("seasonID", seasonID.String()).
		Str("divisionID", divisionID.String()).
		Int("divisionsRenumbered", result.DivisionsRenumbered).
		Msg("division-deleted")

	return connect.NewResponse(&pb.DeleteDivisionResponse{
		Success:             true,
		Message:             "Division deleted",
		DivisionsRenumbered: int32(result.DivisionsRenumbered),
	}), nil
}

func (ls *LeagueService) GetSeasonZeroMoveGames(
	ctx context.Context,
	req *connect.Request[pb.SeasonRequest],
) (*connect.Response[pb.SeasonZeroMoveGamesResponse], error) {
	// Authenticate - requires can_manage_leagues or can_invite_to_leagues permission
	if err := ls.authenticateLeaguePromoterOrAdmin(ctx); err != nil {
		return nil, err
	}

	// Parse season ID
	seasonID, err := uuid.Parse(req.Msg.SeasonId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid season_id")
	}

	// Query games with zero moves
	gameRows, err := ls.queries.GetSeasonZeroMoveGames(ctx, pgtype.UUID{Bytes: seasonID, Valid: true})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get zero-move games: %w", err))
	}

	// Convert to proto
	games := make([]*pb.ZeroMoveGame, 0, len(gameRows))
	for _, row := range gameRows {
		games = append(games, &pb.ZeroMoveGame{
			GameId:          row.GameUuid.String,
			CreatedAt:       timestamppb.New(row.CreatedAt.Time),
			Player0Id:       row.Player0Uuid,
			Player0Username: row.Player0Username,
			Player1Id:       row.Player1Uuid,
			Player1Username: row.Player1Username,
			DivisionId:      row.DivisionID.String(),
		})
	}

	return connect.NewResponse(&pb.SeasonZeroMoveGamesResponse{
		Games: games,
	}), nil
}

func (ls *LeagueService) GetSeasonPlayersWithUnstartedGames(
	ctx context.Context,
	req *connect.Request[pb.SeasonRequest],
) (*connect.Response[pb.SeasonPlayersWithUnstartedGamesResponse], error) {
	// Authenticate - requires can_manage_leagues or can_invite_to_leagues permission
	if err := ls.authenticateLeaguePromoterOrAdmin(ctx); err != nil {
		return nil, err
	}

	// Parse season ID
	seasonID, err := uuid.Parse(req.Msg.SeasonId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid season_id")
	}

	// Query players with unstarted games
	playerRows, err := ls.queries.GetSeasonPlayersWithUnstartedGames(ctx, pgtype.UUID{Bytes: seasonID, Valid: true})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get players with unstarted games: %w", err))
	}

	// Convert to proto
	players := make([]*pb.PlayerWithUnstartedGames, 0, len(playerRows))
	for _, row := range playerRows {
		players = append(players, &pb.PlayerWithUnstartedGames{
			UserId:             row.UserUuid,
			Username:           row.Username,
			UnstartedGameCount: int32(row.UnstartedGameCount),
		})
	}

	return connect.NewResponse(&pb.SeasonPlayersWithUnstartedGamesResponse{
		Players: players,
	}), nil
}

func (ls *LeagueService) AddSeasonTimeBank(
	ctx context.Context,
	req *connect.Request[pb.AddSeasonTimeBankRequest],
) (*connect.Response[pb.AddSeasonTimeBankResponse], error) {
	// Authenticate - requires can_manage_leagues permission (admin or league manager)
	_, err := apiserver.AuthenticateWithPermission(ctx, ls.userStore, ls.queries, rbac.CanManageLeagues)
	if err != nil {
		return nil, err
	}

	// Validate input
	if req.Msg.SeasonId == "" {
		return nil, apiserver.InvalidArg("season_id is required")
	}
	if req.Msg.AdditionalMinutes <= 0 {
		return nil, apiserver.InvalidArg("additional_minutes must be positive")
	}

	// Parse season ID
	seasonID, err := uuid.Parse(req.Msg.SeasonId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid season_id")
	}

	// Verify season exists
	_, err = ls.store.GetSeason(ctx, seasonID)
	if err != nil {
		return nil, apiserver.InvalidArg(fmt.Sprintf("season not found: %s", req.Msg.SeasonId))
	}

	// Convert minutes to milliseconds
	additionalMs := int64(req.Msg.AdditionalMinutes) * 60 * 1000

	// Whose games, and whose clocks in them; 0 is everyone's.
	var gamesOf, onlyPlayer int32
	scope := req.Msg.Scope
	switch scope {
	case pb.TimeBankScope_TIMEBANK_SCOPE_ALL_PLAYERS:
	case pb.TimeBankScope_TIMEBANK_SCOPE_SINGLE_PLAYER, pb.TimeBankScope_TIMEBANK_SCOPE_PLAYER_AND_OPPONENT:
		if req.Msg.UserId == "" {
			return nil, apiserver.InvalidArg("user_id is required for SINGLE_PLAYER or PLAYER_AND_OPPONENT scope")
		}
		targetUser, err := ls.userStore.GetByUUID(ctx, req.Msg.UserId)
		if err != nil {
			return nil, apiserver.InvalidArg(fmt.Sprintf("user not found: %s", req.Msg.UserId))
		}
		gamesOf = int32(targetUser.ID)
		if scope == pb.TimeBankScope_TIMEBANK_SCOPE_SINGLE_PLAYER {
			onlyPlayer = gamesOf
		}
	default:
		return nil, apiserver.InvalidArg(fmt.Sprintf("unknown scope: %v", scope))
	}

	gameIDs, err := ls.queries.ListTimeBankGames(ctx, models.ListTimeBankGamesParams{
		SeasonID: pgtype.UUID{Bytes: seasonID, Valid: true},
		PlayerID: gamesOf,
	})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to list games to add time bank to: %w", err))
	}

	// Asking again would add the time twice, so don't stop halfway because the
	// caller went away.
	addCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), addTimeBankTimeout)
	defer cancel()
	gamesUpdated, failed := ls.addTimeBank(addCtx, gameIDs, onlyPlayer, additionalMs)

	log.Info().
		Str("seasonID", seasonID.String()).
		Str("scope", scope.String()).
		Str("userID", req.Msg.UserId).
		Int32("additionalMinutes", req.Msg.AdditionalMinutes).
		Int("gamesUpdated", gamesUpdated).
		Strs("failed", failed).
		Msg("time-bank-added")

	message := fmt.Sprintf("Added %d minutes to time bank for %d games", req.Msg.AdditionalMinutes, gamesUpdated)
	if len(failed) > 0 {
		message += fmt.Sprintf("; %d games failed and got no time (asking again would add it twice to the others): %s",
			len(failed), strings.Join(failed, ", "))
	}
	return connect.NewResponse(&pb.AddSeasonTimeBankResponse{
		Success:      len(failed) == 0,
		GamesUpdated: int32(gamesUpdated),
		Message:      message,
	}), nil
}

const (
	// addTimeBankTimeout leaves time to answer before CloudFront gives up on
	// the request (OriginReadTimeout, 30 seconds): a manager who saw no answer
	// might ask again, and add the time twice.
	addTimeBankTimeout = 25 * time.Second
	// A game in use is passed over after the first wait, and tried once more
	// after the others, for the second.
	addTimeBankFirstWait  = 500 * time.Millisecond
	addTimeBankSecondWait = 3 * time.Second
)

// addTimeBank adds time to both players' time banks in each game, or only to
// onlyPlayer's if that isn't 0. Each game is locked for it, as for a move: a
// move saves the clocks it loaded, and would undo time added in between. It
// returns how many games got the time, and which failed; a game that ended
// meanwhile is neither.
func (ls *LeagueService) addTimeBank(ctx context.Context, gameIDs []string, onlyPlayer int32,
	additionalMs int64) (int, []string) {

	updated := 0
	var failed []string
	// add adds the time to each game, and returns those that were in use. An
	// update that fails isn't tried again: it may have been saved.
	add := func(ids []string, wait time.Duration) (busy []string) {
		for _, id := range ids {
			lockCtx, cancel := context.WithTimeout(ctx, wait)
			lock, err := ls.stores.GameStore.LockGame(lockCtx, id)
			cancel()
			if err != nil {
				log.Warn().Err(err).Str("gameID", id).Msg("add-time-bank-lock-failed")
				busy = append(busy, id)
				continue
			}
			n, err := ls.queries.AddTimeBank(ctx, models.AddTimeBankParams{
				GameUuid:     id,
				OnlyPlayerID: onlyPlayer,
				AdditionalMs: additionalMs,
			})
			lock.Unlock(ctx)
			if err != nil {
				log.Err(err).Str("gameID", id).Msg("add-time-bank-failed")
				failed = append(failed, id)
				continue
			}
			updated += int(n)
		}
		return busy
	}
	busy := add(add(gameIDs, addTimeBankFirstWait), addTimeBankSecondWait)
	return updated, append(failed, busy...)
}

// CancelPlayerResults penalizes a cheater's games in a season:
// - Ongoing games are force-forfeited (cheater loses)
// - Completed games have the cheater's score lowered to at least 100 pts below the opponent's score
// - Standings are fully recalculated
func (ls *LeagueService) CancelPlayerResults(
	ctx context.Context,
	req *connect.Request[pb.CancelPlayerResultsRequest],
) (*connect.Response[pb.CancelPlayerResultsResponse], error) {
	// Authenticate - requires can_manage_leagues
	_, err := apiserver.AuthenticateWithPermission(ctx, ls.userStore, ls.queries, rbac.CanManageLeagues)
	if err != nil {
		return nil, err
	}

	// Parse season ID
	seasonID, err := uuid.Parse(req.Msg.SeasonId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid season_id")
	}

	// Get the season and validate its status
	season, err := ls.store.GetSeason(ctx, seasonID)
	if err != nil {
		return nil, apiserver.InvalidArg(fmt.Sprintf("season not found: %s", req.Msg.SeasonId))
	}
	if season.Status != int32(ipc.SeasonStatus_SEASON_ACTIVE) && season.Status != int32(ipc.SeasonStatus_SEASON_COMPLETED) {
		return nil, apiserver.InvalidArg("can only cancel results for an ACTIVE or COMPLETED season")
	}

	// Look up the cheater user by UUID to get their database ID
	cheaterUser, err := ls.userStore.GetByUUID(ctx, req.Msg.UserId)
	if err != nil {
		return nil, apiserver.InvalidArg(fmt.Sprintf("user not found: %s", req.Msg.UserId))
	}
	cheaterDBID := int32(cheaterUser.ID)

	// Step 1: Force-forfeit any ongoing games where the cheater is a player
	ongoingGames, err := ls.queries.GetPlayerUnfinishedSeasonGames(ctx, models.GetPlayerUnfinishedSeasonGamesParams{
		SeasonID: pgtype.UUID{Bytes: seasonID, Valid: true},
		PlayerID: cheaterDBID,
	})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get unfinished games: %w", err))
	}

	gamesForfeited := int32(0)
	for _, gameRow := range ongoingGames {
		// Determine which player index is the cheater
		loserIdx := 0
		if gameRow.Player1ID == cheaterDBID {
			loserIdx = 1
		}

		if err := gameplay.ForfeitGame(ctx, gameRow.GameID, loserIdx, ls.stores); err != nil {
			return nil, apiserver.InternalErr(fmt.Errorf("failed to forfeit game %s: %w", gameRow.GameID, err))
		}
		gamesForfeited++
	}

	// Step 2: Penalize scores for all completed games
	// Lowers cheater's score to (opponent_score - 100) for games where cheater didn't already lose by >= 100
	gamesPenalized, err := ls.queries.PenalizePlayerSeasonGames(ctx, models.PenalizePlayerSeasonGamesParams{
		CheaterID: pgtype.Int4{Int32: cheaterDBID, Valid: true},
		SeasonID:  pgtype.UUID{Bytes: seasonID, Valid: true},
	})
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to penalize player games: %w", err))
	}

	// Step 3: Recalculate standings from updated game_players data. The stats
	// from the games' moves stay as they are.
	standingsMgr := NewStandingsManager(ls.stores.LeagueStore)
	if err := standingsMgr.RecalculateAndSaveStandings(ctx, seasonID); err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to recalculate standings: %w", err))
	}

	// Step 4: Rebuild mistake index from the stored analysis results, so the
	// cancelled games' analyses stop counting.
	if err := standingsMgr.RecalculateSeasonMistakeIndex(ctx, seasonID); err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to recalculate mistake index: %w", err))
	}

	log.Info().
		Str("seasonID", seasonID.String()).
		Str("cheaterID", req.Msg.UserId).
		Int32("gamesForfeited", gamesForfeited).
		Int64("gamesPenalized", gamesPenalized).
		Msg("player-results-cancelled")

	return connect.NewResponse(&pb.CancelPlayerResultsResponse{
		Success:        true,
		GamesForfeited: gamesForfeited,
		GamesPenalized: int32(gamesPenalized),
		Message: fmt.Sprintf(
			"Cancelled results: %d ongoing games forfeited, %d completed games penalized",
			gamesForfeited, gamesPenalized,
		),
	}), nil
}
