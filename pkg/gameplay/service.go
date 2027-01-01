package gameplay

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/rs/zerolog/log"

	"github.com/domino14/macondo/gcgio"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/auth/rbac"
	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/entity"
	entityutils "github.com/woogles-io/liwords/pkg/entity/utilities"
	"github.com/woogles-io/liwords/pkg/mod"
	"github.com/woogles-io/liwords/pkg/omgwords/stores"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/pkg/user"
	"github.com/woogles-io/liwords/pkg/utilities"
	pb "github.com/woogles-io/liwords/rpc/api/proto/game_service"
	ipc "github.com/woogles-io/liwords/rpc/api/proto/ipc"
	ms "github.com/woogles-io/liwords/rpc/api/proto/mod_service"
)

// GameService is a service that contains functions relevant to a game's
// metadata, stats, etc. All real-time functionality is handled in
// gameplay/game.go and related files.
type GameService struct {
	userStore user.Store
	gameStore GameStore
	cfg       *config.Config
	// New stores. These will replace the game store eventually.
	gameDocumentStore *stores.GameDocumentStore
	queries           *models.Queries
}

// NewGameService creates a GameService
func NewGameService(u user.Store, gs GameStore, gds *stores.GameDocumentStore,
	cfg *config.Config, q *models.Queries) *GameService {
	return &GameService{u, gs, cfg, gds, q}
}

// GetMetadata gets metadata for the given game.
func (gs *GameService) GetMetadata(ctx context.Context, req *connect.Request[pb.GameInfoRequest],
) (*connect.Response[ipc.GameInfoResponse], error) {
	log.Debug().Str("id", req.Msg.GameId).Msg("get-metadata-svc")
	gir, err := gs.gameStore.GetMetadata(ctx, req.Msg.GameId)
	if err != nil {
		return nil, err
	}
	// Censors the response in-place
	if gir.Type == ipc.GameType_NATIVE {
		censorGameInfoResponse(ctx, gs.userStore, gir)
	}
	return connect.NewResponse(gir), nil
}

// GetRematchStreak gets the games of the given rematch streak.
func (gs *GameService) GetRematchStreak(ctx context.Context, req *connect.Request[pb.RematchStreakRequest],
) (*connect.Response[pb.StreakInfoResponse], error) {
	resp, err := gs.gameStore.GetRematchStreak(ctx, req.Msg.OriginalRequestId)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	// Censors the response in-place
	censorStreakInfoResponse(ctx, gs.userStore, resp)
	return connect.NewResponse(resp), nil
}

//	GetRecentGames gets the numGames most recent games of the player
//
// offset by offset.
func (gs *GameService) GetRecentGames(ctx context.Context, req *connect.Request[pb.RecentGamesRequest],
) (*connect.Response[ipc.GameInfoResponses], error) {
	var resp *ipc.GameInfoResponses
	var err error
	if req.Msg.BeforeGameId != "" || req.Msg.Before != 0 || req.Msg.AfterGameId != "" || req.Msg.After != 0 {
		page := entity.RecentGamesPage{
			BeforeGameID: req.Msg.BeforeGameId,
			Before:       time.UnixMilli(req.Msg.Before),
			AfterGameID:  req.Msg.AfterGameId,
		}
		if req.Msg.After != 0 {
			page.After = time.UnixMilli(req.Msg.After)
		}
		resp, err = gs.gameStore.GetRecentGamesPage(ctx, req.Msg.Username, int(req.Msg.NumGames), page)
	} else {
		resp, err = gs.gameStore.GetRecentGames(ctx, req.Msg.Username, int(req.Msg.NumGames), int(req.Msg.Offset))
	}
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	user, err := gs.userStore.Get(ctx, req.Msg.Username)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	if mod.IsCensorable(ctx, gs.userStore, user.UUID) {
		// This view requires authentication.
		sess, err := apiserver.GetSession(ctx)
		if err != nil {
			return nil, err
		}

		viewer, err := gs.userStore.Get(ctx, sess.Username)
		if err != nil {
			log.Err(err).Msg("getting-user")
			return nil, apiserver.InternalErr(err)
		}

		privilegedViewer, err := gs.queries.HasPermission(ctx, models.HasPermissionParams{
			UserID:     int32(viewer.ID),
			Permission: string(rbac.CanModerateUsers),
		})

		if !privilegedViewer {
			return connect.NewResponse(&ipc.GameInfoResponses{}), nil
		}
	}

	// Extract unique player UUIDs from all games for batch fetching actions
	uniqueUUIDs := make(map[string]bool)
	for _, gir := range resp.GameInfo {
		if len(gir.Players) >= 2 {
			uniqueUUIDs[gir.Players[0].UserId] = true
			uniqueUUIDs[gir.Players[1].UserId] = true
		}
	}
	userUUIDs := make([]string, 0, len(uniqueUUIDs))
	for uuid := range uniqueUUIDs {
		userUUIDs = append(userUUIDs, uuid)
	}

	// Batch fetch user actions for all unique players
	userActions, err := gs.userStore.GetActionsBatch(ctx, userUUIDs)
	if err != nil {
		log.Err(err).Msg("failed-to-batch-fetch-user-actions")
		// Fall back to empty map to avoid breaking the request
		userActions = make(map[string]map[string]*ms.ModAction)
	}

	// Censors the responses in-place
	censorGameInfoResponses(ctx, gs.userStore, resp, userActions)
	return connect.NewResponse(resp), nil
}

