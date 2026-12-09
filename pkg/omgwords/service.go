package omgwords

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect"
	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
	"github.com/samber/lo"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	macondoconfig "github.com/domino14/macondo/config"
	"github.com/domino14/macondo/gcgio"
	"github.com/domino14/macondo/gen/api/proto/macondo"
	wglconfig "github.com/domino14/word-golib/config"
	"github.com/domino14/word-golib/tilemapping"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/cwgame"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/entity/utilities"
	"github.com/woogles-io/liwords/pkg/omgwords/stores"
	"github.com/woogles-io/liwords/pkg/user"
	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
	pb "github.com/woogles-io/liwords/rpc/api/proto/omgwords_service"
)

// NatsUserAnnoSubjectPrefix is the NATS subject prefix published whenever a
// user's annotated-game activity changes (new game, events sent, game marked
// done). The OBS user-alias stream subscribes to this subject to know when to
// rebind to a different game.
const NatsUserAnnoSubjectPrefix = "anno.user."

// AnnotatedGameDoneHook is called after an annotated game's annotation is marked done.
// Implementations should be non-blocking or handle their own goroutine.
type AnnotatedGameDoneHook func(ctx context.Context, gameUUID string)

type OMGWordsService struct {
	userStore     user.Store
	cfg           *config.Config
	gameStore     *stores.GameDocumentStore
	metadataStore *stores.DBStore
	gameEventChan chan *entity.EventWrapper
	natsConn      *nats.Conn
	onGameDone    AnnotatedGameDoneHook
}

func NewOMGWordsService(u user.Store, cfg *config.Config, gs *stores.GameDocumentStore,
	ms *stores.DBStore) *OMGWordsService {
	return &OMGWordsService{
		userStore:     u,
		cfg:           cfg,
		gameStore:     gs,
		metadataStore: ms}
}

func (gs *OMGWordsService) SetAnnotatedGameDoneHook(h AnnotatedGameDoneHook) {
	gs.onGameDone = h
}

func AnnotatedChannelName(gameID string) string {
	return "anno" + gameID
}

const GamesLimit = 50

func (gs *OMGWordsService) failIfSessionDoesntOwn(ctx context.Context, gameID string) error {
	if gameID == "" {
		return apiserver.InvalidArg("game ID must be provided")
	}
	u, err := apiserver.AuthUser(ctx, gs.userStore)
	if err != nil {
		return err
	}
	owns, err := gs.metadataStore.GameOwnedBy(ctx, gameID, u.UUID)
	if err != nil {
		return apiserver.InvalidArg(err.Error())
	}
	if !owns {
		return apiserver.InvalidArg("user does not own this game")
	}
	return nil
}

func (gs *OMGWordsService) SetEventChannel(c chan *entity.EventWrapper) {
	gs.gameEventChan = c
}

func (gs *OMGWordsService) SetNatsConn(nc *nats.Conn) {
	gs.natsConn = nc
}

// UserAnnoChannelName returns the NATS subject for user-level annotated-game
// activity notifications.
func UserAnnoChannelName(userUUID string) string {
	return NatsUserAnnoSubjectPrefix + userUUID
}

// publishUserAnnoActivity fires a zero-byte NATS message on the user-level
// annotated-game activity subject. OBS user-alias streams subscribe to this
// to know when to rebind to a new game. Errors are logged and ignored — this
// is best-effort.
func (gs *OMGWordsService) publishUserAnnoActivity(creatorUUID string) {
	if gs.natsConn == nil {
		return
	}
	if err := gs.natsConn.Publish(UserAnnoChannelName(creatorUUID), nil); err != nil {
		log.Err(err).Str("creatorUUID", creatorUUID).Msg("user-anno-publish-error")
	}
}

func (gs *OMGWordsService) createGDoc(ctx context.Context, u *entity.User, req *pb.CreateAnnotatedGameRequest) (*ipc.GameDocument, error) {
	players := req.PlayersInfo
	if len(players) != 2 {
		return nil, apiserver.InvalidArg("need two players")
	}
	if players[0].Nickname == players[1].Nickname {
		return nil, apiserver.InvalidArg("player nicknames must be unique")
	}
	if players[0].Nickname == "" || players[1].Nickname == "" {
		return nil, apiserver.InvalidArg("player nicknames must not be blank")
	}
	if !players[0].First || players[1].First {
		return nil, apiserver.InvalidArg("only first player must be marked as first")
	}

	if req.Rules == nil {
		return nil, apiserver.InvalidArg("no rules")
	}
	if req.Lexicon == "" {
		return nil, apiserver.InvalidArg("lexicon is empty")
	}
	if err := setAnnotatedGameBoard(req.Lexicon, req.Rules); err != nil {
		return nil, err
	}
	unfinished, err := gs.metadataStore.OutstandingGames(ctx, u.UUID)
	if err != nil {
		return nil, err
	}
	log.Debug().Int("unfinished", len(unfinished)).Str("userID", u.UUID).Msg("unfinished-anno-games")
	if len(unfinished) > 0 {
		return nil, apiserver.InvalidArg("please finish or delete your unfinished games before starting a new one")
	}

	return createAnnotatedGameDoc(ctx, u.UUID, req.PlayersInfo, req.Lexicon,
		req.Rules.BoardLayoutName, req.Rules.LetterDistributionName,
		ipc.ChallengeRule(req.ChallengeRule), cwgame.Variant(req.Rules.VariantName),
		gs.cfg, gs.gameStore, gs.metadataStore, gs.gameEventChan)
}

