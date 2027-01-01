import React, {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";

import { LobbyState, LobbyReducer } from "./reducers/lobby_reducer";
import { Action } from "../actions/actions";
import {
  GameState,
  pushTurns,
  startingGameState,
  GameReducer,
} from "./reducers/game_reducer";
import { ClockController, Times, Millis } from "./timer_controller";
import {
  ChatEntityObj,
  ChatEntityType,
  indexToPlayerOrder,
  PlayerOrder,
  PresenceEntity,
  randomID,
  sortTiles,
} from "./constants";
import { PoolFormatType } from "../constants/pool_formats";
import { LoginState, LoginStateReducer } from "./login_state";
import {
  EphemeralTile,
  MachineLetter,
  PlayedTiles,
  PlayerOfTiles,
} from "../utils/cwgame/common";
import { ChatMessage } from "../gen/api/proto/ipc/chat_pb";
import { ActiveChatChannels } from "../gen/api/proto/user_service/user_service_pb";
import { mergeChatHistory } from "../chat/chat_history";
import { isMessageID } from "../chat/use_chat_history";
import {
  defaultTournamentState,
  TournamentReducer,
  TournamentState,
} from "./reducers/tournament_reducer";
import { MetaEventState, MetaStates } from "./meta_game_events";
import {
  StandardEnglishAlphabet,
  machineWordToRunes,
  rackToMachineWord,
  runesToMachineWord,
} from "../constants/alphabets";
import {
  SeekRequest,
  SeekRequestSchema,
} from "../gen/api/proto/ipc/omgseeks_pb";
import { ServerChallengeResultEvent } from "../gen/api/proto/ipc/omgwords_pb";
import { message } from "antd";
import {
  GameEvent,
  GameEvent_Type,
  PlayState,
} from "../gen/api/proto/vendored/macondo/macondo_pb";
import { create } from "@bufbuild/protobuf";
import { calculateHistoricalTimeBanks } from "../utils/time_bank_calculator";
import { otherRackAfter } from "../gameroom/what_if";

// The most entries the chat keeps: pages of history scrolled through, the
// live messages and the notices posted in.
const MaxChatLength = 1000;

const defaultTimerContext = {
  p0: 0,
  p1: 0,
  activePlayer: "p0" as PlayerOrder,
  lastUpdate: 0,
};

const defaultFunction = () => {};

// Functions and data to deal with the global store.

type ContextMatchStoreData = {
  handleContextMatches: Array<(s: string) => void>;
  addHandleContextMatch: (x: (s: string) => void) => void;
  removeHandleContextMatch: (x: (s: string) => void) => void;
};

type LobbyStoreData = {
  lobbyContext: LobbyState;
  dispatchLobbyContext: (action: Action) => void;
  // For socket messages: applied with the others queued within
  // LOBBY_QUEUE_MS, in order.
  queueLobbyAction: (action: Action) => void;
};

// Each lobby update redraws the lobby's game lists, so a burst of socket
// messages (many seeks arriving at once) redrew them once per message and
// kept the page busy for as long as the burst, with a new game's redirect
// waiting behind it. Queued updates are applied together instead.
export const LOBBY_QUEUE_MS = 100;

type LoginStateStoreData = {
  loginState: LoginState;
  dispatchLoginState: (action: Action) => void;
};

type LagStoreData = {
  currentLagMs: number;
  setCurrentLagMs: React.Dispatch<React.SetStateAction<number>>;
};

type ExcludedPlayersStoreData = {
  excludedPlayers: Set<string>;
  setExcludedPlayers: React.Dispatch<React.SetStateAction<Set<string>>>;
  // the subset of excludedPlayers that we blocked ourselves (the rest blocked us)
  blockedPlayers: Set<string>;
  setBlockedPlayers: React.Dispatch<React.SetStateAction<Set<string>>>;
  excludedPlayersFetched: boolean;
  setExcludedPlayersFetched: React.Dispatch<React.SetStateAction<boolean>>;
  pendingBlockRefresh: boolean;
  setPendingBlockRefresh: React.Dispatch<React.SetStateAction<boolean>>;
};

export type FriendUser = {
  username: string;
  uuid: string;
  channel: string[];
};

type FriendsStoreData = {
  friends: { [uuid: string]: FriendUser };
  setFriends: React.Dispatch<
    React.SetStateAction<{ [uuid: string]: FriendUser }>
  >;
  pendingFriendsRefresh: boolean;
  setPendingFriendsRefresh: React.Dispatch<React.SetStateAction<boolean>>;
};

type ModeratorsStoreData = {
  moderators: Set<string>;
  setModerators: React.Dispatch<React.SetStateAction<Set<string>>>;
  admins: Set<string>;
  setAdmins: React.Dispatch<React.SetStateAction<Set<string>>>;
};

type ChallengeResultEventStoreData = {
  challengeResultEvent: (sge: ServerChallengeResultEvent) => void;
};

type GameMetaEventStoreData = {
  gameMetaEventContext: MetaEventState;
  setGameMetaEventContext: React.Dispatch<React.SetStateAction<MetaEventState>>;
};

type GameContextStoreData = {
  gameContext: GameState;
  dispatchGameContext: (action: Action) => void;
};

type ChatStoreData = {
  addChat: (chat: ChatEntityObj) => void;
  addChats: (chats: Array<ChatEntityObj>) => void;
  clearChat: () => void;
  deleteChat: (id: string, channel: string) => void;
  mergeChats: (history: Array<ChatEntityObj>, channel: string) => void;
  // Puts a page of a channel's history, loaded while scrolling, where its
  // messages go.
  insertChats: (page: Array<ChatEntityObj>, channel: string) => void;
  // Drops a channel's messages older than before, or newer than after (IDs),
  // as the history the chat shows moves on.
  trimChats: (
    channel: string,
    bounds: { before?: string; after?: string },
  ) => void;
  chat: Array<ChatEntityObj>;
  chatChannels: ActiveChatChannels | undefined;
  chatGeneration: number;
  currentChatChannel: string;
  setCurrentChatChannel: (channel: string) => void;
  setChatChannels: React.Dispatch<
    React.SetStateAction<ActiveChatChannels | undefined>
  >;
  // a chat message the server refused, back for its sender's box
  refusedChat: ChatMessage | undefined;
  setRefusedChat: (chat: ChatMessage | undefined) => void;
};

type PresenceStoreData = {
  setPresence: (presence: PresenceEntity) => void;
  addPresences: (presences: Array<PresenceEntity>) => void;
  presences: Array<PresenceEntity>;
};

type TournamentStoreData = {
  tournamentContext: TournamentState;
  dispatchTournamentContext: (action: Action) => void;
};

type GameEndMessageStoreData = {
  // This variable is set when the game just ended.
  gameEndMessage: string;
  setGameEndMessage: React.Dispatch<React.SetStateAction<string>>;
};

type RematchRequestStoreData = {
  rematchRequest: SeekRequest;
  setRematchRequest: React.Dispatch<React.SetStateAction<SeekRequest>>;
};

type TimerStoreData = {
  // initClockController: (
  //   ghr: GameHistoryRefresher,
  //   onTimeout: () => void
  // ) => void;
  stopClock: () => void;
  // setClock: (sge: ServerGameplayEvent, delay: Centis) => void;
  timerContext: Times;
  pTimedOut: PlayerOrder | undefined;
  setPTimedOut: (p: PlayerOrder | undefined) => void;
};

// PlacedTilesBoard is the board placedTiles goes on when that is not the
// game's own: the game's, with the moves that come before the placed move in
// an analysis line played on it, shown the way the game shows a played move.
// It holds only while placedTiles is still the set it was made with.
export type PlacedTilesBoard = {
  placedTiles: Set<EphemeralTile>;
  letters: Array<MachineLetter>;
  lastPlayedTiles: PlayedTiles;
  playerOfTileAt: PlayerOfTiles;
};

type TentativePlayData = {
  placedTilesTempScore: number | undefined;
  placedTiles: Set<EphemeralTile>;
  placedTilesBoard: PlacedTilesBoard | undefined;
  displayedRack: Array<MachineLetter>;
  blindfoldCommand: string;
  blindfoldUseNPA: boolean;
  pendingExchangeTiles: Array<MachineLetter> | null;
  setPlacedTilesTempScore: (s: number | undefined) => void;
  setPlacedTiles: (t: Set<EphemeralTile>) => void;
  setPlacedTilesBoard: (b: PlacedTilesBoard | undefined) => void;
  setDisplayedRack: (l: Array<MachineLetter>) => void;
  setBlindfoldCommand: (l: string) => void;
  setBlindfoldUseNPA: (l: boolean) => void;
  setPendingExchangeTiles: (t: Array<MachineLetter> | null) => void;
};

type PoolFormatStoreData = {
  poolFormat: PoolFormatType;
  setPoolFormat: (format: PoolFormatType) => void;
};

type ExamineStoreData = {
  isExamining: boolean;
  examinedTurn: number;
  freshExamineSignal: number; // increments on first-ever Analyze click on a finished game
  handleExamineStart: (gameDone?: boolean) => void;
  handleExamineEnd: () => void;
  handleExamineFirst: () => void;
  handleExaminePrev: () => void;
  handleExamineNext: () => void;
  handleExamineLast: () => void;
  handleExamineGoTo: (x: number) => void;
  handleExamineDisableShortcuts: () => void;
  addHandleExaminer: (x: () => void) => void;
  removeHandleExaminer: (x: () => void) => void;
  doneButtonRef: React.MutableRefObject<HTMLButtonElement | null>;
  // a player examining their own game in play: its running clock, and the
  // card on turn, stay the game's
  runningClockKept: boolean;
  // moves made up on top of the turn examined, as events, replayed after it
  // into the position examined; a move of the game, or another turn
  // examined, lets them go
  whatIf: Array<GameEvent>;
  // a move's events, and the tiles the mover draws after it, if any
  playWhatIf: (events: Array<GameEvent>, drew?: Array<MachineLetter>) => void;
  // a player's rack set by hand, taken back as a move made up is
  setRackWhatIf: (player: number, rack: Array<MachineLetter>) => void;
  // the steps made up, moves and racks set
  whatIfSteps: number;
  takeBackWhatIf: () => void;
  clearWhatIf: () => void;
};

const defaultGameState = startingGameState(StandardEnglishAlphabet, [], "");

// This is annoying, but we have to add a default for everything in this
// declaration. Declaring it as a Partial<StoreData> breaks things elsewhere.
// For context, these used to be a single StoreData that contained everything.

const ContextMatchContext = createContext<ContextMatchStoreData>({
  handleContextMatches: [],
  addHandleContextMatch: defaultFunction,
  removeHandleContextMatch: defaultFunction,
});

const LobbyContext = createContext<LobbyStoreData>({
  lobbyContext: {
    soughtGames: [],
    activeGames: [],
    correspondenceGames: [],
    correspondenceSeeks: [],
    matchRequests: [],
    profile: { ratings: {} },
    lobbyFilterByLexicon: localStorage.getItem("lobbyFilterByLexicon"),
  },
  dispatchLobbyContext: defaultFunction,
  queueLobbyAction: defaultFunction,
});

const LoginStateContext = createContext<LoginStateStoreData>({
  loginState: {
    username: "",
    userID: "",
    loggedIn: false,
    connectedToSocket: false,
    connID: "",
    path: "",
    permissions: [],
  },
  dispatchLoginState: defaultFunction,
});

const LagContext = createContext<LagStoreData>({
  currentLagMs: NaN,
  setCurrentLagMs: defaultFunction,
});

const TentativePlayContext = createContext<TentativePlayData>({
  placedTilesTempScore: undefined,
  placedTiles: new Set<EphemeralTile>(),
  placedTilesBoard: undefined,
  displayedRack: new Array<MachineLetter>(),
  blindfoldCommand: "",
  blindfoldUseNPA: false,
  pendingExchangeTiles: null,
  setPlacedTilesTempScore: defaultFunction,
  setPlacedTiles: defaultFunction,
  setPlacedTilesBoard: defaultFunction,
  setDisplayedRack: defaultFunction,
  setBlindfoldCommand: defaultFunction,
  setBlindfoldUseNPA: defaultFunction,
  setPendingExchangeTiles: defaultFunction,
});

const ExcludedPlayersContext = createContext<ExcludedPlayersStoreData>({
  // we do not see any messages from excludedPlayers
  excludedPlayers: new Set<string>(),
  setExcludedPlayers: defaultFunction,
  blockedPlayers: new Set<string>(),
  setBlockedPlayers: defaultFunction,
  excludedPlayersFetched: false,
  setExcludedPlayersFetched: defaultFunction,
  pendingBlockRefresh: false,
  setPendingBlockRefresh: defaultFunction,
});

const FriendsContext = createContext<FriendsStoreData>({
  friends: {},
  setFriends: defaultFunction,
  pendingFriendsRefresh: false,
  setPendingFriendsRefresh: defaultFunction,
});

const ModeratorsContext = createContext<ModeratorsStoreData>({
  // used for displaying mod status to other users, should not be trusted for actually granting powers
  moderators: new Set<string>(),
  setModerators: defaultFunction,
  admins: new Set<string>(),
  setAdmins: defaultFunction,
});

const ChallengeResultEventContext =
  createContext<ChallengeResultEventStoreData>({
    challengeResultEvent: defaultFunction,
  });

const GameMetaEventContext = createContext<GameMetaEventStoreData>({
  gameMetaEventContext: {
    curEvt: MetaStates.NO_ACTIVE_REQUEST,
    initialExpiry: 0,
    evtId: "",
    evtCreator: "",
    // timer: null,
  },
  setGameMetaEventContext: defaultFunction,
});

const [GameContextContext, ExaminableGameContextContext] = Array.from(
  new Array(2),
  () =>
    createContext<GameContextStoreData>({
      gameContext: defaultGameState,
      dispatchGameContext: defaultFunction,
    }),
);

const ChatContext = createContext<ChatStoreData>({
  addChat: defaultFunction,
  addChats: defaultFunction,
  clearChat: defaultFunction,
  chat: [],
  chatChannels: undefined,
  chatGeneration: 0,
  deleteChat: defaultFunction,
  mergeChats: defaultFunction,
  insertChats: defaultFunction,
  trimChats: defaultFunction,
  currentChatChannel: "",
  setCurrentChatChannel: defaultFunction,
  setChatChannels: defaultFunction,
  refusedChat: undefined,
  setRefusedChat: defaultFunction,
});

const PresenceContext = createContext<PresenceStoreData>({
  setPresence: defaultFunction,
  addPresences: defaultFunction,
  presences: new Array<PresenceEntity>(),
});

const TournamentContext = createContext<TournamentStoreData>({
  tournamentContext: defaultTournamentState,
  dispatchTournamentContext: defaultFunction,
});

const [GameEndMessageContext, ExaminableGameEndMessageContext] = Array.from(
  new Array(2),
  () =>
    createContext<GameEndMessageStoreData>({
      gameEndMessage: "",
      setGameEndMessage: defaultFunction,
    }),
);

const RematchRequestContext = createContext<RematchRequestStoreData>({
  rematchRequest: create(SeekRequestSchema, {}),
  setRematchRequest: defaultFunction,
});

const [TimerContext, ExaminableTimerContext] = Array.from(new Array(2), () =>
  createContext<TimerStoreData>({
    // initClockController: defaultFunction,
    stopClock: defaultFunction,
    // setClock: defaultFunction,
    timerContext: defaultTimerContext,
    pTimedOut: undefined,
    setPTimedOut: defaultFunction,
  }),
);

const PoolFormatContext = createContext<PoolFormatStoreData>({
  poolFormat: PoolFormatType.Alphabet,
  setPoolFormat: defaultFunction,
});

const ExamineContext = createContext<ExamineStoreData>({
  isExamining: false,
  examinedTurn: Infinity,
  freshExamineSignal: 0,
  handleExamineStart: defaultFunction,
  handleExamineEnd: defaultFunction,
  handleExamineFirst: defaultFunction,
  handleExaminePrev: defaultFunction,
  handleExamineNext: defaultFunction,
  handleExamineLast: defaultFunction,
  handleExamineGoTo: defaultFunction,
  handleExamineDisableShortcuts: defaultFunction,
  addHandleExaminer: defaultFunction,
  removeHandleExaminer: defaultFunction,
  doneButtonRef: { current: null },
  runningClockKept: false,
  whatIf: [],
  playWhatIf: defaultFunction,
  setRackWhatIf: defaultFunction,
  whatIfSteps: 0,
  takeBackWhatIf: defaultFunction,
  clearWhatIf: defaultFunction,
});

type Props = {
  children: React.ReactNode;
};

const gameStateInitializer = (
  clockController: React.MutableRefObject<ClockController | null>,
  onClockTick: (p: PlayerOrder, t: Millis) => void,
  onClockTimeout: (p: PlayerOrder) => void,
) => ({
  ...defaultGameState,
  clockController,
  onClockTick,
  onClockTimeout,
});

// Support for examining. Must be nested deeper than the Real Stuffs.

const doNothing = () => {}; // defaultFunction currently is the same as this.

// CSS selectors that should support Analyze shortcuts.
const WHERE_TO_ENABLE_EXAMINE_SHORTCUTS = [
  ".analyzer-card",
  ".analyzer-container",
  ".play-area",
];

// inputs that take no text, where a key stays a shortcut
const NOT_TEXT_INPUTS = new Set([
  "button",
  "checkbox",
  "radio",
  "range",
  "reset",
  "submit",
]);

// A player examining their own game in play keeps seeing its running clock.
export const keepsRunningClock = (
  isExamining: boolean,
  playState: number,
  playerIDs: Array<string>,
  userID: string,
) =>
  isExamining &&
  playState !== PlayState.GAME_OVER &&
  userID !== "" &&
  playerIDs.includes(userID);

// Otherwise examining shows each position's clock.
export const clockToShow = (
  isExamining: boolean,
  runningClockKept: boolean,
  examinedTimes: Times | undefined,
  liveTimes: Times,
): Times =>
  isExamining && !runningClockKept && examinedTimes ? examinedTimes : liveTimes;

// Whether a key pressed there is text, not a shortcut: a text box's, as the
// lab's boxes inside the analyzer are. The board's typing field is the
// board's, not a text box: its keys are the board's keys.
export const isTextEntry = (where: Element | null) =>
  where instanceof HTMLElement &&
  !where.classList.contains("board-typing-field") &&
  (where.isContentEditable ||
    (where instanceof HTMLInputElement && !NOT_TEXT_INPUTS.has(where.type)) ||
    where instanceof HTMLTextAreaElement);

const ExaminableStore = ({ children }: { children: React.ReactNode }) => {
  const gameContextStore = useGameContextStoreContext();
  const gameEndMessageStore = useGameEndMessageStoreContext();
  const timerStore = useTimerStoreContext();
  const { loginState } = useContext(LoginStateContext);
  const [shortcutsDisabled, setShortcutsDisabled] = useState(false);

  const shouldTrigger = useCallback(
    (where: Element | null) => {
      if (shortcutsDisabled) {
        return false;
      }
      if (isTextEntry(where)) return false;
      try {
        return (
          where &&
          WHERE_TO_ENABLE_EXAMINE_SHORTCUTS.some((selector) =>
            where.closest(selector),
          )
        );
      } catch {
        return false;
      }
    },
    [shortcutsDisabled],
  );

  const { gameContext } = gameContextStore;
  const numberOfTurns = gameContext.turns.length;
  const [isExamining, setIsExamining] = useState(false);
  const hasEverExaminedRef = useRef(false);
  const [freshExamineSignal, setFreshExamineSignal] = useState(0);
  const doneButtonRef = useRef<HTMLButtonElement | null>(null);
  const [examinedTurn, setExaminedTurnRaw] = useState(Infinity);
  const setExaminedTurn = useCallback(
    (x: ((x: number) => number) | number) => {
      // Check if shortcuts were working when setting the examined turn.
      if (doneButtonRef.current && shouldTrigger(document.activeElement)) {
        // If so, they should remain working after.
        setTimeout(() => {
          // Examining the last turn disables ">".
          // In Chrome the body becomes the activeElement.
          // In Firefox it is necessary to just check .disabled.
          const dae = document.activeElement;
          if (
            doneButtonRef.current &&
            ((dae as unknown as { disabled: boolean })?.disabled ||
              !shouldTrigger(dae))
          ) {
            // Focusing on the Done button reenables first/prev shortcuts.
            doneButtonRef.current.focus();
          }
        }, 0);
      }
      setExaminedTurnRaw(x);
    },
    [shouldTrigger],
  );
  const handleExamineStartUnconditionally = useCallback(
    (gameDone?: boolean) => {
      if (gameDone && !hasEverExaminedRef.current) {
        setExaminedTurn(0);
        setFreshExamineSignal((n) => n + 1);
      }
      hasEverExaminedRef.current = true;
      setIsExamining(true);
    },
    [setExaminedTurn],
  );
  const handleExamineEnd = useCallback(() => {
    setIsExamining(false);
  }, []);
  const handleExamineFirst = useCallback(() => {
    setExaminedTurn(0);
  }, [setExaminedTurn]);
  const handleExaminePrev = useCallback(() => {
    setExaminedTurn((x) => Math.max(Math.min(x, numberOfTurns) - 1, 0));
  }, [setExaminedTurn, numberOfTurns]);
  const handleExamineNext = useCallback(() => {
    setExaminedTurn((x) => (x >= numberOfTurns - 1 ? Infinity : x + 1));
  }, [setExaminedTurn, numberOfTurns]);
  const handleExamineLast = useCallback(() => {
    setExaminedTurn(Infinity);
  }, [setExaminedTurn]);
  const handleExamineGoTo = useCallback(
    (x: number) => {
      if (x >= numberOfTurns) {
        setExaminedTurn(Infinity);
      } else {
        setExaminedTurn(Math.max(Math.min(x, numberOfTurns), 0));
      }
    },
    [setExaminedTurn, numberOfTurns],
  );

  // Moves made up on top of the turn examined: each made as one or more
  // events (a play, and the points for going out) and the tiles the mover
  // draws after it, kept with the turn they were made on and the game's
  // length then, and let go once either differs.
  const [whatIfMade, setWhatIfMade] = useState<{
    base: number;
    turns: number;
    moves: Array<{
      events: Array<GameEvent>;
      drew: Array<MachineLetter>;
      // a rack set by hand instead of a move
      rack?: { player: number; tiles: Array<MachineLetter> };
    }>;
  }>({ base: NaN, turns: NaN, moves: [] });
  const whatIfMoves = useMemo(
    () =>
      isExamining &&
      whatIfMade.base === examinedTurn &&
      whatIfMade.turns === numberOfTurns
        ? whatIfMade.moves
        : [],
    [isExamining, whatIfMade, examinedTurn, numberOfTurns],
  );
  // Let go for good: back on their turn, or examining again, they are not
  // there anymore.
  useEffect(() => {
    if (whatIfMade.moves.length > 0 && whatIfMoves.length === 0) {
      setWhatIfMade({ base: NaN, turns: NaN, moves: [] });
    }
  }, [whatIfMade, whatIfMoves]);
  const whatIf = useMemo(
    () => whatIfMoves.flatMap((m) => m.events),
    [whatIfMoves],
  );
  const playWhatIf = useCallback(
    (events: Array<GameEvent>, drew: Array<MachineLetter> = []) =>
      setWhatIfMade({
        base: examinedTurn,
        turns: numberOfTurns,
        moves: [...whatIfMoves, { events, drew }],
      }),
    [examinedTurn, numberOfTurns, whatIfMoves],
  );
  const setRackWhatIf = useCallback(
    (player: number, tiles: Array<MachineLetter>) =>
      setWhatIfMade({
        base: examinedTurn,
        turns: numberOfTurns,
        moves: [
          ...whatIfMoves,
          { events: [], drew: [], rack: { player, tiles } },
        ],
      }),
    [examinedTurn, numberOfTurns, whatIfMoves],
  );
  const whatIfSteps = whatIfMoves.length;
  const takeBackWhatIf = useCallback(
    () =>
      setWhatIfMade({
        base: examinedTurn,
        turns: numberOfTurns,
        moves: whatIfMoves.slice(0, -1),
      }),
    [examinedTurn, numberOfTurns, whatIfMoves],
  );
  const clearWhatIf = useCallback(
    () => setWhatIfMade({ base: NaN, turns: NaN, moves: [] }),
    [],
  );

  const examinableGameContext = useMemo(() => {
    if (!isExamining) return gameContext;
    const ret = startingGameState(
      gameContext.alphabet,
      gameContext.players.map(({ userID }) => ({
        userID,
        score: 0,
        onturn: false,
        currentRack: new Array<MachineLetter>(),
      })),
      gameContext.gameID,
      gameContext.board.gridLayout,
    );
    ret.nickToPlayerOrder = gameContext.nickToPlayerOrder;
    ret.uidToPlayerOrder = gameContext.uidToPlayerOrder;
    const replayedTurns = gameContext.turns.slice(0, examinedTurn);
    try {
      pushTurns(ret, [...replayedTurns, ...whatIf]);
    } catch {
      message.error({
        content:
          "Error pushing turns. The app may have updated. Please refresh the app.",
        duration: 10,
      });
    }
    // Fix players and clockController.
    const times: Times = { p0: 0, p1: 0, lastUpdate: 0 };

    // Calculate time bank history if this is a correspondence game with time banks
    let timeBankHistory: ReturnType<
      typeof calculateHistoricalTimeBanks
    > | null = null;
    if (gameContext.initialTimeBankMs && gameContext.initialTimeBankMs > 0) {
      timeBankHistory = calculateHistoricalTimeBanks(
        gameContext.turns,
        gameContext.initialTimeBankMs,
        gameContext.initialTimeBankMs,
      );
    }

    for (let i = 0; i < ret.players.length; ++i) {
      const playerOrder = indexToPlayerOrder(i);
      // Score comes from the most recent past.
      let score = 0;
      for (let j = replayedTurns.length; --j >= 0; ) {
        const turn = gameContext.turns[j];
        const turnPlayerOrder = indexToPlayerOrder(turn.playerIndex);

        if (turnPlayerOrder === playerOrder) {
          score = turn.cumulative;
          break;
        }
      }
      ret.players[i].score = score;

      // Time comes from the most recent past.
      // But may belong to either player, depending on event type.
      let time = Infinity; // No gameInfo here, patch in PlayerCard.
      for (let j = replayedTurns.length; --j >= 0; ) {
        const turn = gameContext.turns[j];
        if (
          turn.type === GameEvent_Type.END_RACK_PTS ||
          turn.type === GameEvent_Type.END_RACK_PENALTY
        ) {
          continue;
        }

        // Logic from game_reducer setClock.
        let flipTimeRemaining = false;
        if (
          turn.type === GameEvent_Type.CHALLENGE_BONUS ||
          turn.type === GameEvent_Type.PHONY_TILES_RETURNED
        ) {
          // For these particular two events, the time remaining is for the CHALLENGER.
          // Therefore, it's not the time remaining of the player
          // in the event, so we must flip the times here.
          flipTimeRemaining = true;
        }

        const turnPlayerOrder = indexToPlayerOrder(turn.playerIndex);

        if ((turnPlayerOrder === playerOrder) !== flipTimeRemaining) {
          time = turn.millisRemaining;
          break;
        }
      }
      times[playerOrder] = time;
    }

    // Add time bank values to times if available
    if (timeBankHistory && replayedTurns.length > 0) {
      // Get the time bank state for the last replayed turn
      const lastEventIdx = replayedTurns.length - 1;
      const timeBankState = timeBankHistory.get(lastEventIdx);
      if (timeBankState) {
        // Always set time bank amounts (for the + indicator)
        times.p0TimeBank = timeBankState.p0TimeBank;
        times.p1TimeBank = timeBankState.p1TimeBank;

        // Only set "using time bank" state for players who have actually moved
        // (i.e., their time is not Infinity)
        if (times.p0 !== Infinity) {
          times.p0UsingTimeBank = timeBankState.p0UsingTimeBank;
          // If using time bank, replace the negative time with the time bank remaining
          if (timeBankState.p0UsingTimeBank) {
            times.p0 = timeBankState.p0TimeBank || 0;
          }
        } else {
          times.p0UsingTimeBank = false;
        }

        if (times.p1 !== Infinity) {
          times.p1UsingTimeBank = timeBankState.p1UsingTimeBank;
          // If using time bank, replace the negative time with the time bank remaining
          if (timeBankState.p1UsingTimeBank) {
            times.p1 = timeBankState.p1TimeBank || 0;
          }
        } else {
          times.p1UsingTimeBank = false;
        }
      }
    } else if (
      gameContext.initialTimeBankMs &&
      gameContext.initialTimeBankMs > 0
    ) {
      // If no turns replayed yet (at turn 0), use initial values
      times.p0TimeBank = gameContext.initialTimeBankMs;
      times.p1TimeBank = gameContext.initialTimeBankMs;
      times.p0UsingTimeBank = false;
      times.p1UsingTimeBank = false;
    }

    for (let i = 0; i < ret.players.length; ++i) {
      const playerOrder = indexToPlayerOrder(i);
      ret.players[i].onturn = i === ret.onturn;

      // Rack comes from the closest future.
      let rack = gameContext.players[i].currentRack;
      for (let j = replayedTurns.length; j < gameContext.turns.length; ++j) {
        const turn = gameContext.turns[j];
        if (
          turn.type === GameEvent_Type.END_RACK_PTS ||
          turn.type === GameEvent_Type.END_RACK_PENALTY
        ) {
          continue;
        }
        const turnPlayerOrder = indexToPlayerOrder(turn.playerIndex);
        if (turnPlayerOrder === playerOrder) {
          rack = rackToMachineWord(turn.rack, gameContext.alphabet);
          break;
        }
      }
      ret.players[i].currentRack = rack;
    }

    // After the moves made up: each player's score as their last one left
    // it, and the rack they left with the tiles they drew, if any. A draw
    // that empties the bag leaves the other player holding exactly the tiles
    // still unseen, whatever they held in the game.
    for (const { events, drew, rack } of whatIfMoves) {
      if (rack) {
        // the other player gives up the tiles the rack set takes from theirs
        const unseen: Array<MachineLetter> = [];
        for (const [t, n] of Object.entries(ret.pool)) {
          for (let i = 0; i < n; ++i) unseen.push(Number(t) as MachineLetter);
        }
        const other = ret.players[1 - rack.player];
        other.currentRack = otherRackAfter(
          rack.tiles,
          other.currentRack,
          unseen,
        );
        ret.players[rack.player].currentRack = rack.tiles;
      }
      for (const evt of events) {
        const player = ret.players[evt.playerIndex];
        player.score = evt.cumulative;
        if (
          evt.type !== GameEvent_Type.TILE_PLACEMENT_MOVE &&
          evt.type !== GameEvent_Type.EXCHANGE
        ) {
          continue;
        }
        const left = runesToMachineWord(evt.rack, gameContext.alphabet);
        for (const t of runesToMachineWord(
          evt.type === GameEvent_Type.EXCHANGE
            ? evt.exchanged
            : evt.playedTiles,
          gameContext.alphabet,
        )) {
          if (t === 0) continue;
          const at = left.indexOf(t & 0x80 ? 0 : t);
          if (at >= 0) left.splice(at, 1);
        }
        player.currentRack = [...left, ...drew];
        if (!drew.length) continue;
        const unseen: Array<MachineLetter> = [];
        for (const [t, n] of Object.entries(ret.pool)) {
          for (let i = 0; i < n; ++i) unseen.push(Number(t) as MachineLetter);
        }
        for (const t of player.currentRack) {
          const at = unseen.indexOf(t);
          if (at >= 0) unseen.splice(at, 1);
        }
        // the bag empty: the other player holds the rest, a full rack at most
        const other = ret.players[1 - evt.playerIndex];
        if (unseen.length <= 7) other.currentRack = unseen;
      }
    }

    ret.clockController = {
      current: new ClockController(times, doNothing, doNothing),
    };
    return ret;
  }, [isExamining, examinedTurn, gameContext, whatIf, whatIfMoves]);
  const handleExamineStart =
    examinableGameContext.players.length > 0
      ? handleExamineStartUnconditionally
      : handleExamineEnd;

  const isShowingLatest = !isExamining || examinedTurn >= numberOfTurns;
  const examinableGameContextStore = useMemo(() => {
    return {
      gameContext: examinableGameContext,
      dispatchGameContext: doNothing,
    };
  }, [examinableGameContext]);

  const { gameEndMessage } = gameEndMessageStore;
  const examinableGameEndMessageStore = useMemo(() => {
    return {
      gameEndMessage: isShowingLatest ? gameEndMessage : "",
      setGameEndMessage: doNothing,
    };
  }, [isShowingLatest, gameEndMessage]);
  const runningClockKept = keepsRunningClock(
    isExamining,
    gameContext.playState,
    gameContext.players.map((p) => p.userID),
    loginState.userID,
  );
  const shownTimes = clockToShow(
    isExamining,
    runningClockKept,
    examinableGameContext.clockController?.current?.times,
    timerStore.timerContext,
  );

  const examinableTimerStore = useMemo(() => {
    return {
      stopClock: doNothing,
      timerContext: shownTimes,
      pTimedOut: undefined,
      setPTimedOut: doNothing,
    };
  }, [shownTimes]);

  // There are two handlers (the Tablet view has its own Analyzer button).
  // They are functionally the same.
  const [handleExaminers, setHandleExaminers] = useState(
    new Array<() => void>(),
  );
  const addHandleExaminer = useCallback((x: () => void) => {
    setHandleExaminers((a: Array<() => void>) => {
      if (!a.includes(x)) {
        a = [...a, x];
      }
      return a;
    });
  }, []);
  const removeHandleExaminer = useCallback((x: () => void) => {
    setHandleExaminers((a) => {
      const b = a.filter((y) => y !== x);
      return a.length === b.length ? a : b;
    });
  }, []);

  const handleExamineShortcuts = useCallback(
    (evt: KeyboardEvent) => {
      if (isExamining && shouldTrigger(document.activeElement)) {
        if (evt.ctrlKey || evt.altKey || evt.metaKey) {
          // If a modifier key is held, never mind.
        } else {
          if (evt.key === "<" || evt.key === "Home") {
            evt.preventDefault();
            handleExamineFirst();
          }
          if (evt.key === "," || evt.key === "PageUp") {
            evt.preventDefault();
            handleExaminePrev();
          }
          if (evt.key === "." || evt.key === "PageDown") {
            evt.preventDefault();
            handleExamineNext();
          }
          if (evt.key === ">" || evt.key === "End") {
            evt.preventDefault();
            handleExamineLast();
          }
          if (evt.key === "/" || evt.key === "?") {
            evt.preventDefault();
            for (const handleExaminer of handleExaminers) {
              handleExaminer();
              break; // They are functionally the same, trigger either one.
            }
          }
          if (evt.key === "Escape") {
            evt.preventDefault();
            handleExamineEnd();
          }
        }
      }
    },
    [
      isExamining,
      shouldTrigger,
      handleExamineFirst,
      handleExaminePrev,
      handleExamineNext,
      handleExamineLast,
      handleExamineEnd,
      handleExaminers,
    ],
  );

  const handleExamineDisableShortcuts = useCallback(() => {
    setShortcutsDisabled(true);
  }, []);

  React.useEffect(() => {
    if (isExamining) {
      document.addEventListener("keydown", handleExamineShortcuts);
      return () => {
        document.removeEventListener("keydown", handleExamineShortcuts);
      };
    }
  }, [isExamining, handleExamineShortcuts]);

  const examineStore = useMemo(
    () => ({
      isExamining,
      examinedTurn,
      freshExamineSignal,
      handleExamineStart,
      handleExamineEnd,
      handleExamineFirst,
      handleExaminePrev,
      handleExamineNext,
      handleExamineLast,
      handleExamineGoTo,
      handleExamineDisableShortcuts,
      addHandleExaminer,
      removeHandleExaminer,
      doneButtonRef,
      runningClockKept,
      whatIf,
      playWhatIf,
      setRackWhatIf,
      whatIfSteps,
      takeBackWhatIf,
      clearWhatIf,
    }),
    [
      whatIf,
      playWhatIf,
      setRackWhatIf,
      whatIfSteps,
      takeBackWhatIf,
      clearWhatIf,
      isExamining,
      examinedTurn,
      freshExamineSignal,
      handleExamineStart,
      handleExamineEnd,
      handleExamineFirst,
      handleExaminePrev,
      handleExamineNext,
      handleExamineLast,
      handleExamineGoTo,
      handleExamineDisableShortcuts,
      addHandleExaminer,
      removeHandleExaminer,
      doneButtonRef,
      runningClockKept,
    ],
  );

  let ret = children;
  ret = (
    <ExaminableGameContextContext.Provider
      value={examinableGameContextStore}
      children={ret}
    />
  );
  ret = (
    <ExaminableGameEndMessageContext.Provider
      value={examinableGameEndMessageStore}
      children={ret}
    />
  );
  ret = (
    <ExaminableTimerContext.Provider
      value={examinableTimerStore}
      children={ret}
    />
  );
  ret = <ExamineContext.Provider value={examineStore} children={ret} />;

  // typescript did not like "return ret;"
  return <React.Fragment children={ret} />;
};

// The Real Store.

const RealStore = ({ children, ...props }: Props) => {
  const clockController = useRef<ClockController | null>(null);

  const onClockTick = useCallback((p: PlayerOrder, t: Millis) => {
    if (!clockController.current) {
      console.log(
        "[onClockTick] clockController.current is null, creating temp context",
      );
      // ClockController is being constructed, create a minimal context
      setTimerContext((prev) => ({ ...prev, [p]: t }));
      return;
    }
    const newCtx = { ...clockController.current.times, [p]: t };
    setTimerContext(newCtx);
  }, []);

  const onClockTimeout = useCallback((p: PlayerOrder) => {
    setPTimedOut(p);
  }, []);

  const [lobbyContext, setLobbyContext] = useState<LobbyState>({
    soughtGames: [],
    activeGames: [],
    correspondenceGames: [],
    correspondenceSeeks: [],
    matchRequests: [],
    profile: { ratings: {} },
    lobbyFilterByLexicon: localStorage.getItem("lobbyFilterByLexicon"),
  });
  const lobbyQueue = useRef<Array<Action>>([]);
  const lobbyQueueTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const takeLobbyQueue = useCallback(() => {
    if (lobbyQueueTimer.current !== null) {
      clearTimeout(lobbyQueueTimer.current);
      lobbyQueueTimer.current = null;
    }
    const queued = lobbyQueue.current;
    lobbyQueue.current = [];
    return queued;
  }, []);
  const dispatchLobbyContext = useCallback(
    (action: Action) => {
      // Anything queued came first, so it applies first.
      const actions = [...takeLobbyQueue(), action];
      setLobbyContext((state) => actions.reduce(LobbyReducer, state));
    },
    [takeLobbyQueue],
  );
  const queueLobbyAction = useCallback(
    (action: Action) => {
      lobbyQueue.current.push(action);
      if (lobbyQueueTimer.current === null) {
        lobbyQueueTimer.current = setTimeout(() => {
          const actions = takeLobbyQueue();
          setLobbyContext((state) => actions.reduce(LobbyReducer, state));
        }, LOBBY_QUEUE_MS);
      }
    },
    [takeLobbyQueue],
  );
  const [loginState, setLoginState] = useState({
    username: "",
    userID: "",
    loggedIn: false,
    connectedToSocket: false,
    connID: "",
    path: "",
    permissions: new Array<string>(),
  });
  const dispatchLoginState = useCallback(
    (action: Action) =>
      setLoginState((state) => LoginStateReducer(state, action)),
    [],
  );

  const [tournamentContext, setTournamentContext] = useState(
    defaultTournamentState,
  );
  const dispatchTournamentContext = useCallback((action: Action) => {
    setTournamentContext((state) => {
      const newState = TournamentReducer(state, action);
      return newState;
    });
  }, []);

  const [currentLagMs, setCurrentLagMs] = useState(NaN);

  const [placedTilesTempScore, setPlacedTilesTempScore] = useState<
    number | undefined
  >(undefined);
  const [placedTiles, setPlacedTiles] = useState(new Set<EphemeralTile>());
  const [placedTilesBoard, setPlacedTilesBoard] = useState<
    PlacedTilesBoard | undefined
  >(undefined);
  const [displayedRack, setDisplayedRack] = useState(
    new Array<MachineLetter>(),
  );
  const [blindfoldCommand, setBlindfoldCommand] = useState("");
  const [blindfoldUseNPA, setBlindfoldUseNPA] = useState(false);
  const [pendingExchangeTiles, setPendingExchangeTiles] =
    useState<Array<MachineLetter> | null>(null);

  const [gameContext, setGameContext] = useState<GameState>(() =>
    gameStateInitializer(clockController, onClockTick, onClockTimeout),
  );
  const dispatchGameContext = useCallback(
    (action: Action) =>
      setGameContext((state) => {
        try {
          return GameReducer(state, action);
        } catch (e) {
          message.error({
            content:
              "Error setting game context. The app may have updated. Please refresh the app. (Error: " +
              (e as { message: string }).message +
              ")",
            duration: 10,
          });
          return state;
        }
      }),
    [],
  );

  const [timerContext, setTimerContext] = useState<Times>(defaultTimerContext);
  const [pTimedOut, setPTimedOut] = useState<PlayerOrder | undefined>(
    undefined,
  );

  const [gameMetaEventContext, setGameMetaEventContext] =
    useState<MetaEventState>({
      curEvt: MetaStates.NO_ACTIVE_REQUEST,
      initialExpiry: 0,
      evtId: "",
      evtCreator: "",
      // clockController: null,
    });

  const [poolFormat, setPoolFormat] = useState<PoolFormatType>(
    PoolFormatType.Alphabet,
  );

  const [gameEndMessage, setGameEndMessage] = useState("");
  const [rematchRequest, setRematchRequest] = useState(
    create(SeekRequestSchema, {}),
  );
  const [chat, setChat] = useState(new Array<ChatEntityObj>());
  // Counts the times the chat list was replaced wholesale (a channel load), so
  // whatever posted into the old list can tell its entries are gone.
  const [chatGeneration, setChatGeneration] = useState(0);
  // The channel the chat panel shows, set as soon as it starts loading one,
  // so a history request that fails cannot leave it unset.
  const [currentChatChannel, setCurrentChatChannel] = useState("");
  const [refusedChat, setRefusedChat] = useState<ChatMessage | undefined>();
  const [chatChannels, setChatChannels] = useState<
    ActiveChatChannels | undefined
  >(undefined);
  const [excludedPlayers, setExcludedPlayers] = useState(new Set<string>());
  const [blockedPlayers, setBlockedPlayers] = useState(new Set<string>());
  const [friends, setFriends] = useState({});
  const [pendingFriendsRefresh, setPendingFriendsRefresh] = useState(false);
  const [excludedPlayersFetched, setExcludedPlayersFetched] = useState(false);
  const [pendingBlockRefresh, setPendingBlockRefresh] = useState(false);
  const [moderators, setModerators] = useState(new Set<string>());
  const [admins, setAdmins] = useState(new Set<string>());
  const [presences, setPresences] = useState(new Array<PresenceEntity>());

  const addChat = useCallback((entity: ChatEntityObj) => {
    setChat((oldChat) => {
      if (!entity.id) {
        entity.id = randomID();
      } else if (oldChat.some((c) => c.id === entity.id)) {
        // Already listed. The id is the entry's React key, and a poster that
        // cannot tell whether its entry survived a channel load posts it again.
        return oldChat;
      }
      // XXX: This should be sped up.
      const chatCopy = [...oldChat];
      chatCopy.push(entity);
      if (chatCopy.length > MaxChatLength) {
        chatCopy.shift();
      }
      return chatCopy;
    });
  }, []);

  const challengeResultEvent = useCallback(
    (sge: ServerChallengeResultEvent) => {
      console.log("sge", sge);
      if (sge.postedToChat) {
        // The server has posted the result in the game's chat, where it
        // stays; it arrives as a chat message.
        return;
      }
      const message = sge.valid
        ? "Challenged play was valid"
        : `Play was challenged off the board! Returned tiles: ${machineWordToRunes(sortTiles(rackToMachineWord(sge.returnedTiles, gameContext.alphabet), gameContext.alphabet), gameContext.alphabet)}`;
      console.log(
        "[phony-debug] challengeResultEvent addChat, message:",
        message,
      );
      addChat({
        entityType: ChatEntityType.ServerMsg,
        sender: "",
        message,
        id: randomID(),
        channel: "server",
      });
    },
    [addChat, gameContext.alphabet],
  );

  const addChats = useCallback((entities: Array<ChatEntityObj>) => {
    setChat([...entities]);
    setChatGeneration((g) => g + 1);
  }, []);

  const clearChat = useCallback(() => {
    setChat([]);
    setChatGeneration((g) => g + 1);
  }, []);

  const deleteChat = useCallback((id: string, channel: string) => {
    setChat((oldChat) => {
      const chatCopy = oldChat.filter(
        (c) => !(c.id === id && c.channel === channel),
      );
      return chatCopy;
    });
  }, []);

  // Brings a channel's latest messages, fetched again, into the chat without
  // replacing it, so the generation stays and so does what was posted in.
  const mergeChats = useCallback(
    (history: Array<ChatEntityObj>, channel: string) => {
      setChat((oldChat) =>
        mergeChatHistory(oldChat, history, channel, MaxChatLength),
      );
    },
    [],
  );

  // Not trimmed to MaxChatLength, which would drop the page just loaded at
  // the top: useChatHistory keeps a channel's loaded history bounded with
  // trimChats.
  const insertChats = useCallback(
    (page: Array<ChatEntityObj>, channel: string) => {
      setChat((oldChat) =>
        mergeChatHistory(oldChat, page, channel, Infinity, false),
      );
    },
    [],
  );

  const trimChats = useCallback(
    (channel: string, bounds: { before?: string; after?: string }) => {
      setChat((oldChat) => {
        const kept = oldChat.filter(
          (e) =>
            e.entityType !== ChatEntityType.UserChat ||
            e.channel !== channel ||
            !isMessageID(e.id) ||
            ((!bounds.before || e.id >= bounds.before) &&
              (!bounds.after || e.id <= bounds.after)),
        );
        return kept.length === oldChat.length ? oldChat : kept;
      });
    },
    [],
  );

  const setPresence = useCallback((entity: PresenceEntity) => {
    setPresences((prevPresences) => {
      // filter out the current entity then add it if we're not deleting
      // (prevents duplicates)
      const presencesCopy = prevPresences.filter(
        (p) => !(p.channel === entity.channel && p.uuid === entity.uuid),
      );
      if (!entity.deleting) {
        return presencesCopy.concat(entity);
      }
      return presencesCopy;
    });
  }, []);

  const addPresences = useCallback(
    (entities: Array<PresenceEntity>) => {
      entities.forEach((p) => {
        setPresence(p);
      });
    },
    [setPresence],
  );

  const stopClock = useCallback(() => {
    if (!clockController.current) {
      return;
    }
    clockController.current.stopClock();
    setTimerContext({ ...clockController.current.times });
  }, []);

  const [handleContextMatches, setHandleContextMatches] = useState(
    new Array<(s: string) => void>(),
  );
  const addHandleContextMatch = useCallback((x: (s: string) => void) => {
    setHandleContextMatches((a: Array<(s: string) => void>) => {
      if (!a.includes(x)) {
        a = [...a, x];
      }
      return a;
    });
  }, []);
  const removeHandleContextMatch = useCallback((x: (s: string) => void) => {
    setHandleContextMatches((a) => {
      const b = a.filter((y) => y !== x);
      return a.length === b.length ? a : b;
    });
  }, []);

  const contextMatchStore = useMemo(
    () => ({
      handleContextMatches,
      addHandleContextMatch,
      removeHandleContextMatch,
    }),
    [handleContextMatches, addHandleContextMatch, removeHandleContextMatch],
  );
  const lobbyStore = useMemo(
    () => ({
      lobbyContext,
      dispatchLobbyContext,
      queueLobbyAction,
    }),
    [lobbyContext, dispatchLobbyContext, queueLobbyAction],
  );
  const loginStateStore = useMemo(
    () => ({
      loginState,
      dispatchLoginState,
    }),
    [loginState, dispatchLoginState],
  );
  const tournamentStateStore = useMemo(
    () => ({
      tournamentContext,
      dispatchTournamentContext,
    }),
    [tournamentContext, dispatchTournamentContext],
  );
  const lagStore = useMemo(
    () => ({
      currentLagMs,
      setCurrentLagMs,
    }),
    [currentLagMs, setCurrentLagMs],
  );
  const tentativePlayStore = useMemo(
    () => ({
      placedTilesTempScore,
      placedTiles,
      placedTilesBoard,
      displayedRack,
      blindfoldCommand,
      blindfoldUseNPA,
      pendingExchangeTiles,
      setPlacedTilesTempScore,
      setPlacedTiles,
      setPlacedTilesBoard,
      setDisplayedRack,
      setBlindfoldCommand,
      setBlindfoldUseNPA,
      setPendingExchangeTiles,
    }),
    [
      placedTilesTempScore,
      placedTiles,
      placedTilesBoard,
      displayedRack,
      blindfoldCommand,
      blindfoldUseNPA,
      pendingExchangeTiles,
      setPlacedTilesTempScore,
      setPlacedTiles,
      setPlacedTilesBoard,
      setDisplayedRack,
      setBlindfoldCommand,
      setBlindfoldUseNPA,
      setPendingExchangeTiles,
    ],
  );
  const excludedPlayersStore = useMemo(
    () => ({
      excludedPlayers,
      setExcludedPlayers,
      blockedPlayers,
      setBlockedPlayers,
      excludedPlayersFetched,
      setExcludedPlayersFetched,
      pendingBlockRefresh,
      setPendingBlockRefresh,
    }),
    [
      excludedPlayers,
      setExcludedPlayers,
      blockedPlayers,
      setBlockedPlayers,
      excludedPlayersFetched,
      setExcludedPlayersFetched,
      pendingBlockRefresh,
      setPendingBlockRefresh,
    ],
  );
  const friendsStore = useMemo(
    () => ({
      friends,
      setFriends,
      pendingFriendsRefresh,
      setPendingFriendsRefresh,
    }),
    [friends, setFriends, pendingFriendsRefresh, setPendingFriendsRefresh],
  );
  const moderatorsStore = useMemo(
    () => ({
      moderators,
      setModerators,
      admins,
      setAdmins,
    }),
    [moderators, setModerators, admins, setAdmins],
  );
  const challengeResultEventStore = useMemo(
    () => ({
      challengeResultEvent,
    }),
    [challengeResultEvent],
  );
  const gameContextStore = useMemo(
    () => ({
      gameContext,
      dispatchGameContext,
    }),
    [gameContext, dispatchGameContext],
  );

  const gameMetaEventContextStore = useMemo(
    () => ({
      gameMetaEventContext,
      setGameMetaEventContext,
    }),
    [gameMetaEventContext, setGameMetaEventContext],
  );

  const chatStore = useMemo(
    () => ({
      addChat,
      addChats,
      clearChat,
      deleteChat,
      mergeChats,
      insertChats,
      trimChats,
      chat,
      chatChannels,
      chatGeneration,
      currentChatChannel,
      setChatChannels,
      setCurrentChatChannel,
      refusedChat,
      setRefusedChat,
    }),
    [
      addChat,
      addChats,
      clearChat,
      chat,
      chatChannels,
      chatGeneration,
      deleteChat,
      mergeChats,
      insertChats,
      trimChats,
      currentChatChannel,
      setChatChannels,
      setCurrentChatChannel,
      refusedChat,
    ],
  );
  const presenceStore = useMemo(
    () => ({
      setPresence,
      addPresences,
      presences,
    }),
    [setPresence, addPresences, presences],
  );
  const gameEndMessageStore = useMemo(
    () => ({
      gameEndMessage,
      setGameEndMessage,
    }),
    [gameEndMessage, setGameEndMessage],
  );
  const rematchRequestStore = useMemo(
    () => ({
      rematchRequest,
      setRematchRequest,
    }),
    [rematchRequest, setRematchRequest],
  );
  const timerStore = useMemo(
    () => ({
      // initClockController,
      stopClock,
      timerContext,
      pTimedOut,
      setPTimedOut,
    }),
    [
      // initClockController,
      stopClock,
      timerContext,
      pTimedOut,
      setPTimedOut,
    ],
  );
  const poolFormatStore = useMemo(
    () => ({
      poolFormat,
      setPoolFormat,
    }),
    [poolFormat, setPoolFormat],
  );

  let ret = <ExaminableStore children={children} />;
  ret = (
    <ContextMatchContext.Provider value={contextMatchStore} children={ret} />
  );
  ret = <LobbyContext.Provider value={lobbyStore} children={ret} />;
  ret = <LoginStateContext.Provider value={loginStateStore} children={ret} />;
  ret = <LagContext.Provider value={lagStore} children={ret} />;
  ret = (
    <TournamentContext.Provider value={tournamentStateStore} children={ret} />
  );
  ret = (
    <TentativePlayContext.Provider value={tentativePlayStore} children={ret} />
  );
  ret = (
    <ExcludedPlayersContext.Provider
      value={excludedPlayersStore}
      children={ret}
    />
  );
  ret = <FriendsContext.Provider value={friendsStore} children={ret} />;
  ret = <ModeratorsContext.Provider value={moderatorsStore} children={ret} />;
  ret = (
    <ChallengeResultEventContext.Provider
      value={challengeResultEventStore}
      children={ret}
    />
  );
  ret = <GameContextContext.Provider value={gameContextStore} children={ret} />;
  ret = (
    <GameMetaEventContext.Provider
      value={gameMetaEventContextStore}
      children={ret}
    />
  );
  ret = <ChatContext.Provider value={chatStore} children={ret} />;
  ret = <PresenceContext.Provider value={presenceStore} children={ret} />;
  ret = (
    <GameEndMessageContext.Provider
      value={gameEndMessageStore}
      children={ret}
    />
  );
  ret = (
    <RematchRequestContext.Provider
      value={rematchRequestStore}
      children={ret}
    />
  );
  ret = <TimerContext.Provider value={timerStore} children={ret} />;
  ret = <PoolFormatContext.Provider value={poolFormatStore} children={ret} />;

  // typescript did not like "return ret;"
  return <React.Fragment children={ret} />;
};

const ResetStoreContext = createContext({ resetStore: defaultFunction });
export const useResetStoreContext = () => useContext(ResetStoreContext);

export const Store = ({ children }: { children: React.ReactNode }) => {
  // In JS the | 0 loops within int32 and avoids reaching Number.MAX_SAFE_INTEGER.
  const [storeId, setStoreId] = useState(0);
  const resetStore = useCallback(() => setStoreId((n) => (n + 1) | 0), []);

  // Reset on browser navigation.
  React.useEffect(() => {
    const handleBrowserNavigation = (evt: PopStateEvent) => {
      resetStore();
    };
    window.addEventListener("popstate", handleBrowserNavigation);
    return () => {
      window.removeEventListener("popstate", handleBrowserNavigation);
    };
  }, [resetStore]);

  return (
    <ResetStoreContext.Provider value={{ resetStore }}>
      <RealStore key={storeId} children={children} />
    </ResetStoreContext.Provider>
  );
};

export const useContextMatchContext = () => useContext(ContextMatchContext);
export const useLobbyStoreContext = () => useContext(LobbyContext);
export const useLoginStateStoreContext = () => useContext(LoginStateContext);
export const useLagStoreContext = () => useContext(LagContext);
export const useTournamentStoreContext = () => useContext(TournamentContext);
export const useTentativeTileContext = () => useContext(TentativePlayContext);
export const useExcludedPlayersStoreContext = () =>
  useContext(ExcludedPlayersContext);
export const useFriendsStoreContext = () => useContext(FriendsContext);
export const useModeratorStoreContext = () => useContext(ModeratorsContext);
export const useChallengeResultEventStoreContext = () =>
  useContext(ChallengeResultEventContext);
export const useGameContextStoreContext = () => useContext(GameContextContext);
export const useGameMetaEventContext = () => useContext(GameMetaEventContext);
export const useChatStoreContext = () => useContext(ChatContext);
export const usePresenceStoreContext = () => useContext(PresenceContext);
export const useGameEndMessageStoreContext = () =>
  useContext(GameEndMessageContext);
export const useRematchRequestStoreContext = () =>
  useContext(RematchRequestContext);
export const useTimerStoreContext = () => useContext(TimerContext);
export const usePoolFormatStoreContext = () => useContext(PoolFormatContext);

export const useExaminableGameContextStoreContext = () =>
  useContext(ExaminableGameContextContext);
export const useExaminableGameEndMessageStoreContext = () =>
  useContext(ExaminableGameEndMessageContext);
export const useExaminableTimerStoreContext = () =>
  useContext(ExaminableTimerContext);
export const useExamineStoreContext = () => useContext(ExamineContext);

// https://dev.to/nazmifeeroz/using-usecontext-and-usestate-hooks-as-a-store-mnm