// GetActiveCorrespondenceGames gets all active correspondence games for the
// authenticated user or, for a viewer who can see private user data (the
// admin user lookup), for the user named in the request.
func (gs *GameService) GetActiveCorrespondenceGames(ctx context.Context, req *connect.Request[pb.ActiveCorrespondenceGamesRequest],
) (*connect.Response[ipc.GameInfoResponses], error) {
	// Authenticate the user
	sess, err := apiserver.GetSession(ctx)
	if err != nil {
		return nil, err
	}

	user, err := gs.userStore.Get(ctx, sess.Username)
	if err != nil {
		log.Err(err).Msg("getting-user")
		return nil, apiserver.InternalErr(err)
	}

	target, err := correspondenceGamesUser(ctx, gs.userStore, user, req.Msg.Username, func() (bool, error) {
		return rbac.HasPermission(ctx, gs.queries, user.ID, rbac.CanSeePrivateUserData)
	})
	if err != nil {
		return nil, err
	}

	resp, err := gs.gameStore.ListActiveCorrespondenceForUser(ctx, target.UUID)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}

	// No need to censor: the viewer either plays in these games or may see
	// private user data.
	return connect.NewResponse(resp), nil
}

// correspondenceGamesUser picks whose correspondence games to list: the
// viewer's own when no other username is given, else that user's, if the
// viewer can see private user data.
func correspondenceGamesUser(ctx context.Context, us user.Store, viewer *entity.User,
	username string, canSeePrivateUserData func() (bool, error)) (*entity.User, error) {
	if username == "" || strings.EqualFold(username, viewer.Username) {
		return viewer, nil
	}
	allowed, err := canSeePrivateUserData()
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if !allowed {
		return nil, apiserver.PermissionDenied("you can only list your own correspondence games")
	}
	target, err := us.Get(ctx, username)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	return target, nil
}