// CreateAnnotatedGameDocForBroadcast creates an annotated game document for a live
// broadcast, bypassing the outstanding-games check. Used by the broadcasts service
// so annotators can claim games freely.
func CreateAnnotatedGameDocForBroadcast(
	ctx context.Context,
	creatorUUID string,
	playersInfo []*ipc.PlayerInfo,
	lexicon, boardLayoutName, letterDistributionName string,
	challengeRule ipc.ChallengeRule,
	cfg *config.Config,
	gameStore *stores.GameDocumentStore,
	metadataStore *stores.DBStore,
	gameEventChan chan *entity.EventWrapper,
) (string, error) {
	g, err := createAnnotatedGameDoc(ctx, creatorUUID, playersInfo, lexicon,
		boardLayoutName, letterDistributionName, challengeRule, "",
		cfg, gameStore, metadataStore, gameEventChan)
	if err != nil {
		return "", err
	}
	return g.Uid, nil
}

// createAnnotatedGameDoc is the shared core logic for creating an annotated game document.
func createAnnotatedGameDoc(
	ctx context.Context,
	creatorUUID string,
	playersInfo []*ipc.PlayerInfo,
	lexicon, boardLayoutName, letterDistributionName string,
	challengeRule ipc.ChallengeRule,
	variant cwgame.Variant,
	cfg *config.Config,
	gameStore *stores.GameDocumentStore,
	metadataStore *stores.DBStore,
	gameEventChan chan *entity.EventWrapper,
) (*ipc.GameDocument, error) {
	// A distribution whose alphabet doesn't match the lexicon's crashes
	// anything that later walks the lexicon for this game (the bot, the
	// analyzer), so don't take the client's word for it.
	if err := entity.ValidateLetterDistribution(lexicon, letterDistributionName); err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}

	// We can just make the user ID the same as the nickname, as it
	// doesn't matter in this case
	mcplayers := []*ipc.GameDocument_MinimalPlayerInfo{
		{Nickname: playersInfo[0].Nickname, RealName: playersInfo[0].FullName, UserId: "internal-" + playersInfo[0].Nickname},
		{Nickname: playersInfo[1].Nickname, RealName: playersInfo[1].FullName, UserId: "internal-" + playersInfo[1].Nickname},
	}

	// Create an untimed game:
	cwgameRules := cwgame.NewBasicGameRules(
		lexicon, boardLayoutName, letterDistributionName,
		challengeRule, variant, []int{0, 0}, 0, 0, true,
	)

	g, err := cwgame.NewGame(cfg.WGLConfig(), cwgameRules, mcplayers)
	if err != nil {
		return nil, err
	}
	// Overwrite the type (NewGame assumes this is a native game)
	g.Type = ipc.GameType_ANNOTATED

	// Initialize racks for both players in annotated games
	err = cwgame.AssignRacks(cfg.WGLConfig(), g, [][]byte{nil, nil}, cwgame.AlwaysAssignEmpty)
	if err != nil {
		return nil, err
	}

	qd := &entity.Quickdata{PlayerInfo: playersInfo}
	g.CreatedAt = timestamppb.Now()

	// Create a legacy game request. Sadly, we need this for now in order to
	// get the old game paths to work properly. In the future we should use
	// the GameDocument as the single source of truth for as many things as possible.
	greq := &ipc.GameRequest{
		Lexicon: lexicon,
		Rules: &ipc.GameRules{
			BoardLayoutName:        boardLayoutName,
			LetterDistributionName: letterDistributionName,
			// kept so the game's listing can say which variant it is
			VariantName: string(variant),
		},
		InitialTimeSeconds: 0,
		IncrementSeconds:   0,
		ChallengeRule:      macondo.ChallengeRule(challengeRule),
		GameMode:           ipc.GameMode_REAL_TIME,
		RatingMode:         ipc.RatingMode_CASUAL,
		RequestId:          "dummy",
		MaxOvertimeMinutes: 0,
		OriginalRequestId:  "dummy",
	}

	if err = metadataStore.CreateAnnotatedGame(ctx, creatorUUID, g.Uid, true, qd, greq); err != nil {
		return nil, err
	}
	if err = gameStore.SetDocument(ctx, g); err != nil {
		// If we can't add the document to the game store, delete
		// the annotated game we just created. Not the best pattern, but
		// we have different data stores.
		if derr := metadataStore.DeleteAnnotatedGame(ctx, g.Uid); derr != nil {
			log.Err(derr).Str("gid", g.Uid).Msg("deleting-annotated-game")
		}
		return nil, err
	}

	// We should also send a new game event on the channel.
	err = announceGameCreation(g, playersInfo, gameEventChan)
	if err != nil {
		log.Err(err).Str("gid", g.Uid).Msg("broadcasting-game-creation")
	}
	return g, nil
}

