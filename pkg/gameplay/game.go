// Package gameplay should know nothing about protocols or databases.
// It is mostly a pass-through interface to a Macondo game,
// but also implements a timer and other related logic.
// This is a use-case in the clean architecture hierarchy.
package gameplay

import (
	"context"
	"errors"
	"slices"
	"sort"
	"time"

	"github.com/domino14/macondo/turnplayer"
	"github.com/domino14/word-golib/tilemapping"
	"github.com/google/uuid"
	"github.com/lithammer/shortuuid/v4"
	"google.golang.org/protobuf/proto"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/domino14/macondo/game"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/domino14/macondo/move"

	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/mod"
	"github.com/woogles-io/liwords/pkg/push"
	"github.com/woogles-io/liwords/pkg/stats"
	"github.com/woogles-io/liwords/pkg/stores"
	"github.com/woogles-io/liwords/pkg/user"
	"github.com/woogles-io/liwords/pkg/xwordbridge"
	gs "github.com/woogles-io/liwords/rpc/api/proto/game_service"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

var (
	errGameNotActive      = errors.New("game is not currently active")
	errNotOnTurn          = errors.New("player not on turn")
	errTimeDidntRunOut    = errors.New("got time ran out, but it did not actually")
	errGameAlreadyStarted = errors.New("game already started")

	errChallengeNotLastPlay = errors.New("only the last play can be challenged")
	errEmptyExchange        = errors.New("you must exchange at least one tile")
)

const (
	IdentificationAuthority = "io.woogles"
)

// GameStore is an interface for getting a full game.
type GameStore interface {
	Get(ctx context.Context, id string) (*entity.Game, error)
	GetMetadata(ctx context.Context, id string) (*pb.GameInfoResponse, error)
	GetRematchStreak(ctx context.Context, originalRequestId string) (*gs.StreakInfoResponse, error)
	GetLatestRematchGame(ctx context.Context, originalRequestId string) (string, error)
	GetRecentGames(ctx context.Context, username string, numGames int, offset int) (*pb.GameInfoResponses, error)
	GetRecentGamesPage(ctx context.Context, username string, numGames int, page entity.RecentGamesPage) (*pb.GameInfoResponses, error)
	GetRecentTourneyGames(ctx context.Context, tourneyID string, numGames int, offset int) (*pb.GameInfoResponses, error)
	GetRecentCorrespondenceGames(ctx context.Context, username string, numGames int) (*pb.GameInfoResponses, error)
	ListActiveCorrespondenceForUser(ctx context.Context, userID string) (*pb.GameInfoResponses, error)
	Set(context.Context, *entity.Game) error
	Create(context.Context, *entity.Game) error
	CreateRaw(context.Context, *entity.Game, pb.GameType) error
	Exists(ctx context.Context, id string) (bool, error)
	ListActive(context.Context, string, bool) (*pb.GameInfoResponses, error)
	Count(ctx context.Context) (int64, error)
	CachedCount(ctx context.Context) int
	GameEventChan() chan<- *entity.EventWrapper
	SetGameEventChan(c chan<- *entity.EventWrapper)
	Unload(context.Context, string)
	SetReady(ctx context.Context, gid string, pidx int) (int, error)
	GetHistory(ctx context.Context, id string) (*macondopb.GameHistory, error)
}

// InstantiateNewGame instantiates a game and returns it.
// Users must be in order of who goes first.
// A GameOption sets something on a new game before it is first saved.
type GameOption func(*entity.Game)

// WithLeague makes the new game a league game in the given division. It is
// saved with the game, so a league game is never in the database without
// its division.
func WithLeague(leagueID, seasonID, divisionID uuid.UUID) GameOption {
	return func(g *entity.Game) {
		g.LeagueID = &leagueID
		g.SeasonID = &seasonID
		g.LeagueDivisionID = &divisionID
	}
}

func InstantiateNewGame(ctx context.Context, gameStore GameStore, cfg *config.Config,
	users [2]*entity.User, req *pb.GameRequest, tdata *entity.TournamentData, opts ...GameOption) (*entity.Game, error) {

	var players []*macondopb.PlayerInfo
	var dbids [2]uint

	for idx, u := range users {
		players = append(players, &macondopb.PlayerInfo{
			Nickname: u.Username,
			UserId:   u.UUID,
			RealName: u.RealNameIfNotYouth(),
		})
		dbids[idx] = u.ID
	}

	if req.Rules == nil {
		return nil, errors.New("no rules")
	}

	log.Debug().Interface("req-rules", req.Rules).Msg("new-game-rules")

	rules, err := game.NewBasicGameRules(
		cfg.MacondoConfig(), req.Lexicon, req.Rules.BoardLayoutName,
		req.Rules.LetterDistributionName, game.CrossScoreOnly,
		game.Variant(req.Rules.VariantName))
	if err != nil {
		return nil, err
	}

	turnplayer, err := turnplayer.BaseTurnPlayerFromRules(&turnplayer.GameOptions{
		ChallengeRule: req.ChallengeRule,
	}, players, rules)
	if err != nil {
		return nil, err
	}

	for {
		// Overwrite the randomly generated macondo long ID with a shorter
		// ID for Woogles usage.
		turnplayer.Game.History().Uid = shortuuid.New()[2:12]
		turnplayer.Game.History().IdAuth = IdentificationAuthority

		exists, err := gameStore.Exists(ctx, turnplayer.Game.Uid())
		if err != nil {
			return nil, err
		}
		if exists {
			log.Info().Str("uid", turnplayer.Game.History().Uid).Msg("game-uid-collision")
			continue
			// This UUID exists in the database. This is only possible because
			// we are purposely shortening the UUID for nicer URLs.
			// 57^8 should still give us 111 trillion games. (and we can add more
			// characters if we get close to that number)
		}
		break
		// There's still a chance of a race condition here if another thread
		// creates the same game ID at the same time, but the chances
		// of that are so astronomically unlikely we won't bother.
		// XXX: Actually if we create many games at ~ the same time, as in
		// league starts, this could maybeeeee happen. So we should probably lock.
	}

	entGame := entity.NewGame(turnplayer.Game, req)
	entGame.PlayerDBIDs = dbids
	entGame.TournamentData = tdata

	ratingKey, err := entGame.RatingKey()
	if err != nil {
		return nil, err
	}

	// Create player info in entGame.Quickdata
	playerinfos := make([]*pb.PlayerInfo, len(players))

	for idx, u := range users {
		playerinfos[idx] = &pb.PlayerInfo{
			Nickname: u.Username,
			UserId:   u.UUID,
			Rating:   LiveRatingSystem(ctx).DisplayRating(u, ratingKey),
			IsBot:    u.IsBot,
			First:    idx == 0,
		}
	}

	// Create the Quickdata now with the original player info.
	entGame.Quickdata = &entity.Quickdata{
		OriginalRequestId: req.OriginalRequestId,
		PlayerInfo:        playerinfos,
	}
	// This timestamp will be very close to whatever gets saved in the DB
	// as the CreatedAt date. We need to put it here though in order to
	// keep the cached version in sync with the saved version at the beginning.
	entGame.CreatedAt = time.Now()

	entGame.MetaEvents = &entity.MetaEventData{}

	for _, o := range opts {
		o(entGame)
	}

	// Save the game to the store.
	if err = gameStore.Create(ctx, entGame); err != nil {
		return nil, err
	}
	return entGame, nil
	// We return the instantiated game. Although the tiles have technically been
	// dealt out, we need to call StartGame to actually start the timer
	// and forward game events to the right channels.
}

func clientEventToMove(cge *pb.ClientGameplayEvent, g *game.Game) (*move.Move, error) {
	playerid := g.PlayerOnTurn()
	rack := g.RackFor(playerid)

	if len(cge.Tiles) > 0 && len(cge.MachineLetters) > 0 {
		return nil, errors.New("cannot specify both tiles and MachineLetters")
	}

	switch cge.Type {
	case pb.ClientGameplayEvent_TILE_PLACEMENT:
		evtTiles := cge.Tiles
		if len(cge.MachineLetters) > 0 {
			evtTiles = tilemapping.FromByteArr(cge.MachineLetters).UserVisiblePlayedTiles(g.Alphabet())
		}
		m, err := g.CreateAndScorePlacementMove(cge.PositionCoords, evtTiles, rack.String(), false)
		if err != nil {
			return nil, err
		}
		log.Debug().Msg("got a client gameplay event tile placement")
		// Note that we don't validate the move here, but we do so later.
		return m, nil

	case pb.ClientGameplayEvent_PASS:
		m := move.NewPassMove(rack.TilesOn(), g.Alphabet())
		return m, nil
	case pb.ClientGameplayEvent_EXCHANGE:
		evtTiles := cge.Tiles
		if len(cge.MachineLetters) > 0 {
			// convert to cge.Tiles for now.
			// this whole file will be obsolete later.
			evtTiles = tilemapping.FromByteArr(cge.MachineLetters).UserVisible(g.Alphabet())
		}
		tiles, err := tilemapping.ToMachineWord(evtTiles, g.Alphabet())
		if err != nil {
			return nil, err
		}
		// macondo would take an exchange of nothing as a scoreless exchange,
		// which is a pass that doesn't count as one. The UI never sends it;
		// refuse it, as xwordgame does.
		if len(tiles) == 0 {
			return nil, errEmptyExchange
		}
		// zeroIsPlaythrough=false: we're removing tiles (including blanks) from rack for exchange
		leaveMW, err := tilemapping.Leave(rack.TilesOn(), tiles, false)
		if err != nil {
			return nil, err
		}
		m := move.NewExchangeMove(tiles, leaveMW, g.Alphabet())
		return m, nil

	case pb.ClientGameplayEvent_CHALLENGE_PLAY:
		m := move.NewChallengeMove(rack.TilesOn(), g.Alphabet())
		return m, nil
	}
	return nil, errors.New("client gameplay event not handled")
}

func StartGame(ctx context.Context, stores *stores.Stores, eventChan chan<- *entity.EventWrapper,
	entGame *entity.Game) error {
	return StartGameWithUsers(ctx, stores, stores.UserStore, eventChan, entGame)
}

// StartGameWithUsers is StartGame, looking players up in users rather than
// stores.UserStore: a league season start, which starts many games between
// the same players, passes one that caches what it has looked up.
func StartGameWithUsers(ctx context.Context, stores *stores.Stores, users user.Store,
	eventChan chan<- *entity.EventWrapper, entGame *entity.Game) error {
	// Note that StartGame does _not_ start the Macondo game, which
	// has already started, but we don't "know" that. It is _this_
	// function that will actually start the game in the user's eyes.
	// It needs to reset the timer to now.
	if entGame.Game.Playing() != macondopb.PlayState_PLAYING {
		return errGameNotActive
	}
	if entGame.Started {
		return errGameAlreadyStarted
	}
	log.Debug().Str("gameid", entGame.GameID()).Msg("reset timers (and start)")
	entGame.ResetTimersAndStart()
	log.Debug().Msg("going-to-save")
	// Save the game back to the store always.
	if err := stores.GameStore.Set(ctx, entGame); err != nil {
		log.Err(err).Str("gid", entGame.GameID()).Msg("error-saving")
		return err
	}
	log.Debug().Msg("saved-game-to-store")
	if err := entGame.RegisterChangeHook(eventChan); err != nil {
		return err
	}
	log.Debug().Interface("history", entGame.Game.History()).Msg("game history")
	// A correspondence game starts as soon as its seek is accepted, so the
	// player on the first turn may not be there to see it.
	if entGame.IsCorrespondence() {
		pushTurn(ctx, entGame, stores, "")
	}

	evt := entGame.HistoryRefresherEvent()
	evt.History = proto.Clone(mod.CensorHistory(ctx, users, evt.History)).(*macondopb.GameHistory)
	if shouldCensorRacksForViewers(ctx, entGame, stores) {
		playerWrapped := entity.WrapEvent(evt, pb.MessageType_GAME_HISTORY_REFRESHER)
		for _, p := range players(entGame) {
			playerWrapped.AddAudience(entity.AudUser, p+".game."+entGame.GameID())
		}
		entGame.SendChange(ctx, playerWrapped)

		censoredEvt := proto.Clone(evt).(*pb.GameHistoryRefresher)
		entity.CensorHistoryRacks(censoredEvt)
		tvWrapped := entity.WrapEvent(censoredEvt, pb.MessageType_GAME_HISTORY_REFRESHER)
		tvWrapped.AddAudience(entity.AudGameTV, entGame.GameID())
		entGame.SendChange(ctx, tvWrapped)
	} else {
		wrapped := entity.WrapEvent(evt, pb.MessageType_GAME_HISTORY_REFRESHER)
		wrapped.AddAudience(entity.AudGameTV, entGame.GameID())
		for _, p := range players(entGame) {
			wrapped.AddAudience(entity.AudUser, p+".game."+entGame.GameID())
		}
		entGame.SendChange(ctx, wrapped)
	}

	// If the previous game was a rematch, notify
	// the viewers that this game has started. A league game is never a
	// rematch: the season start gives each one a request ID of its own.
	if entGame.Quickdata.OriginalRequestId != "" && entGame.LeagueID == nil {
		previousGameID, err := stores.GameStore.GetLatestRematchGame(ctx, entGame.Quickdata.OriginalRequestId)
		if err != nil {
			return err
		}
		if previousGameID != "" {
			evt := &pb.RematchStartedEvent{RematchGameId: entGame.GameID()}
			wrappedRematch := entity.WrapEvent(evt, pb.MessageType_REMATCH_STARTED)
			wrappedRematch.AddAudience(entity.AudGameTV, previousGameID)
			entGame.SendChange(ctx, wrappedRematch)
		}
	}
	// Bots can't join leagues (league.RegisterPlayer refuses them), so a
	// league game never waits on a bot's move, and its start skips the bot
	// lookup. (Should one ever be
	// registered, the bot watchdog, ResendStaleBotRequests, would send its
	// move request a couple of minutes late; the game wouldn't freeze.)
	if entGame.LeagueID != nil {
		return nil
	}
	return PotentiallySendBotMoveRequest(ctx, users, entGame)
}

func players(entGame *entity.Game) []string {
	// Return user IDs of players.
	ps := []string{}
	for _, p := range entGame.History().Players {
		ps = append(ps, p.UserId)
	}
	return ps
}

// pushTurn sends a web push to the player now on turn in a correspondence
// game, unless that is who just acted, as after a challenge that leaves the
// turn with the challenger.
func pushTurn(ctx context.Context, entGame *entity.Game, stores *stores.Stores, actedBy string) {
	if stores.PushSender == nil {
		return
	}
	onTurn := entGame.Game.PlayerIDOnTurn()
	if onTurn == actedBy {
		return
	}
	opponent := ""
	for _, p := range entGame.History().Players {
		if p.UserId != onTurn {
			opponent = p.Nickname
		}
	}
	stores.PushSender.Notify(ctx, onTurn, push.TurnMessage(entGame.GameID(),
		opponent, entGame.Timers.Deadline(entGame.Game.PlayerOnTurn())),
		attribute.String("game.id", entGame.GameID()))
}

// sorts MLs in place.
func sortMLsInPlace(mls []tilemapping.MachineLetter) {
	sort.Slice(mls, func(i, j int) bool { return mls[i] < mls[j] })
}

// given two sorted arrays of machineletters, overwrite a with a-b, return the shortened slice
func minusMLs(a, b []tilemapping.MachineLetter) []tilemapping.MachineLetter {
	la := len(a)
	lb := len(b)
	rb := 0
	wa := 0
	for ra := 0; ra < la; ra++ {
		for rb < lb && b[rb] < a[ra] {
			rb++
		}
		if rb < lb && b[rb] == a[ra] {
			rb++
		} else {
			a[wa] = a[ra]
			wa++
		}
	}
	return a[:wa]
}

// lastEventIsPlay reports whether the last event in the history placed tiles,
// which is the only thing a challenge can be made against.
func lastEventIsPlay(h *macondopb.GameHistory) bool {
	n := len(h.Events)
	return n > 0 && h.Events[n-1].Type == macondopb.GameEvent_TILE_PLACEMENT_MOVE
}

func calculateReturnedTiles(cfg *config.Config, letdist string, playerRack string, lastEventRack string, lastEventTiles string) (string, error) {
	dist, err := tilemapping.GetDistribution(cfg.WGLConfig(), letdist)
	if err != nil {
		return "", err
	}
	prackml, err := tilemapping.ToMachineLetters(playerRack, dist.TileMapping())
	if err != nil {
		return "", err
	}
	lastrackml, err := tilemapping.ToMachineLetters(lastEventRack, dist.TileMapping())
	if err != nil {
		return "", err
	}
	lastevtml, err := tilemapping.ToMachineLetters(lastEventTiles, dist.TileMapping())
	if err != nil {
		return "", err
	}

	// in prackml and lastrackml, 0 means BlankToken ('?').
	{
		l := len(lastevtml)
		w := 0
		for r := 0; r < l; r++ {
			if lastevtml[r] == 0 {
				// 0 means ASCIIPlayedThrough ('.').
				// here, 0 does not mean BlankToken ('?').
			} else {
				if lastevtml[r].IsBlanked() {
					// a blank tile was played.
					lastevtml[w] = 0
				} else {
					lastevtml[w] = lastevtml[r]
				}
				w++
			}
		}
		lastevtml = lastevtml[:w]
	}

	sortMLsInPlace(prackml)
	sortMLsInPlace(lastrackml)
	sortMLsInPlace(lastevtml)
	returnedMLs := minusMLs(prackml, minusMLs(lastrackml, lastevtml))
	return tilemapping.MachineWord(returnedMLs).UserVisible(dist.TileMapping()), nil
}

// challengeResultLine is the chat line for a challenge's result. A play
// challenged off the board lists the tiles its player drew after it, which
// go back to the bag, in machine letter order (calculateReturnedTiles sorts
// them), so a blank comes first.
func challengeResultLine(valid bool, returnedTiles string) string {
	if valid {
		return "Challenged play was valid"
	}
	if returnedTiles == "" {
		return "Play was challenged off the board!"
	}
	return "Play was challenged off the board! Returned tiles: " + returnedTiles
}

type chatAdder interface {
	AddChat(ctx context.Context, senderUsername, senderUID, msg, channel string,
		regulateChat bool) (*pb.ChatMessage, error)
}

// postChallengeResult stores a challenge's result line in both of the
// game's chats, the players' and the observers', so it is still there when a
// chat is loaded again. The line has no sender. It returns the events that
// show the line to whoever is in the game now, and whether both lines were
// stored. If one was not, no event goes out and the page shows the line on
// its own, as it did before the server posted it.
func postChallengeResult(ctx context.Context, chats chatAdder, gameID,
	line string) ([]*entity.EventWrapper, bool) {
	var evts []*entity.EventWrapper
	for _, c := range []struct {
		channel  string
		audience entity.EventAudienceType
	}{
		{"chat.game." + gameID, entity.AudGame},
		{"chat.gametv." + gameID, entity.AudGameTV},
	} {
		cm, err := chats.AddChat(ctx, "", "", line, c.channel, false)
		if err != nil {
			log.Err(err).Str("gameID", gameID).Str("channel", c.channel).
				Msg("challenge-result-chat-error")
			return nil, false
		}
		evt := entity.WrapEvent(cm, pb.MessageType_CHAT_MESSAGE)
		evt.AddAudience(c.audience, gameID)
		evts = append(evts, evt)
	}
	return evts, true
}

func handleChallenge(ctx context.Context, entGame *entity.Game, stores *stores.Stores,
	timeRemaining int, challengerID string) error {
	if entGame.ChallengeRule() == macondopb.ChallengeRule_VOID {
		// The front-end shouldn't even show the button.
		return errors.New("challenges not acceptable in void")
	}
	// Only the play immediately before can be challenged. This can't be left to
	// macondo: a game it rebuilds from history keeps the last play's words
	// through a pass or an exchange, and every game is rebuilt on every event,
	// so it would rule on a play from two turns ago.
	if !lastEventIsPlay(entGame.Game.History()) {
		return errChallengeNotLastPlay
	}
	numEvts := len(entGame.Game.History().Events)
	// curTurn := entGame.Game.Turn()
	shadow := beginChallengeShadow(ctx, entGame, timeRemaining)

	var returnedTiles string
	var err error
	if numEvts > 0 {
		// this must be done before ChallengeEvent irreversibly modifies the history
		lastEvent := entGame.Game.LastEvent()
		numPlayers := entGame.Game.NumPlayers() // if this is always 2, we can just do PlayerOnTurn() ^ 1
		cfg, err := config.Ctx(ctx)
		if err != nil {
			return err
		}
		returnedTiles, err = calculateReturnedTiles(cfg,
			entGame.Game.Rules().LetterDistributionName(),
			entGame.Game.History().LastKnownRacks[(entGame.Game.PlayerOnTurn()+numPlayers-1)%numPlayers],
			lastEvent.Rack, lastEvent.PlayedTiles)
		if err != nil {
			return err
		}
	}

	var valid bool
	if entGame.Referee != nil {
		valid, returnedTiles, err = refereeChallenge(ctx, entGame, timeRemaining)
		if err != nil {
			return err
		}
	} else {
		valid, err = entGame.Game.ChallengeEvent(0, timeRemaining)
		if err != nil {
			shadow.challenged(entGame, numEvts, false, "", err)
			return err
		}
		if valid {
			returnedTiles = ""
		}
		shadow.challenged(entGame, numEvts, valid, returnedTiles, nil)
	}
	resultEvent := &pb.ServerChallengeResultEvent{
		Valid:         valid,
		ChallengeRule: entGame.ChallengeRule(),
		Challenger:    challengerID,
		ReturnedTiles: returnedTiles,
	}
	var chatLines []*entity.EventWrapper
	chatLines, resultEvent.PostedToChat = postChallengeResult(ctx, stores.ChatStore,
		entGame.GameID(), challengeResultLine(valid, returnedTiles))
	evt := entity.WrapEvent(resultEvent, pb.MessageType_SERVER_CHALLENGE_RESULT_EVENT)
	evt.AddAudience(entity.AudGame, entGame.GameID())
	evt.AddAudience(entity.AudGameTV, entGame.GameID())
	entGame.SendChange(ctx, evt)
	for _, line := range chatLines {
		entGame.SendChange(ctx, line)
	}

	newEvts := entGame.Game.History().Events

	for eidx := numEvts; eidx < len(newEvts); eidx++ {
		sge := &pb.ServerGameplayEvent{
			Event:         newEvts[eidx],
			GameId:        entGame.GameID(),
			TimeRemaining: int32(newEvts[eidx].MillisRemaining),
			Playing:       entGame.Game.Playing(),
			// Does the user id matter?
		}
		// Handle this special case. If an unsuccessful challenge turn loss
		// was added, we are not handling time increment properly.
		// This is because macondo adds this move automatically without
		// knowing anything about timers. So we must edit the event a little bit.
		if sge.Event.Type == macondopb.GameEvent_UNSUCCESSFUL_CHALLENGE_TURN_LOSS {
			// This is a bit of a hack. Temporarily set the onTurn to the
			// player who made the challenge so we can record their time
			// of move.
			onTurn := entGame.PlayerOnTurn()
			entGame.SetPlayerOnTurn(1 - onTurn)
			entGame.RecordTimeOfMove(1 - onTurn)
			// Then set the player on turn back.
			entGame.SetPlayerOnTurn(onTurn)
			// Set the time remaining to the actual time remaining that was
			// calculated by RecordTimeOfMove for the relevant player.
			sge.TimeRemaining = int32(entGame.Timers.TimeRemaining[1-onTurn])
		}

		evt = entity.WrapEvent(sge, pb.MessageType_SERVER_GAMEPLAY_EVENT)
		evt.AddAudience(entity.AudGameTV, entGame.GameID())
		for _, uid := range players(entGame) {
			evt.AddAudience(entity.AudUser, uid+".game."+entGame.GameID())
		}
		entGame.SendChange(ctx, evt)
	}
	if cfg, cfgErr := config.Ctx(ctx); cfgErr == nil && cfg.DualWriteTurns {
		if dwtErr := stores.GameStore.StageTurns(entGame, numEvts, newEvts[numEvts:]); dwtErr != nil {
			log.Err(dwtErr).Str("gameID", entGame.GameID()).Msg("dual-write-turns-error-challenge")
		}
	}

	if entGame.Game.Playing() == macondopb.PlayState_GAME_OVER {
		if entGame.ChallengeRule() == macondopb.ChallengeRule_TRIPLE {
			entGame.SetGameEndReason(pb.GameEndReason_TRIPLE_CHALLENGE)
			// Player may have accrued overtime penalties before challenging.
			onTurn := entGame.PlayerOnTurn()
			entGame.RecordTimeOfMove(onTurn)
			winner := int(entGame.History().Winner)
			entGame.SetWinnerIdx(winner)
			entGame.SetLoserIdx(1 - winner)
		}
		err = performEndgameDuties(ctx, entGame, stores)
		if err != nil {
			return err
		}
	} else {
		// For correspondence games, save to DB BEFORE potentially sending bot request
		// to prevent race condition where bot response loads stale state from DB.
		// HandleEvent will skip the save for correspondence games to avoid double-saving.
		if entGame.IsCorrespondence() {
			if err := stores.GameStore.Set(ctx, entGame); err != nil {
				log.Err(err).Str("gid", entGame.GameID()).Msg("error-saving-before-bot-request")
				return err
			}
		}
		return PotentiallySendBotMoveRequest(ctx, stores.UserStore, entGame)
	}

	return nil
}

func PlayMove(ctx context.Context,
	entGame *entity.Game,
	stores *stores.Stores,
	userID string, onTurn,
	timeRemaining int,
	m *move.Move) error {

	log := zerolog.Ctx(ctx)

	log.Debug().Msg("validating")

	// xwordgame decides this game (XWORDGAME_REFEREE): a bot's move arrives
	// as a macondo move, and is asked of xwordgame as is. A challenge goes on
	// to handleChallenge, which decides it with xwordgame too.
	if entGame.Referee != nil && m.Action() != move.MoveTypeChallenge {
		xm, err := xwordbridge.MoveFromMacondo(m)
		if err != nil {
			return err
		}
		return playRefereeMove(ctx, entGame, stores, userID, onTurn, timeRemaining, xm)
	}

	// A challenge is shadowed in handleChallenge, where it is decided.
	var shadow *refShadow
	if m.Action() != move.MoveTypeChallenge {
		shadow = beginMoveShadow(ctx, entGame, m, timeRemaining)
	}

	_, err := entGame.Game.ValidateMove(m)
	if err != nil {
		shadow.rejected(err)
		// Invalid-word plays (VOID challenge rule) form legal words on the board but
		// fail lexicon validation. FormedWords succeeds only for a geometrically legal
		// tile play, so a successful call here — after ValidateMove failed — uniquely
		// identifies the invalid-words case. Log all words (valid + invalid) plus the
		// game ID for analysis. The error returned to the client is unchanged.
		if m.Action() == move.MoveTypePlay {
			if formed, fwErr := entGame.Board().FormedWords(m); fwErr == nil && len(formed) > 0 {
				words := make([]string, len(formed))
				for i, w := range formed {
					words[i] = w.UserVisible(entGame.Alphabet())
				}
				log.Info().
					Str("gameID", entGame.GameID()).
					Str("userID", userID).
					Strs("words", words).
					Err(err).
					Msg("invalid-word-play")
			}
		}
		return err
	}
	// This cannot be deferred, because if performEndgameDuties expires the game this would unexpire it.
	// But we are not doing this every turn, because at start of game we already set a very long expiry.
	//entGame.SendChange(entGame.NewActiveGameEntry(true))

	if m.Action() == move.MoveTypeChallenge {
		// Handle in another way
		return handleChallenge(ctx, entGame, stores, timeRemaining, userID)
	}

	oldTurnLength := len(entGame.Game.History().Events)

	// Don't back up the move, but add to history
	log.Debug().Msg("playing the move")
	// Register time BEFORE playing the move, so the turn doesn't switch.
	entGame.RecordTimeOfMove(onTurn)
	err = entGame.Game.PlayMove(m, true, timeRemaining)
	if err != nil {
		shadow.rejected(err)
		return err
	}
	shadow.played(entGame, oldTurnLength)
	return afterMove(ctx, entGame, stores, userID, onTurn, oldTurnLength)
}

// afterMove does what follows a tile play, pass or exchange, whichever engine
// decided it: it writes the move's events (from oldTurnLength on) to the turn
// rows, sends them to the players and observers, and ends the game or asks a
// bot to move.
func afterMove(ctx context.Context, entGame *entity.Game, stores *stores.Stores,
	userID string, onTurn, oldTurnLength int) error {

	log := zerolog.Ctx(ctx)

	// Get the turn(s) that we _just_ appended to the history
	turns := entGame.Game.History().Events[oldTurnLength:]
	if len(turns) > 1 {
		// This happens with six zeroes for example.
		log.Debug().Msg("more than one turn appended")
	}
	if cfg, cfgErr := config.Ctx(ctx); cfgErr == nil && cfg.DualWriteTurns {
		if dwtErr := stores.GameStore.StageTurns(entGame, oldTurnLength, turns); dwtErr != nil {
			log.Err(dwtErr).Str("gameID", entGame.GameID()).Msg("dual-write-turns-error")
		}
	}
	// Create a set of ServerGameplayEvents to send back.
	log.Debug().Interface("turns", turns).Msg("sending turns back")
	evts := []*pb.ServerGameplayEvent{}

	for _, evt := range turns {
		sge := &pb.ServerGameplayEvent{}
		sge.Event = evt
		sge.GameId = entGame.GameID()
		// note that `onTurn` is correct as it was saved up there before
		// we played the turn.
		sge.TimeRemaining = int32(entGame.TimeRemaining(onTurn))
		sge.NewRack = entGame.Game.RackLettersFor(onTurn)
		sge.Playing = entGame.Game.Playing()
		sge.UserId = userID
		// Set time bank for the player who just moved (for correspondence/league games)
		if len(entGame.Timers.TimeBank) > onTurn {
			sge.TimeBank = int32(entGame.Timers.TimeBank[onTurn])
		}
		evts = append(evts, sge)
	}

	// Since the move was successful, we assume the user gameplay event is valid.
	// Send the server change event.
	playing := entGame.Game.Playing()
	players := players(entGame)
	censorForTV := playing != macondopb.PlayState_GAME_OVER &&
		shouldCensorRacksForViewers(ctx, entGame, stores)
	for _, sge := range evts {
		if censorForTV {
			// Split into two events: full for players, censored for spectators.
			playerWrapped := entity.WrapEvent(sge, pb.MessageType_SERVER_GAMEPLAY_EVENT)
			for _, p := range players {
				playerWrapped.AddAudience(entity.AudUser, p+".game."+entGame.GameID())
			}
			entGame.SendChange(ctx, playerWrapped)

			c := proto.Clone(sge).(*pb.ServerGameplayEvent)
			entity.CensorRacks(c)
			tvWrapped := entity.WrapEvent(c, pb.MessageType_SERVER_GAMEPLAY_EVENT)
			tvWrapped.AddAudience(entity.AudGameTV, entGame.GameID())
			entGame.SendChange(ctx, tvWrapped)
		} else {
			// Public game: single event with both audiences.
			wrapped := entity.WrapEvent(sge, pb.MessageType_SERVER_GAMEPLAY_EVENT)
			wrapped.AddAudience(entity.AudGameTV, entGame.GameID())
			for _, p := range players {
				wrapped.AddAudience(entity.AudUser, p+".game."+entGame.GameID())
			}
			entGame.SendChange(ctx, wrapped)
		}
	}
	if playing == macondopb.PlayState_GAME_OVER {
		if err := performEndgameDuties(ctx, entGame, stores); err != nil {
			return err
		}
	} else {
		// For correspondence games, save to DB BEFORE potentially sending bot request
		// to prevent race condition where bot response loads stale state from DB.
		// HandleEvent will skip the save for correspondence games to avoid double-saving.
		if entGame.IsCorrespondence() {
			if err := stores.GameStore.Set(ctx, entGame); err != nil {
				log.Err(err).Str("gid", entGame.GameID()).Msg("error-saving-before-bot-request")
				return err
			}
		}
		return PotentiallySendBotMoveRequest(ctx, stores.UserStore, entGame)
	}

	return nil
}

// HandleEvent handles a gameplay event from the socket
func HandleEvent(ctx context.Context, stores *stores.Stores, userID string, cge *pb.ClientGameplayEvent) (*entity.Game, error) {
	tracer := otel.Tracer("gameplay")
	ctx, span := tracer.Start(ctx, "gameplay.HandleEvent",
		trace.WithAttributes(
			attribute.String("game.id", cge.GameId),
			attribute.String("user.id", userID),
			attribute.String("event.type", cge.Type.String()),
		),
	)
	defer span.End()

	// Taken before the load, not after: a move is load-modify-save, and if the
	// position is read outside the lock then two servers can read the same one,
	// each play onto it, and each save -- the second silently discarding the
	// first. Every Get returns a fresh copy, so this lock is also the only
	// thing keeping two goroutines on the same server apart.
	gameLock, err := stores.GameStore.LockGame(ctx, cge.GameId)
	if err != nil {
		log.Err(err).Str("gid", cge.GameId).Msg("handle-event-lock-failed")
		return nil, err
	}
	defer gameLock.Unlock(ctx)

	entGame, err := stores.GameStore.Get(ctx, cge.GameId)
	if err != nil {
		log.Err(err).Str("gid", cge.GameId).Msg("handle-event-get-game-failed")
		return nil, err
	}

	log := zerolog.Ctx(ctx).With().Str("gameID", entGame.GameID()).Logger()
	return handleEventAfterLockingGame(log.WithContext(ctx), stores, userID, cge, entGame)
}

// Assume entGame is already locked.
func handleEventAfterLockingGame(ctx context.Context, stores *stores.Stores, userID string, cge *pb.ClientGameplayEvent,
	entGame *entity.Game) (*entity.Game, error) {

	log := zerolog.Ctx(ctx)

	if entGame.Game.Playing() == macondopb.PlayState_GAME_OVER {
		return entGame, errGameNotActive
	}
	onTurn := entGame.Game.PlayerOnTurn()

	// Ensure that it is actually the correct player's turn
	if cge.Type != pb.ClientGameplayEvent_RESIGN && entGame.Game.PlayerIDOnTurn() != userID {
		log.Info().Interface("client-event", cge).Msg("not on turn")
		return entGame, errNotOnTurn
	}
	timeRemaining := entGame.TimeRemaining(onTurn)
	log.Debug().Interface("cge", cge).Int("time-remaining", timeRemaining).Msg("handle-gameplay-event")
	// Check that we didn't run out of time.
	// Allow auto-passing.
	if !(entGame.Game.Playing() == macondopb.PlayState_WAITING_FOR_FINAL_PASS &&
		cge.Type == pb.ClientGameplayEvent_PASS) &&
		entGame.TimeRanOut(onTurn) {
		// Game is over!
		log.Debug().Msg("got-move-too-late")

		// If an ending game gets "challenge" just before "timed out",
		// ignore the challenge, pass instead.
		if entGame.Game.Playing() == macondopb.PlayState_WAITING_FOR_FINAL_PASS {
			log.Debug().Msg("timed out, so passing instead of processing the submitted move")
			ctx = withTimeoutPass(ctx)
			cge = &pb.ClientGameplayEvent{
				Type:   pb.ClientGameplayEvent_PASS,
				GameId: cge.GameId,
			}
		} else {
			// Basically skip to the bottom and exit.
			return entGame, setTimedOut(ctx, entGame, onTurn, stores)
		}
	}

	if cge.Type == pb.ClientGameplayEvent_EXCHANGE {
		// Exchanges are a small fraction of moves, so this is cheap to log
		// unconditionally -- and when a player reports that the wrong tiles
		// went back into the bag, this is the only record of what their client
		// actually submitted, as opposed to what we ended up recording.
		log.Info().
			Str("gid", cge.GameId).
			Str("userID", userID).
			Str("rack", entGame.Game.RackLettersFor(onTurn)).
			Str("tiles", cge.Tiles).
			Hex("machine-letters", cge.MachineLetters).
			Msg("exchange-requested")
	}

	log.Debug().Msg("going to turn into a macondo gameevent")

	// Turn the event into a macondo GameEvent.
	if cge.Type == pb.ClientGameplayEvent_RESIGN {
		entGame.SetGameEndReason(pb.GameEndReason_RESIGNED)
		// Player may have accrued overtime penalties before resigning.
		entGame.RecordTimeOfMove(onTurn)
		winner := 1 - onTurn
		// If opponent is the one who resigned, current player wins.
		if entGame.Game.PlayerIDOnTurn() != userID {
			winner = onTurn
		}
		entGame.History().Winner = int32(winner)
		entGame.SetWinnerIdx(winner)
		entGame.SetLoserIdx(1 - winner)
		err := performEndgameDuties(ctx, entGame, stores)
		if err != nil {
			return entGame, err
		}
	} else {
		if ref := entGame.Referee; ref != nil && cge.Type != pb.ClientGameplayEvent_CHALLENGE_PLAY {
			// xwordgame decides this game: it parses the client's move too.
			xm, err := xwordbridge.MoveFromClient(ref.State, cge, ref.Rules.LetterDistribution.TileMapping())
			if err != nil {
				return entGame, err
			}
			if err := playRefereeMove(ctx, entGame, stores, userID, onTurn, timeRemaining, xm); err != nil {
				return entGame, err
			}
		} else {
			m, err := clientEventToMove(cge, &entGame.Game)
			if err != nil {
				shadowUnparsedMove(ctx, entGame, cge, err)
				return entGame, err
			}

			err = PlayMove(withClientEvent(ctx, cge), entGame, stores, userID, onTurn, timeRemaining, m)
			if err != nil {
				return entGame, err
			}
		}
	}
	// If the game hasn't ended yet, save it to the store. If it HAS ended,
	// it was already saved to the store somewhere above (in performEndgameDuties)
	// and we don't want to save it again as it will reload it into the cache.
	// For correspondence games, PlayMove already saved before sending bot request,
	// so we skip the save here to avoid double-saving.
	if entGame.GameEndReason == pb.GameEndReason_NONE {

		// Since we processed a game event, we should cancel any outstanding
		// game meta events.
		lastMeta := entity.LastOutstandingMetaRequest(entGame.MetaEvents.Events, "", entGame.TimerModule().Now())
		if lastMeta != nil {
			err := cancelMetaEvent(ctx, entGame, lastMeta)
			if err != nil {
				return entGame, err
			}
		}

		if !entGame.IsCorrespondence() {
			if err := stores.GameStore.Set(ctx, entGame); err != nil {
				log.Err(err).Msg("error-saving")
				return entGame, err
			}
		}

		// For correspondence games, send real-time update with new playerOnTurn
		if entGame.IsCorrespondence() && entGame.Game.Playing() != macondopb.PlayState_GAME_OVER {
			metadata, err := stores.GameStore.GetMetadata(ctx, entGame.GameID())
			if err != nil {
				log.Err(err).Msg("error-getting-metadata-for-correspondence-update")
			} else {
				// GetMetadata returns final-scores/no-turn data, which is blank
				// mid-game. Populate the live fields the lobby list needs (whose
				// turn, current scores, time bank) so the update doesn't wipe them
				// on the client. Mirrors ListActiveCorrespondenceForUser.
				playerOnTurn := uint32(entGame.Game.PlayerOnTurn())
				metadata.PlayerOnTurn = &playerOnTurn
				metadata.Scores = []int32{
					int32(entGame.Game.PointsFor(0)),
					int32(entGame.Game.PointsFor(1)),
				}
				// Clone: the payload is serialized downstream (async), while the
				// live game's TimeBank slice is mutated in place on later turns.
				metadata.TimeBank = slices.Clone(entGame.Timers.TimeBank)

				// Send updated game info to both players
				wrapped := entity.WrapEvent(metadata, pb.MessageType_ONGOING_GAME_EVENT)
				players := players(entGame)
				for _, p := range players {
					wrapped.AddAudience(entity.AudUser, p)
				}
				entGame.SendChange(ctx, wrapped)
			}
			// A league game's page shows its live score and whose turn it is.
			sendLeagueGameUpdated(ctx, entGame, false)
			pushTurn(ctx, entGame, stores, userID)
		}

	}
	return entGame, nil
}

// TimedOut gets called when the client thinks the user's time ran out. We
// verify that that is actually the case.
func TimedOut(ctx context.Context, stores *stores.Stores, timedout string, gameID string) error {
	// XXX: VERIFY THAT THE GAME ID is the client's current game!!
	// Note: we can get this event multiple times; the opponent and the player on turn
	// both send it.
	tracer := otel.Tracer("gameplay")
	ctx, span := tracer.Start(ctx, "gameplay.TimedOut",
		trace.WithAttributes(
			attribute.String("game.id", gameID),
			attribute.String("user.id", timedout),
		),
	)
	defer span.End()

	log.Debug().Str("timedout", timedout).Msg("got-timed-out")

	// Serialize against any concurrent move on this game, on any app server.
	gameLock, err := stores.GameStore.LockGame(ctx, gameID)
	if err != nil {
		log.Err(err).Str("gid", gameID).Msg("timed-out-lock-failed")
		return err
	}
	defer gameLock.Unlock(ctx)

	entGame, err := stores.GameStore.Get(ctx, gameID)
	if err != nil {
		log.Err(err).Str("gid", gameID).Msg("timed-out-get-game-failed")
		return err
	}
	if entGame.Game.Playing() == macondopb.PlayState_GAME_OVER {
		log.Debug().Msg("game not active anymore.")
		return nil
	}
	onTurn := entGame.Game.PlayerOnTurn()

	// Ensure that it is actually the correct player's turn
	if entGame.Game.PlayerIDOnTurn() != timedout {
		return errNotOnTurn
	}
	if !entGame.TimeRanOut(onTurn) {
		log.Error().Str("gid", gameID).Int("TimeRemaining", entGame.TimeRemaining(onTurn)).
			Int("onturn", onTurn).Msg("time-didnt-run-out")
		return errTimeDidntRunOut
	}
	// Ok, the time did run out after all.

	// If opponent played out, auto-pass instead of forfeiting.
	if entGame.Game.Playing() == macondopb.PlayState_WAITING_FOR_FINAL_PASS {
		log.Debug().Msg("timed out, so auto-passing instead of forfeiting")
		_, err = handleEventAfterLockingGame(withTimeoutPass(ctx), stores,
			entGame.Game.PlayerIDOnTurn(), &pb.ClientGameplayEvent{
				Type:   pb.ClientGameplayEvent_PASS,
				GameId: gameID,
			}, entGame)
		return err
	}

	return setTimedOut(ctx, entGame, onTurn, stores)
}

// addToProfileStats returns a player's profile stats in a variant with a
// game's stats added; profileStats is what they had before, nil if none.
func addToProfileStats(userID string, profileStats, gameStats *entity.Stats) (*entity.Stats, error) {
	newStats := stats.InstantiateNewStats(userID, "")
	if profileStats == nil {
		// The second user ID does not matter; this is the per user stat.
		profileStats = stats.InstantiateNewStats(userID, "")
	}
	if err := stats.AddStats(newStats, profileStats); err != nil {
		return nil, err
	}
	if err := stats.AddStats(newStats, gameStats); err != nil {
		return nil, err
	}
	return newStats, nil
}

// PotentiallySendBotMoveRequest sends a request to the internal Macondo bot to move if user on turn is a bot.
// shouldCensorRacksForViewers returns true if spectators should not see
// player racks. This applies to correspondence games, league games, and
// tournament games with private analysis enabled.
func shouldCensorRacksForViewers(ctx context.Context, g *entity.Game, s *stores.Stores) bool {
	if g.IsCorrespondence() || g.LeagueID != nil {
		return true
	}
	if g.TournamentData != nil && g.TournamentData.Id != "" && s.TournamentStore != nil {
		private, err := s.TournamentStore.PrivateAnalysis(ctx, g.TournamentData.Id)
		if err != nil {
			// Can't verify tournament settings — censor to be safe.
			return true
		}
		return private
	}
	return false
}

func PotentiallySendBotMoveRequest(ctx context.Context, userStore user.Store, g *entity.Game) error {
	// Only the bot flag is needed. Loading the whole user would also load
	// the profile, and a bot's stats are hundreds of KB of JSON.
	isBot, err := userStore.IsBot(ctx, g.PlayerIDOnTurn())
	if err != nil {
		return err
	}

	if !isBot {
		return nil
	}

	evt := proto.Clone(&macondopb.BotRequest{
		GameHistory:     g.History(),
		BotType:         g.GameReq.BotType,
		MillisRemaining: int32(g.TimeRemaining(g.PlayerOnTurn())),
	}).(*macondopb.BotRequest)
	setBotRequestID(evt, BotRequestID(g))
	// message type doesn't matter here; we're going to make sure
	// this doesn't get serialized with a message type.
	wrapped := entity.WrapEvent(evt, 0)
	wrapped.SetAudience(entity.AudBotCommands)
	// serialize without any length/type headers! This message is meant to
	// go straight to a bot. See bus.go  `case msg := <-b.gameEventChan:`
	wrapped.SetSerializationProtocol(entity.EvtSerializationProto)
	g.SendChange(ctx, wrapped)

	return nil
}