// GetRecentCorrespondenceGames gets recently ended correspondence games for a user.
func (gs *GameService) GetRecentCorrespondenceGames(ctx context.Context, req *connect.Request[pb.RecentCorrespondenceGamesRequest],
) (*connect.Response[ipc.GameInfoResponses], error) {
	resp, err := gs.gameStore.GetRecentCorrespondenceGames(ctx, req.Msg.Username, int(req.Msg.NumGames))
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	user, err := gs.userStore.Get(ctx, req.Msg.Username)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	if mod.IsCensorable(ctx, gs.userStore, user.UUID) {
		// This view requires authentication.
		sess, err := apiserver.GetSession(ctx)
		if err != nil {
			return nil, err
		}

		viewer, err := gs.userStore.Get(ctx, sess.Username)
		if err != nil {
			log.Err(err).Msg("getting-user")
			return nil, apiserver.InternalErr(err)
		}

		privilegedViewer, err := gs.queries.HasPermission(ctx, models.HasPermissionParams{
			UserID:     int32(viewer.ID),
			Permission: string(rbac.CanModerateUsers),
		})

		if !privilegedViewer {
			return connect.NewResponse(&ipc.GameInfoResponses{}), nil
		}
	}

	// Extract unique player UUIDs from all games for batch fetching actions
	uniqueUUIDs := make(map[string]bool)
	for _, gir := range resp.GameInfo {
		if len(gir.Players) >= 2 {
			uniqueUUIDs[gir.Players[0].UserId] = true
			uniqueUUIDs[gir.Players[1].UserId] = true
		}
	}
	userUUIDs := make([]string, 0, len(uniqueUUIDs))
	for uuid := range uniqueUUIDs {
		userUUIDs = append(userUUIDs, uuid)
	}

	// Batch fetch user actions for all unique players
	userActions, err := gs.userStore.GetActionsBatch(ctx, userUUIDs)
	if err != nil {
		log.Err(err).Msg("failed-to-batch-fetch-user-actions")
		// Fall back to empty map to avoid breaking the request
		userActions = make(map[string]map[string]*ms.ModAction)
	}

	// Censors the responses in-place
	censorGameInfoResponses(ctx, gs.userStore, resp, userActions)
	return connect.NewResponse(resp), nil
}

// logHistoryLookupFailure records enough about a failed history request to
// tell where it came from -- the app, a stale link, a crawler -- without
// logging the client's address.
func logHistoryLookupFailure(ctx context.Context, method, gameID string, h http.Header, err error) {
	_, sessErr := apiserver.GetSession(ctx)
	log.Warn().Err(err).
		Str("method", method).
		Str("gameID", gameID).
		Int("gameIDLen", len(gameID)).
		Bool("hasSession", sessErr == nil).
		Str("userAgent", h.Get("User-Agent")).
		Str("referer", h.Get("Referer")).
		Msg("history-lookup-failed")
}

// GetGCG downloads a GCG for a full native game, or a partial GCG
// for an annotated game.
func (gs *GameService) GetGCG(ctx context.Context, req *connect.Request[pb.GCGRequest],
) (*connect.Response[pb.GCGResponse], error) {
	hist, err := gs.gameStore.GetHistory(ctx, req.Msg.GameId)
	if err != nil {
		logHistoryLookupFailure(ctx, "GetGCG", req.Msg.GameId, req.Header(), err)
		return nil, apiserver.InvalidArg(err.Error())
	}
	anno := false
	if len(hist.Players) == 0 {
		// No players: annotated game stored in game_documents (empty bytea).
		// See GetGameHistory for why Version==0 is not a reliable discriminator.
		gdoc, err := gs.gameDocumentStore.GetDocument(ctx, req.Msg.GameId)
		if err != nil {
			return nil, err
		}
		hist, err = entityutils.ToGameHistory(gdoc, gs.cfg)
		if err != nil {
			return nil, err
		}
		anno = true
	}

	hist = mod.CensorHistory(ctx, gs.userStore, hist)
	if hist.PlayState != macondopb.PlayState_GAME_OVER && !anno {
		return nil, apiserver.InvalidArg("please wait until the game is over to download GCG")
	}
	sanitizeGCGNicknames(hist)
	gcg, err := gcgio.GameHistoryToGCG(hist, true)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	if anno {
		gcg += currentRacksGCG(hist)
	}
	return connect.NewResponse(&pb.GCGResponse{Gcg: gcg}), nil
}

// currentRacksGCG is the end of a GCG for a game still being annotated: the
// racks entered for the position it's at, as #rack1 and #rack2 lines, which
// the macondo library this uses reads but doesn't write. The live analysis
// for OBS (/analysis-board/obs.html) analyzes the turn from them. They tell
// nothing new: GetGameDocument serves an annotated game's racks to anyone.
//
// It goes by the play state alone: ToGameHistory gives unfinished games
// final scores too.
func currentRacksGCG(hist *macondopb.GameHistory) string {
	if hist.PlayState == macondopb.PlayState_GAME_OVER {
		return ""
	}
	var b strings.Builder
	for i, rack := range hist.LastKnownRacks {
		if rack != "" {
			fmt.Fprintf(&b, "#rack%d %s\n", i+1, rack)
		}
	}
	return b.String()
}