func (gs *OMGWordsService) CreateAnnotatedGame(ctx context.Context, req *connect.Request[pb.CreateAnnotatedGameRequest],
) (*connect.Response[pb.CreateAnnotatedGameResponse], error) {

	u, err := apiserver.AuthUser(ctx, gs.userStore)
	if err != nil {
		return nil, err
	}
	gdoc, err := gs.createGDoc(ctx, u, req.Msg)
	if err != nil {
		return nil, err
	}
	gs.publishUserAnnoActivity(u.UUID)
	return connect.NewResponse(&pb.CreateAnnotatedGameResponse{
		GameId: gdoc.Uid,
	}), nil
}

func (gs *OMGWordsService) SendGameEvent(ctx context.Context, req *connect.Request[pb.AnnotatedGameEvent]) (
	*connect.Response[pb.GameEventResponse], error) {
	u, err := apiserver.AuthUser(ctx, gs.userStore)
	if err != nil {
		return nil, err
	}
	if req.Msg.Event == nil {
		return nil, apiserver.InvalidArg("event is required")
	}
	owns, err := gs.metadataStore.GameOwnedBy(ctx, req.Msg.Event.GameId, u.UUID)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	if !owns {
		return nil, apiserver.InvalidArg("user does not own this game")
	}

	// Log editor API request for debugging and replay
	log.Info().
		Str("editor_op", "send_game_event").
		Str("game_id", req.Msg.Event.GameId).
		Str("user_id", req.Msg.UserId).
		Bool("amendment", req.Msg.Amendment).
		Uint32("event_number", req.Msg.EventNumber).
		Interface("event", req.Msg.Event).
		Msg("editor-api-request")

	justEnded, err := handleEvent(ctx, gs.cfg.WGLConfig(), req.Msg.UserId, req.Msg.Event, req.Msg.Amendment, req.Msg.EventNumber, gs.gameStore, gs.gameEventChan)
	if err != nil {
		return nil, err
	}
	// justEnded indicates the game is over after the handled event (it just
	// ended, or a time penalty changed its result). Since this is an annotated
	// game, we must mark it as done and refresh anything derived from it.
	if justEnded {
		if err = gs.metadataStore.MarkAnnotatedGameDone(ctx, req.Msg.Event.GameId); err != nil {
			return nil, err
		}
		if gs.onGameDone != nil {
			gs.onGameDone(ctx, req.Msg.Event.GameId)
		}
	}
	gs.publishUserAnnoActivity(u.UUID)
	return connect.NewResponse(&pb.GameEventResponse{}), nil
}

// UpdateGameDocument updates a game document for an annotated game. It doesn't
// really have meaning outside annotated games, as players should instead use an
// individual event update call.
func (gs *OMGWordsService) ReplaceGameDocument(ctx context.Context, req *connect.Request[pb.ReplaceDocumentRequest],
) (*connect.Response[pb.GameEventResponse], error) {

	if req.Msg.Document == nil {
		return nil, errors.New("nil game document")
	}
	gid := req.Msg.Document.Uid

	u, err := apiserver.AuthUser(ctx, gs.userStore)
	if err != nil {
		return nil, err
	}
	if err = gs.failIfSessionDoesntOwn(ctx, gid); err != nil {
		return nil, err
	}
	racks := append([][]byte{}, req.Msg.Document.Racks...)
	for _, evt := range req.Msg.Document.Events {
		racks = append(racks, evt.Rack)
	}
	if err = checkRackSizes(racks...); err != nil {
		return nil, err
	}

	// Just willy-nilly update the thing. Kind of scary.
	err = gs.gameStore.UpdateDocument(ctx, req.Msg.Document)
	if err != nil {
		return nil, err
	}
	// And send an event.
	evt := &ipc.GameDocumentEvent{
		Doc: proto.Clone(req.Msg.Document).(*ipc.GameDocument),
	}
	wrapped := entity.WrapEvent(evt, ipc.MessageType_OMGWORDS_GAMEDOCUMENT)
	wrapped.AddAudience(entity.AudChannel, AnnotatedChannelName(gid))
	gs.gameEventChan <- wrapped
	gs.publishUserAnnoActivity(u.UUID)
	return connect.NewResponse(&pb.GameEventResponse{}), nil
}