func (gs *GameService) GetGameHistory(ctx context.Context, req *connect.Request[pb.GameHistoryRequest],
) (*connect.Response[pb.GameHistoryResponse], error) {
	hist, err := gs.gameStore.GetHistory(ctx, req.Msg.GameId)
	if err != nil {
		logHistoryLookupFailure(ctx, "GetGameHistory", req.Msg.GameId, req.Header(), err)
		return nil, apiserver.InvalidArg(err.Error())
	}
	if len(hist.Players) == 0 {
		// No players means a blank/empty bytea — this is an annotated game
		// stored in game_documents, not a live game.
		// (Live games always have players in the bytea; Version is NOT a
		// reliable discriminator because macondo never writes Version to the
		// history it serializes — only the S3 archival path sets Version=2.)
		gdoc, err := gs.gameDocumentStore.GetDocument(ctx, req.Msg.GameId)
		if err != nil {
			return nil, err
		}
		hist, err = entityutils.ToGameHistory(gdoc, gs.cfg)
		if err != nil {
			return nil, err
		}
	}
	hist = mod.CensorHistory(ctx, gs.userStore, hist)
	if hist.PlayState != macondopb.PlayState_GAME_OVER {
		return nil, apiserver.InvalidArg("please wait until the game is over to download GCG")
	}
	return connect.NewResponse(&pb.GameHistoryResponse{History: hist}), nil
}

// XXX: GetGameDocument should be moved to omgwords service eventually, once
// we get rid of GameHistory and game entities etc.
func (gs *GameService) GetGameDocument(ctx context.Context, req *connect.Request[pb.GameDocumentRequest],
) (*connect.Response[pb.GameDocumentResponse], error) {
	g, err := gs.gameStore.Get(ctx, req.Msg.GameId)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	if g.History().PlayState != macondopb.PlayState_GAME_OVER {
		return nil, apiserver.InvalidArg("please wait until the game is over to download GCG")
	}
	gdoc, err := entityutils.ToGameDocument(g, gs.cfg)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	return connect.NewResponse(&pb.GameDocumentResponse{Document: gdoc}), nil
}

var nonAlphanumRe = regexp.MustCompile(`[^a-zA-Z0-9]`)

// sanitizeGCGNicknames rewrites player nicknames in-place to contain only
// alphanumeric characters. GCG move-line regexes use \S+ for the nick, so any
// whitespace in a TSH name like "Richards, Nigel" causes a parse failure.
// e.g. "Richards, Nigel" → "RichardsNigel"
func sanitizeGCGNicknames(hist *macondopb.GameHistory) {
	for _, p := range hist.Players {
		p.Nickname = nonAlphanumRe.ReplaceAllString(p.Nickname, "")
	}
}

func censorPlayer(gir *ipc.GameInfoResponse, playerIndex int, censoredUsername string) {
	gir.Players[playerIndex].UserId = censoredUsername
	gir.Players[playerIndex].FullName = censoredUsername
	gir.Players[playerIndex].Nickname = censoredUsername
	gir.Players[playerIndex].CountryCode = ""
	gir.Players[playerIndex].Title = ""
	gir.Players[playerIndex].Rating = ""
}

func censorGameInfoResponse(ctx context.Context, us user.Store, gir *ipc.GameInfoResponse) {
	playerCensored := false
	if mod.IsCensorable(ctx, us, gir.Players[0].UserId) {
		censorPlayer(gir, 0, utilities.CensoredUsername)
		playerCensored = true
	}
	if mod.IsCensorable(ctx, us, gir.Players[1].UserId) {
		censoredUsername := utilities.CensoredUsername
		if playerCensored {
			censoredUsername = utilities.AnotherCensoredUsername
		}
		censorPlayer(gir, 1, censoredUsername)
	}
}

func censorStreakInfoResponse(ctx context.Context, us user.Store, sir *pb.StreakInfoResponse) {
	// This assumes up to two players
	playerCensored := false
	for _, pi := range sir.PlayersInfo {
		if mod.IsCensorable(ctx, us, pi.Uuid) {
			pi.Nickname = utilities.CensoredUsername
			pi.Uuid = utilities.CensoredUsername
			if playerCensored {
				pi.Nickname = utilities.AnotherCensoredUsername
				pi.Uuid = utilities.AnotherCensoredUsername
			}
			playerCensored = true
		}
	}
}