// PatchGameDocument merges the requested game document into the existing one.
// For now, we just use this to update various metadata (like description, player names, etc).
// Disallow updating game structures directly until the front end can implement
// GameDocument on its own.
func (gs *OMGWordsService) PatchGameDocument(ctx context.Context, req *connect.Request[pb.PatchDocumentRequest],
) (*connect.Response[pb.GameEventResponse], error) {
	if req.Msg.Document == nil {
		return nil, apiserver.InvalidArg("nil game document")
	}
	gid := req.Msg.Document.Uid

	err := gs.failIfSessionDoesntOwn(ctx, gid)
	if err != nil {
		return nil, err
	}

	// For now don't allow direct patches to these fields. Maybe we can allow this
	// kind of stuff later.
	if len(req.Msg.Document.Events) > 0 || req.Msg.Document.Board != nil || req.Msg.Document.Bag != nil || req.Msg.Document.Racks != nil {
		return nil, errors.New("patch operation not supported at this time for these fields")
	}

	g, err := gs.gameStore.GetDocument(ctx, gid)
	if err != nil {
		return nil, err
	}

	err = MergeGameDocuments(g, req.Msg.Document)
	if err != nil {
		return nil, err
	}

	err = gs.gameStore.UpdateDocument(ctx, g)
	if err != nil {
		return nil, err
	}

	err = gs.metadataStore.UpdateAnnotatedGameQuickdata(
		ctx, gid, &entity.Quickdata{
			PlayerInfo: lo.Map(req.Msg.Document.Players,
				func(p *ipc.GameDocument_MinimalPlayerInfo, idx int) *ipc.PlayerInfo {
					return &ipc.PlayerInfo{
						UserId:   p.UserId,
						Nickname: p.Nickname,
						FullName: p.RealName,
					}
				}),
		})
	if err != nil {
		return nil, err
	}
	// And send an event.
	evt := &ipc.GameDocumentEvent{
		Doc: proto.Clone(g).(*ipc.GameDocument),
	}
	wrapped := entity.WrapEvent(evt, ipc.MessageType_OMGWORDS_GAMEDOCUMENT)
	wrapped.AddAudience(entity.AudChannel, AnnotatedChannelName(gid))
	gs.gameEventChan <- wrapped

	return connect.NewResponse(&pb.GameEventResponse{}), nil
}

func (gs *OMGWordsService) SetAnnotatedGamePrivacy(ctx context.Context, req *connect.Request[pb.AnnotatedGamePrivacy]) (
	*connect.Response[pb.GameEventResponse], error) {

	return nil, nil
}

func (gs *OMGWordsService) GetGamesForEditor(ctx context.Context, req *connect.Request[pb.GetGamesForEditorRequest]) (
	*connect.Response[pb.AnnotatedGamesResponse], error) {

	if req.Msg.Limit > GamesLimit {
		return nil, apiserver.InvalidArg("too many games")
	}

	games, err := gs.metadataStore.GamesForEditor(ctx, req.Msg.UserId, req.Msg.Unfinished, int(req.Msg.Limit), int(req.Msg.Offset))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.AnnotatedGamesResponse{
		Games: lo.Map(games, func(bg *stores.AnnotatedGame, i int) *pb.AnnotatedGamesResponse_AnnotatedGame {
			return &pb.AnnotatedGamesResponse_AnnotatedGame{
				GameId:      bg.GameUUID,
				CreatorId:   bg.CreatorUUID,
				Private:     bg.Private,
				Finished:    bg.Finished,
				PlayersInfo: bg.Players,
				Lexicon:     bg.Lexicon,
				CreatedAt:   timestamppb.New(bg.Created),
				Variant:     bg.Variant,
			}
		}),
	}), nil
}

func (gs *OMGWordsService) GetRecentAnnotatedGames(ctx context.Context, req *connect.Request[pb.GetRecentAnnotatedGamesRequest]) (
	*connect.Response[pb.AnnotatedGamesResponse], error) {

	if req.Msg.Limit > GamesLimit {
		return nil, apiserver.InvalidArg("too many games")
	}

	games, err := gs.metadataStore.GamesForEditor(ctx, "", req.Msg.Unfinished, int(req.Msg.Limit), int(req.Msg.Offset))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.AnnotatedGamesResponse{
		Games: lo.Map(games, func(bg *stores.AnnotatedGame, i int) *pb.AnnotatedGamesResponse_AnnotatedGame {
			return &pb.AnnotatedGamesResponse_AnnotatedGame{
				GameId:          bg.GameUUID,
				CreatorId:       bg.CreatorUUID,
				Private:         bg.Private,
				Finished:        bg.Finished,
				PlayersInfo:     bg.Players,
				Lexicon:         bg.Lexicon,
				CreatedAt:       timestamppb.New(bg.Created),
				CreatorUsername: bg.CreatorUsername,
				Variant:         bg.Variant,
			}
		}),
	}), nil
}

func (gs *OMGWordsService) GetMyUnfinishedGames(ctx context.Context, req *connect.Request[pb.GetMyUnfinishedGamesRequest]) (
	*connect.Response[pb.AnnotatedGamesResponse], error) {

	u, err := apiserver.AuthUser(ctx, gs.userStore)
	if err != nil {
		return nil, err
	}

	unfinished, err := gs.metadataStore.OutstandingGames(ctx, u.UUID)
	if err != nil {
		return nil, err
	}
	log.Debug().Interface("unfinished", unfinished).Str("userID", u.UUID).Msg("unfinished-anno-games")

	games := lo.Map(unfinished, func(item *stores.AnnotatedGame, idx int) *pb.AnnotatedGamesResponse_AnnotatedGame {
		return &pb.AnnotatedGamesResponse_AnnotatedGame{
			GameId:    item.GameUUID,
			CreatorId: item.CreatorUUID,
			Private:   item.Private,
			Finished:  item.Finished,
		}
	})

	return connect.NewResponse(&pb.AnnotatedGamesResponse{
		Games: games,
	}), nil
}

func (gs *OMGWordsService) GetGameDocument(ctx context.Context, req *connect.Request[pb.GetGameDocumentRequest],
) (*connect.Response[ipc.GameDocument], error) {
	doc, err := gs.gameStore.GetDocument(ctx, req.Msg.GameId)
	if err != nil {
		if err == stores.ErrDoesNotExist {
			// Document not in cache - could be evicted, never created, or wrong game type
			// GET operations should never delete data!
			return nil, apiserver.InvalidArg("game document does not exist")
		}
		return nil, err
	}
	if doc.Type == ipc.GameType_ANNOTATED {
		return connect.NewResponse(doc), nil
	}
	// Otherwise, we need to "censor" the game document by deleting information
	// this user should not have, if they're a player in this game.
	return nil, errors.New("not implemented for non-annotated games")
}

// checkRackSizes refuses a rack with more tiles than a rack can hold. Racks
// are machine letters, one byte per tile, so a tile written with several
// characters (the Spanish CH, say) still counts once.
func checkRackSizes(racks ...[]byte) error {
	for _, rack := range racks {
		if len(rack) > cwgame.RackTileLimit {
			return apiserver.InvalidArg(fmt.Sprintf("a rack holds at most %d tiles, not %d",
				cwgame.RackTileLimit, len(rack)))
		}
	}
	return nil
}