func censorGameInfoResponses(ctx context.Context, us user.Store, girs *ipc.GameInfoResponses, userActions map[string]map[string]*ms.ModAction) {
	knownUsers := make(map[string]bool)

	for _, gir := range girs.GameInfo {
		playerOne := gir.Players[0].UserId
		playerTwo := gir.Players[1].UserId

		_, known := knownUsers[playerOne]
		if !known {
			knownUsers[playerOne] = mod.IsCensorableFromCache(playerOne, userActions)
		}
		if knownUsers[playerOne] {
			censorPlayer(gir, 0, utilities.CensoredUsername)
		}

		_, known = knownUsers[playerTwo]
		if !known {
			knownUsers[playerTwo] = mod.IsCensorableFromCache(playerTwo, userActions)
		}
		if knownUsers[playerTwo] {
			censoredUsername := utilities.CensoredUsername
			if knownUsers[playerOne] {
				censoredUsername = utilities.AnotherCensoredUsername
			}
			censorPlayer(gir, 1, censoredUsername)
		}
	}
}

func (gs *GameService) UnfreezeBot(ctx context.Context, req *connect.Request[pb.UnfreezeBotRequest]) (
	*connect.Response[pb.UnfreezeBotResponse], error) {

	_, err := apiserver.AuthenticateWithPermission(ctx, gs.userStore, gs.queries, rbac.AdminAllAccess)
	if err != nil {
		return nil, err
	}

	var gameIDs []string

	switch req.Msg.Mode {
	case pb.UnfreezeBotMode_UNFREEZE_BOT_MODE_ALL_CORRESPONDENCE:
		rows, err := gs.queries.ListActiveCorrespondenceGamesWithBotOnTurn(ctx)
		if err != nil {
			return nil, apiserver.InternalErr(err)
		}
		gameIDs = make([]string, len(rows))
		for i, row := range rows {
			gameIDs[i] = row.String
		}
		log.Info().Int("count", len(gameIDs)).Msg("found active correspondence games with bot on turn")

	case pb.UnfreezeBotMode_UNFREEZE_BOT_MODE_ALL_REALTIME:
		rows, err := gs.queries.ListActiveRealtimeGamesWithBotOnTurn(ctx)
		if err != nil {
			return nil, apiserver.InternalErr(err)
		}
		gameIDs = make([]string, len(rows))
		for i, row := range rows {
			gameIDs[i] = row.String
		}
		log.Info().Int("count", len(gameIDs)).Msg("found active realtime games with bot on turn")

	case pb.UnfreezeBotMode_UNFREEZE_BOT_MODE_SPECIFIC_GAME:
		if req.Msg.GameId == "" {
			return nil, apiserver.InvalidArg("game_id is required for SPECIFIC_GAME mode")
		}
		gameIDs = []string{req.Msg.GameId}
		log.Info().Str("gameID", req.Msg.GameId).Msg("processing specific game")

	default:
		return nil, apiserver.InvalidArg("invalid mode specified")
	}

	gamesProcessed := int32(0)
	requestsSent := int32(0)
	errors := int32(0)

	for _, gameID := range gameIDs {
		gamesProcessed++

		// Load game
		game, err := gs.gameStore.Get(ctx, gameID)
		if err != nil {
			log.Err(err).Str("gameID", gameID).Msg("failed to load game")
			errors++
			continue
		}

		err = PotentiallySendBotMoveRequest(ctx, gs.userStore, game)
		if err != nil {
			log.Err(err).Str("gameID", gameID).Msg("failed to send bot move request")
			errors++
			continue
		}

		requestsSent++
		log.Info().Str("gameID", gameID).Msg("sent bot request")
	}

	log.Info().
		Int32("games_processed", gamesProcessed).
		Int32("requests_sent", requestsSent).
		Int32("errors", errors).
		Msg("unfreeze bot completed")

	return connect.NewResponse(&pb.UnfreezeBotResponse{
		GamesProcessed: gamesProcessed,
		RequestsSent:   requestsSent,
		Errors:         errors,
	}), nil
}