// SetRacks sets the player racks per user. It checks to make sure that the
// rack can be set before actually setting it.
func (gs *OMGWordsService) SetRacks(ctx context.Context, req *connect.Request[pb.SetRacksEvent],
) (*connect.Response[pb.GameEventResponse], error) {
	// Log editor API request for debugging and replay
	log.Info().
		Str("editor_op", "set_racks").
		Str("game_id", req.Msg.GameId).
		Bool("amendment", req.Msg.Amendment).
		Uint32("event_number", req.Msg.EventNumber).
		Interface("racks", req.Msg.Racks).
		Msg("editor-api-request")

	err := gs.failIfSessionDoesntOwn(ctx, req.Msg.GameId)
	if err != nil {
		return nil, err
	}

	g, err := gs.gameStore.GetDocument(ctx, req.Msg.GameId)
	if err != nil {
		return nil, err
	}
	// if g.PlayState == ipc.PlayState_GAME_OVER {
	// 	return nil, twirp.NewError(twirp.InvalidArgument, "game is over")
	// }
	if len(req.Msg.Racks) != len(g.Players) {
		return nil, apiserver.InvalidArg("number of racks must match number of players")
	}
	if err := checkRackSizes(req.Msg.Racks...); err != nil {
		return nil, err
	}
	if req.Msg.Amendment && len(g.Events)-1 < int(req.Msg.EventNumber) {
		return nil, apiserver.InvalidArg("tried to amend a rack for a non-existing event")
	}

	// Validate that racks don't contain designated blanks (high bit set)
	// Racks should only contain undesignated blanks (tile 0)
	for i, rack := range req.Msg.Racks {
		for _, tile := range rack {
			if tile&0x80 != 0 {
				return nil, apiserver.InvalidArg(fmt.Sprintf("rack %d contains designated blank (tile %d). Racks should only contain undesignated blanks (tile 0)", i, tile))
			}
		}
	}

	// Put back the current racks, if any.
	if req.Msg.Amendment {
		evt := g.Events[req.Msg.EventNumber]
		evtIndex := req.Msg.EventNumber
		newRack := req.Msg.Racks[evt.PlayerIndex]

		log.Info().
			Str("game_id", g.Uid).
			Uint32("event_index", evtIndex).
			Interface("old_rack", evt.Rack).
			Interface("new_rack", newRack).
			Msg("setracks-amendment-start")

		// Update the rack in the original event before cloning
		// This ensures gdocClone has the updated rack
		originalRack := evt.Rack
		evt.Rack = newRack

		// Clone the document to work on - we'll only update the real document if everything succeeds
		gdocClone := proto.Clone(g).(*ipc.GameDocument)
		if g.Type == ipc.GameType_ANNOTATED {
			// The annotator typed this rack, so amending the move later keeps it.
			gdocClone.Events[evtIndex].RackKnownBeforeMove = newRack
		}
		cwgame.LogTileState(gdocClone, "setracks-after-clone")

		// Restore the original rack in g (in case we need to rollback)
		evt.Rack = originalRack

		// Save events after the edit point (before replay clears them)
		var eventsAfter []*ipc.GameEvent
		if int(evtIndex)+1 < len(gdocClone.Events) {
			eventsAfter = make([]*ipc.GameEvent, len(gdocClone.Events)-int(evtIndex)-1)
			copy(eventsAfter, gdocClone.Events[evtIndex+1:])
		}

		// Get the edited event (which now has the new rack)
		editedEvt := gdocClone.Events[evtIndex]
		log.Info().
			Str("game_id", g.Uid).
			Uint32("event_index", evtIndex).
			Interface("edited_evt_rack", editedEvt.Rack).
			Int("num_events_after", len(eventsAfter)).
			Msg("setracks-before-replay")

		// Replay events up to (but not including) the event we're editing
		evts := gdocClone.Events[:evtIndex]
		cwgame.LogTileState(gdocClone, "setracks-before-replay")
		log.Info().
			Str("game_id", g.Uid).
			Int("num_events_to_replay", len(evts)).
			Msg("setracks-about-to-replay")
		err := cwgame.ReplayEvents(ctx, gs.cfg.WGLConfig(), gdocClone, evts, false)
		if err != nil {
			return nil, apiserver.InvalidArg(err.Error())
		}
		log.Info().
			Str("game_id", g.Uid).
			Int("bag_count", len(gdocClone.Bag.Tiles)).
			Msg("setracks-after-replay-bag")
		cwgame.LogTileState(gdocClone, "setracks-after-replay")
		typed := make([][]byte, len(g.Players))
		typed[evt.PlayerIndex] = newRack
		if err := cwgame.CheckTypedRacks(gdocClone, typed); err != nil {
			return nil, apiserver.InvalidArg(err.Error())
		}

		// Try to re-apply the edited event with the new rack
		// ApplyEventInEditorMode will assign the rack from the event, then try to play the move
		log.Info().
			Str("game_id", g.Uid).
			Uint32("event_index", evtIndex).
			Interface("applying_evt_rack", editedEvt.Rack).
			Msg("setracks-before-apply-edited-event")

		truncated := false
		err = cwgame.ApplyEventInEditorMode(ctx, gs.cfg.WGLConfig(), gdocClone, editedEvt)
		if err != nil {
			cwgame.LogTileState(gdocClone, "setracks-after-apply-edited-event-FAILED")
			log.Warn().
				Err(err).
				Str("game_id", g.Uid).
				Int("event_index", int(evtIndex)).
				Msg("game truncated: event could not be re-applied with new rack")
			truncated = true
		} else {
			cwgame.LogTileState(gdocClone, "setracks-after-apply-edited-event-SUCCESS")
			// The edited event succeeded, try to re-apply subsequent events
			for i, savedEvt := range eventsAfter {
				log.Info().
					Str("game_id", g.Uid).
					Int("subsequent_event_index", i).
					Msg("setracks-applying-subsequent-event")
				err := cwgame.ApplyEventInEditorMode(ctx, gs.cfg.WGLConfig(), gdocClone, savedEvt)
				if err != nil {
					cwgame.LogTileState(gdocClone, fmt.Sprintf("setracks-after-subsequent-event-%d-FAILED", i))
					log.Warn().
						Err(err).
						Str("game_id", g.Uid).
						Int("event_index", int(evtIndex)+1+i).
						Msg("game truncated: subsequent event could not be re-applied after rack edit")
					truncated = true
					break
				}
				cwgame.LogTileState(gdocClone, fmt.Sprintf("setracks-after-subsequent-event-%d-SUCCESS", i))
			}
		}

		// Only replenish racks if truncation occurred
		// If no truncation, the racks are already correct from the replay process
		// If truncation occurred, we need to set the user's rack to what they specified
		// (otherwise it might be random tiles from the last successful event)
		if truncated {
			cwgame.LogTileState(gdocClone, "setracks-before-replenish")
			racksToAssign := make([][]byte, len(g.Players))
			racksToAssign[evt.PlayerIndex] = newRack
			racksToAssign[1-evt.PlayerIndex] = nil // Will be filled from bag
			err = cwgame.AssignRacks(gs.cfg.WGLConfig(), gdocClone, racksToAssign, cwgame.AlwaysAssignEmpty)
			if err != nil {
				return nil, apiserver.InvalidArg(err.Error())
			}
			cwgame.LogTileState(gdocClone, "setracks-after-replenish")
		} else {
			log.Info().
				Str("game_id", g.Uid).
				Msg("setracks-no-truncation-skipping-replenish")
		}

		// All operations succeeded - copy the clone back to the real document
		g = gdocClone

		log.Info().
			Str("game_id", g.Uid).
			Uint32("event_index", evtIndex).
			Int("final_num_events", len(g.Events)).
			Msg("setracks-amendment-complete")
	} else {
		if err := cwgame.CheckTypedRacks(g, req.Msg.Racks); err != nil {
			return nil, apiserver.InvalidArg(err.Error())
		}
		err = cwgame.AssignRacks(gs.cfg.WGLConfig(), g, req.Msg.Racks, cwgame.AssignEmptyIfUnambiguous)
		if err != nil {
			return nil, apiserver.InvalidArg(err.Error())
		}
	}

	// Recalculate end-game penalties if this is a CONSECUTIVE_ZEROES game
	if g.PlayState == ipc.PlayState_GAME_OVER &&
		g.EndReason == ipc.GameEndReason_CONSECUTIVE_ZEROES {
		dist, err := tilemapping.GetDistribution(gs.cfg.WGLConfig(), g.LetterDistribution)
		if err != nil {
			return nil, apiserver.InternalErr(err)
		}
		err = cwgame.RecalculateConsecutiveZeroesPenalties(g, dist)
		if err != nil {
			return nil, apiserver.InternalErr(err)
		}
	}

	err = gs.gameStore.UpdateDocument(ctx, g)
	if err != nil {
		return nil, err
	}

	// And send an event.
	evt := &ipc.GameDocumentEvent{
		Doc: proto.Clone(g).(*ipc.GameDocument),
	}
	wrapped := entity.WrapEvent(evt, ipc.MessageType_OMGWORDS_GAMEDOCUMENT)
	wrapped.AddAudience(entity.AudChannel, AnnotatedChannelName(g.Uid))
	gs.gameEventChan <- wrapped

	return connect.NewResponse(&pb.GameEventResponse{}), nil
}

func (gs *OMGWordsService) GetCGP(ctx context.Context, req *connect.Request[pb.GetCGPRequest],
) (*connect.Response[pb.CGPResponse], error) {
	gid := req.Msg.GameId
	g, err := gs.gameStore.GetDocument(ctx, gid)
	if err != nil {
		return nil, err
	}

	cgp, err := cwgame.ToCGP(gs.cfg.WGLConfig(), g)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.CGPResponse{Cgp: cgp}), nil
}

func (gs *OMGWordsService) DeleteAnnotatedGame(ctx context.Context, req *connect.Request[pb.DeleteAnnotatedGameRequest],
) (*connect.Response[pb.DeleteAnnotatedGameResponse], error) {
	gid := req.Msg.GameId
	err := gs.failIfSessionDoesntOwn(ctx, gid)
	if err != nil {
		return nil, err
	}

	done, err := gs.metadataStore.GameIsDone(ctx, gid)
	if err != nil {
		return nil, err
	}
	if done {
		return nil, apiserver.InvalidArg("you cannot delete a game that is already done")
	}
	err = gs.metadataStore.DeleteAnnotatedGame(ctx, gid)
	if err != nil {
		return nil, err
	}
	// Clean up collection_games entries for this game
	err = gs.metadataStore.RemoveGameFromAllCollections(ctx, gid)
	if err != nil {
		return nil, err
	}
	err = gs.gameStore.DeleteDocument(ctx, gid)
	if err != nil {
		return nil, err
	}

	return connect.NewResponse(&pb.DeleteAnnotatedGameResponse{}), nil
}

func (gs *OMGWordsService) ImportGCG(ctx context.Context, req *connect.Request[pb.ImportGCGRequest],
) (*connect.Response[pb.ImportGCGResponse], error) {
	if len(req.Msg.Gcg) > 1.28e5 {
		return nil, apiserver.InvalidArg("gcg string is too long")
	}
	u, err := apiserver.AuthUser(ctx, gs.userStore)
	if err != nil {
		return nil, err
	}
	if req.Msg.Rules == nil {
		return nil, apiserver.InvalidArg("no rules")
	}
	// The board and tiles parse the file too, so they are set first.
	if err := setAnnotatedGameBoard(req.Msg.Lexicon, req.Msg.Rules); err != nil {
		return nil, err
	}

	// XXX: eventually we need our own GCG parsing library here (in liwords) that
	// just deals with GameDocuments or whatever their successor might be, to
	// avoid this config ugliness:
	cfgCopy := macondoconfig.DefaultConfig()
	cfgCopy.SetDefault(macondoconfig.ConfigDefaultLexicon, req.Msg.Lexicon)
	cfgCopy.SetDefault(macondoconfig.ConfigDefaultLetterDistribution, req.Msg.Rules.LetterDistributionName)

	r := strings.NewReader(req.Msg.Gcg)

	gh, err := gcgio.ParseGCGFromReader(cfgCopy, r)
	if err != nil {
		return nil, apiserver.InvalidArg(err.Error())
	}
	// A GCG that names its game type ("#game-type", as Woogles writes one)
	// is that type, whichever was picked; the pick is for those that do not.
	// The board and tiles follow it. The tiles' alphabet is the same either
	// way, so the file needs no parsing again.
	if gh.Variant != "" && gh.Variant != req.Msg.Rules.VariantName {
		req.Msg.Rules.VariantName = gh.Variant
		if err := setAnnotatedGameBoard(req.Msg.Lexicon, req.Msg.Rules); err != nil {
			return nil, err
		}
	}

	letterdist, err := tilemapping.GetDistribution(gs.cfg.WGLConfig(), req.Msg.Rules.LetterDistributionName)
	if err != nil {
		return nil, err
	}
	// Checked before the game exists, so a refused file leaves nothing behind.
	for i, evt := range gh.Events {
		if err := checkRackSizes(utilities.MacondoEvtToOMGEvt(evt, i, letterdist).Rack); err != nil {
			return nil, err
		}
	}

	cbr := &pb.CreateAnnotatedGameRequest{
		PlayersInfo: []*ipc.PlayerInfo{
			{UserId: gh.Players[0].Nickname,
				FullName: gh.Players[0].RealName,
				Nickname: gh.Players[0].Nickname,
				First:    true},
			{UserId: gh.Players[1].Nickname,
				FullName: gh.Players[1].RealName,
				Nickname: gh.Players[1].Nickname},
		},
		Lexicon:       req.Msg.Lexicon,
		Rules:         req.Msg.Rules,
		ChallengeRule: req.Msg.ChallengeRule,
	}

	gdoc, err := gs.createGDoc(ctx, u, cbr)
	if err != nil {
		return nil, err
	}

	err = replayImportedHistory(ctx, cfgCopy.WGLConfig(), gdoc, gh, letterdist)
	if err != nil {
		return nil, err
	}

	if gdoc.PlayState == ipc.PlayState_GAME_OVER {
		if err = gs.metadataStore.MarkAnnotatedGameDone(ctx, gdoc.Uid); err != nil {
			return nil, err
		}
		if gs.onGameDone != nil {
			gs.onGameDone(ctx, gdoc.Uid)
		}
	}

	err = gs.gameStore.UpdateDocument(ctx, gdoc)
	if err != nil {
		return nil, err
	}

	return connect.NewResponse(&pb.ImportGCGResponse{GameId: gdoc.Uid}), nil
}

// replayImportedHistory replays a parsed GCG's events onto a fresh annotated
// game document.
func replayImportedHistory(ctx context.Context, cfg *wglconfig.Config, gdoc *ipc.GameDocument,
	gh *macondo.GameHistory, letterdist *tilemapping.LetterDistribution) error {
	// Add a dummy pass event at the end. GameHistory does not have this.
	foundEndRack := -1
	eventOwner := -1
	lastRack := ""
	for i := len(gh.Events) - 1; i >= 0; i-- {
		if gh.Events[i].Type == macondo.GameEvent_END_RACK_PTS {
			// insert right before
			foundEndRack = i
			eventOwner = int(gh.Events[i].PlayerIndex)
			lastRack = gh.Events[i].Rack
			break
		}
	}

	if foundEndRack > 0 && gh.Events[foundEndRack-1].Type != macondo.GameEvent_CHALLENGE_BONUS {
		gh.Events = append(gh.Events, &macondo.GameEvent{
			Type:        macondo.GameEvent_PASS,
			PlayerIndex: uint32(1 - eventOwner),
			Rack:        lastRack,
			Cumulative:  gh.FinalScores[1-eventOwner],
		})
		nevt := len(gh.Events)
		gh.Events[nevt-1], gh.Events[foundEndRack] = gh.Events[foundEndRack], gh.Events[nevt-1]
	}

	// Then replay events.
	return cwgame.ReplayEvents(ctx, cfg, gdoc, lo.Map(gh.Events, func(evt *macondo.GameEvent, index int) *ipc.GameEvent {
		e := utilities.MacondoEvtToOMGEvt(evt, index, letterdist)
		if gdoc.Type == ipc.GameType_ANNOTATED {
			cwgame.NoteWrittenRack(e)
		}
		return e
	}), false)
}

func (gs *OMGWordsService) GetGameOwner(ctx context.Context, req *connect.Request[pb.GetGameOwnerRequest]) (
	*connect.Response[pb.GetGameOwnerResponse], error) {

	if req.Msg.GameId == "" {
		return nil, apiserver.InvalidArg("game ID is required")
	}

	owner, err := gs.metadataStore.GetGameOwner(ctx, req.Msg.GameId)
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			return connect.NewResponse(&pb.GetGameOwnerResponse{
				Found: false,
			}), nil
		}
		return nil, err
	}

	return connect.NewResponse(&pb.GetGameOwnerResponse{
		CreatorId:       owner.CreatorUuid,
		CreatorUsername: owner.Username,
		Found:           true,
	}), nil
}
