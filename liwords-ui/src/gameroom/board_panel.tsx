import React, {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { Button, Tooltip, Affix, App } from "antd";
import { Modal } from "../utils/focus_modal";
import { DndProvider } from "react-dnd";
import MultiBackend, { MultiBackendOptions } from "./dnd-backend";
import {
  ArrowDownOutlined,
  EditOutlined,
  SyncOutlined,
} from "@ant-design/icons";
import {
  uniqueTileIdx,
  EphemeralTile,
  EmptyRackSpaceMachineLetter,
  MachineWord,
  MachineLetter,
  EmptyBoardSpaceMachineLetter,
  BlankMachineLetter,
  isRackBlank,
  plainRackTile,
  stepBlankLabel,
} from "../utils/cwgame/common";

import GameBoard from "./board";
import GameControls from "./game_controls";
import { Rack } from "./rack";
import { ExchangeTiles } from "./exchange_tiles";
import { ChallengeWordsModal } from "./challenge_words_modal";
import {
  nextArrowPropertyState,
  handleKeyPress,
  handleDroppedTile,
  handleTileDeletion,
  returnTileToRack,
  designateBlank,
  nextArrowStateAfterTilePlacement,
} from "../utils/cwgame/tile_placement";

import {
  tilesetToMoveDisplay,
  tilesetToMoveEvent,
  exchangeMoveEvent,
  passMoveEvent,
  resignMoveEvent,
  challengeMoveEvent,
  nicknameFromEvt,
  retainedLeave,
} from "../utils/cwgame/game_event";
import { Board } from "../utils/cwgame/board";
import { isAltTileKey, isTileKey } from "../utils/cwgame/typing";
import { encodeToSocketFmt } from "../utils/protobuf";
import { isSpanish, sharedEnableAutoShuffle } from "../store/constants";
import { BlankSelector } from "./blank_selector";
import { GameMetaMessage } from "./game_meta_message";
import { HiddenRack } from "./hidden_rack";
import {
  ChallengeRule,
  GameEvent,
  GameEvent_Type,
  PlayState,
} from "../gen/api/proto/vendored/macondo/macondo_pb";
import { TilePreview } from "./tile";
import {
  Alphabet,
  blankLetters,
  isOMGNums,
  isUndecided,
  machineLetterToDisplayedTile,
  machineLetterToRune,
  rackToMachineWord,
} from "../constants/alphabets";
import { tileRules } from "../constants/game_rules";
import { singularCount } from "../utils/plural";
import { MessageType } from "../gen/api/proto/ipc/ipc_pb";
import {
  MatchUserSchema,
  SeekRequestSchema,
  SeekState,
} from "../gen/api/proto/ipc/omgseeks_pb";
import {
  ClientGameplayEvent,
  GameMetaEvent_EventType,
  GameMetaEventSchema,
  GameMode,
  PlayerInfo,
} from "../gen/api/proto/ipc/omgwords_pb";
import { PuzzleStatus } from "../gen/api/proto/puzzle_service/puzzle_service_pb";
import { useClient } from "../utils/hooks/connect";
import { useLocalStorageBool } from "../utils/use_local_storage";
import { GameMetadataService } from "../gen/api/proto/game_service/game_service_pb";

import { RackEditor } from "./rack_editor";
import { ANALYZER_LAB_KEY, ANALYZER_LAB_WHAT_IF_KEY } from "./analyzer_lab";
import {
  BLANK_LETTERS_KEY,
  CONFIRM_PLAY_KEY,
  DRAWN_APART_KEY,
} from "./play_prefs";
import { whatIfRack, whatIfRackRefusal, whatIfSideOf } from "./what_if";
import { useExamineStoreContext } from "../store/store";
import {
  shuffleLetters,
  gcgExport,
  backupKey,
  carryBlankLabels,
  checkedRack,
  keptThenDrawn,
  needsFullReset,
  placedAsRackTiles,
} from "./board_panel_utils";
import { handleBlindfoldKeydown } from "./blindfold_mode";
import { useBoardPanelState } from "./useBoardPanelState";
import { useTilePlacement } from "./useTilePlacement";

// The frame atop is 24 height
// The frames on the sides are 24 in width, surrounded by a 14 pix gutter
const EnterKey = "Enter";
import variables from "../base.module.scss";
import { create, toBinary } from "@bufbuild/protobuf";
import { consoleInstructions as drawingConsoleInstructions } from "./drawing";
const { colorPrimary } = variables;

type Props = {
  anonymousViewer: boolean;
  username: string;
  currentRack: MachineWord;
  events: Array<GameEvent>;
  gameID: string;
  challengeRule: ChallengeRule;
  board: Board;
  sendSocketMsg: (msg: Uint8Array) => void;
  sendGameplayEvent: (evt: ClientGameplayEvent) => void;
  gameDone: boolean;
  playerMeta: Array<PlayerInfo>;
  puzzleMode?: boolean;
  puzzleSolved?: number;
  boardEditingMode?: boolean;
  // a player examining their own game while it is in play
  examiningOwnGameInPlay?: boolean;
  tournamentSlug?: string;
  tournamentID?: string;
  tournamentPairedMode?: boolean;
  tournamentNonDirectorObserver?: boolean;
  tournamentPrivateAnalysis?: boolean;
  leagueID?: string;
  leagueSlug?: string;
  lexicon: string;
  alphabet: Alphabet;
  handleAcceptRematch: (() => void) | null;
  handleAcceptAbort: (() => void) | null;
  handleSetHover?: (
    x: number,
    y: number,
    words: Array<string> | undefined,
  ) => void;
  handleUnsetHover?: () => void;
  definitionPopover?:
    | { x: number; y: number; content: React.ReactNode }
    | undefined;
  vsBot: boolean;
  exitableExaminer?: boolean;
  changeCurrentRack?: (rack: MachineWord, evtIdx: number) => void;
  gameMode?: number;
  annotated?: boolean;
  // Correspondence-only: jump to the user's next on-turn game.
  hasNextCorresGame?: boolean;
  corresGamesWaiting?: number;
  onNextCorresGame?: () => void;
};

// how long a refused what-if rack's reason shows
const WHAT_IF_RACK_WARNING_SECONDS = 3;

export const BoardPanel = React.memo((props: Props) => {
  const {
    currentMode,
    setCurrentMode,
    drawingCanBeEnabled,
    handleDrawingKeyDown,
    arrowProperties,
    setArrowProperties,
    examinableGameContext,
    examinableGameEndMessage,
    examinableTimerContext,
    isExamining,
    handleExamineStart,
    gameContext,
    stopClock,
    exchangeAllowed,
    setExchangeAllowed,
    handlePassShortcut,
    setHandlePassShortcut,
    handleChallengeShortcut,
    setHandleChallengeShortcut,
    handlePlayShortcut,
    setHandlePlayShortcut,
    handleNeitherShortcut,
    setHandleNeitherShortcut,
    boardContainer,
    displayedRack,
    setDisplayedRack,
    placedTiles,
    setPlacedTiles,
    placedTilesBoard,
    placedTilesTempScore,
    setPlacedTilesTempScore,
    blindfoldCommand,
    setBlindfoldCommand,
    blindfoldUseNPA,
    setBlindfoldUseNPA,
    pendingExchangeTiles,
    setPendingExchangeTiles,
    observer,
    isMyTurn,
  } = useBoardPanelState({
    playerMeta: props.playerMeta,
    username: props.username,
    board: props.board,
    currentRack: props.currentRack,
    puzzleMode: props.puzzleMode,
    boardEditingMode: props.boardEditingMode,
  });

  // The board can be turned around to face the opponent, as across a real
  // table: by hand any time (Options > Flip, or the 6 key), and, with the
  // secret setting, by itself when the turn changes and the board faces the
  // wrong way. The automatic flip is only for the players of a game in
  // progress; never for observers, the analyzer, the editor or puzzles.
  const [boardOrientation, setBoardOrientation] = useState({
    flipped: false,
    animate: false,
  });
  const flipBoard = useCallback(() => {
    setBoardOrientation((o) => ({ flipped: !o.flipped, animate: true }));
  }, []);
  const [flipBoardOffTurn] = useLocalStorageBool("flipBoardOffTurn");
  const autoFlip =
    flipBoardOffTurn &&
    !observer &&
    !isExamining &&
    !props.gameDone &&
    !props.puzzleMode &&
    !props.boardEditingMode &&
    !props.annotated;
  const gameStarted = gameContext.players.length > 0;
  // Follow the live game's turn, not the examined one, so stepping through
  // the analyzer or leaving it never flips the board by itself.
  const liveIsMyTurn =
    gameContext.nickToPlayerOrder[props.username] === `p${gameContext.onturn}`;
  // The first automatic placement after loading is not animated; after
  // that, the board flips only when the live turn changes.
  const autoFlipSettledRef = useRef(false);
  const lastLiveIsMyTurnRef = useRef(liveIsMyTurn);
  useEffect(() => {
    if (!gameStarted) return;
    const turnChanged = lastLiveIsMyTurnRef.current !== liveIsMyTurn;
    lastLiveIsMyTurnRef.current = liveIsMyTurn;
    if (!autoFlip) return;
    if (autoFlipSettledRef.current && !turnChanged) return;
    const flipped = !liveIsMyTurn;
    const animate = autoFlipSettledRef.current;
    autoFlipSettledRef.current = true;
    setBoardOrientation((o) =>
      o.flipped === flipped ? o : { flipped, animate },
    );
  }, [autoFlip, gameStarted, liveIsMyTurn]);
  // When a player's own live game ends, the automatic flip turns the board
  // back upright, once, at the moment it ends. Observers, and a player who
  // is in the analyzer at that moment, are left as they are.
  const autoUprightAtEnd =
    flipBoardOffTurn &&
    !observer &&
    !isExamining &&
    !props.puzzleMode &&
    !props.boardEditingMode &&
    !props.annotated;
  const lastGameDoneRef = useRef(props.gameDone);
  useEffect(() => {
    const justEnded = !lastGameDoneRef.current && props.gameDone;
    lastGameDoneRef.current = props.gameDone;
    if (!autoUprightAtEnd || !justEnded) return;
    setBoardOrientation((o) =>
      o.flipped ? { flipped: false, animate: true } : o,
    );
  }, [autoUprightAtEnd, props.gameDone]);

  const submittedTilesRef = useRef<Set<EphemeralTile> | null>(null);
  const [drawnApart] = useLocalStorageBool(DRAWN_APART_KEY);

  const { recallTiles, shuffleTiles, rearrangeRack } = useTilePlacement({
    alphabet: props.alphabet,
    arrowProperties,
    setArrowProperties,
    placedTiles,
    setPlacedTiles,
    setPlacedTilesTempScore,
    displayedRack,
    setDisplayedRack,
    board: props.board,
    currentRack: props.currentRack,
    setPendingExchangeTiles,
    submittedTiles: submittedTilesRef,
    keepOrder: drawnApart,
  });

  const {
    board,
    gameID,
    playerMeta,
    sendSocketMsg,
    sendGameplayEvent,
    handleUnsetHover,
    username,
    boardEditingMode,
  } = props;

  const { message, notification } = App.useApp();

  // Challenge modal state
  const [challengeModalVisible, setChallengeModalVisible] = useState(false);

  // Get words from the last play for challenge modal
  const lastWordsFormed = useMemo(() => {
    if (examinableGameContext.turns.length > 0) {
      const lastTurn =
        examinableGameContext.turns[examinableGameContext.turns.length - 1];
      // wordsFormed comes from backend via GameEvent, so indices match backend
      return lastTurn?.wordsFormed ?? [];
    }
    return [];
  }, [examinableGameContext.turns]);

  const makeMove = useCallback(
    (move: string, addl?: Array<MachineLetter>) => {
      if (isExamining && !boardEditingMode) return;
      let moveEvt;
      if (move !== "resign" && !isMyTurn) {
        console.log(
          "off turn move attempts",
          gameContext.nickToPlayerOrder,
          username,
          examinableGameContext.onturn,
        );
        // It is not my turn. Ignore this event.
        message.warning({
          content: "It is not your turn.",
          className: "board-hud-message",
          key: "board-messages",
          duration: 1.5,
        });
        return;
      }

      switch (move) {
        case "exchange":
          if (addl) {
            moveEvt = exchangeMoveEvent(addl, gameID, gameContext.alphabet);
          }
          break;
        case "pass":
          moveEvt = passMoveEvent(gameID);
          break;
        case "resign":
          moveEvt = resignMoveEvent(gameID);
          break;
        case "challenge":
          // Show word selection modal ONLY for:
          // 1. 5-point challenge rule AND
          // 2. Editor mode (boardEditingMode prop)
          if (
            boardEditingMode &&
            props.challengeRule === ChallengeRule.FIVE_POINT &&
            lastWordsFormed.length > 0
          ) {
            setChallengeModalVisible(true);
            return; // Don't send event yet, wait for modal confirmation
          }
          // For live games or non-5-point, challenge all words (current behavior)
          moveEvt = challengeMoveEvent(gameID);
          break;
        case "commit":
          // Check if we have pending exchange tiles from the analyzer
          if (pendingExchangeTiles) {
            moveEvt = exchangeMoveEvent(
              pendingExchangeTiles,
              gameID,
              gameContext.alphabet,
            );
            // Clear the pending exchange tiles
            setPendingExchangeTiles(null);
          } else {
            moveEvt = tilesetToMoveEvent(
              placedTiles,
              board,
              gameID,
              props.alphabet,
            );
            if (!moveEvt) {
              // this is an invalid play
              return;
            }
            submittedTilesRef.current = placedTiles;
          }
          clearBackupRef.current = true;
          break;
      }
      if (!moveEvt) {
        return;
      }
      sendGameplayEvent(moveEvt);

      // Don't stop the clock; the next user event to come in will change the
      // clock over.
      // stopClock();
      if (boardContainer.current) {
        // Reenable keyboard shortcut after passing with 22.
        boardContainer.current.focus();
      }
    },
    [
      gameContext.alphabet,
      gameContext.nickToPlayerOrder,
      boardContainer,
      boardEditingMode,
      examinableGameContext.onturn,
      isExamining,
      isMyTurn,
      placedTiles,
      board,
      gameID,
      sendGameplayEvent,
      username,
      message,
      pendingExchangeTiles,
      setPendingExchangeTiles,
      props.alphabet,
      props.challengeRule,
      lastWordsFormed,
    ],
  );

  const sendMetaEvent = useCallback(
    (evtType: GameMetaEvent_EventType) => {
      const metaEvt = create(GameMetaEventSchema);
      metaEvt.type = evtType;
      metaEvt.gameId = gameID;

      sendSocketMsg(
        encodeToSocketFmt(
          MessageType.GAME_META_EVENT,
          toBinary(GameMetaEventSchema, metaEvt),
        ),
      );
    },
    [sendSocketMsg, gameID],
  );

  // For reinstating a premove if an invalid move that invalidates it is successfully challenged off.
  const backupStatesRef = useRef(
    new Map<
      string,
      {
        displayedRack: Array<MachineLetter>;
        placedTiles: Set<EphemeralTile>;
        placedTilesTempScore: number | undefined;
        arrowProperties: {
          row: number;
          col: number;
          horizontal: boolean;
          show: boolean;
        };
      }
    >(),
  );

  // for use with right-click
  const recallOneTile = useCallback(
    (row: number, col: number) => {
      const handlerReturn = handleTileDeletion(
        {
          row,
          col,
          horizontal: true,
          show: true,
        },
        displayedRack,
        placedTiles,
        props.board,
        props.alphabet,
      );
      setDisplayedRack(handlerReturn.newDisplayedRack);
      // ignore the newArrow
      setPlacedTiles(handlerReturn.newPlacedTiles);
      setPlacedTilesTempScore(handlerReturn.playScore);
    },
    [
      displayedRack,
      placedTiles,
      props.alphabet,
      props.board,
      setDisplayedRack,
      setPlacedTiles,
      setPlacedTilesTempScore,
    ],
  );

  const clearBackupRef = useRef<boolean>(false);
  const lastLettersRef = useRef<Array<MachineLetter>>(undefined);
  const lastNumEventsRef = useRef<number>(undefined);
  const lastRackRef = useRef<Array<MachineLetter>>(undefined);
  const lastGameIDRef = useRef<string>(undefined);
  // how many blanks the player's last exchange gave back, whose letters are
  // not to be kept
  const exchangedBlanksRef = useRef(0);
  const lastIsExaminingRef = useRef<boolean>(undefined);
  const readOnlyEffectDependenciesRef = useRef<{
    displayedRack: Array<MachineLetter>;
    isMyTurn: boolean;
    placedTiles: Set<EphemeralTile>;
    dim: number;
    arrowProperties: {
      row: number;
      col: number;
      horizontal: boolean;
      show: boolean;
    };
    placedTilesTempScore: number | undefined;
    drawnApart: boolean;
  }>(undefined);
  readOnlyEffectDependenciesRef.current = {
    displayedRack,
    isMyTurn,
    placedTiles,
    dim: props.board.dim,
    arrowProperties,
    placedTilesTempScore,
    drawnApart,
  };

  // Need to sync state to props here whenever the board changes.
  useEffect(() => {
    if (lastIsExaminingRef.current !== isExamining) {
      // Throw away all backups when toggling examiner.
      lastIsExaminingRef.current = isExamining;
      backupStatesRef.current.clear();
    }
    const lastLetters = lastLettersRef.current;
    const dep = readOnlyEffectDependenciesRef.current!;
    const fullReset = needsFullReset({
      lastLetters,
      letters: props.board.letters,
      dim: dep.dim,
      currentRack: props.currentRack,
      displayedRack: dep.displayedRack,
      placedTiles: dep.placedTiles,
      arrowProperties: dep.arrowProperties,
      isMyTurn: dep.isMyTurn,
      isExamining,
      puzzleMode: props.puzzleMode,
      boardEditingMode: props.boardEditingMode,
      // Several events can arrive in the same packet, in which case the board
      // never renders in between them. Watching the board alone is therefore
      // not enough to tell a move apart from a mere refresher.
      numEventsChanged: lastNumEventsRef.current !== props.events.length,
      justCommitted: clearBackupRef.current,
    });
    const bak = backupStatesRef.current.get(
      backupKey(props.board.letters, props.currentRack),
    );
    // Do not reset if considering a new placement move when challenging.
    if (fullReset || (bak && dep.placedTiles.size === 0)) {
      backupStatesRef.current.clear();
      const justPlayed = clearBackupRef.current;
      if (!clearBackupRef.current) {
        const lastRack = lastRackRef.current;
        if (lastLetters && lastRack && dep.displayedRack.length) {
          backupStatesRef.current.set(backupKey(lastLetters, lastRack), {
            displayedRack: dep.displayedRack,
            placedTiles: dep.placedTiles,
            placedTilesTempScore: dep.placedTilesTempScore,
            arrowProperties: dep.arrowProperties,
          });
        }
      }
      clearBackupRef.current = false;
      if (bak) {
        setDisplayedRack(bak.displayedRack);
        setPlacedTiles(bak.placedTiles);
        setPlacedTilesTempScore(bak.placedTilesTempScore);
        setArrowProperties(bak.arrowProperties);
      } else {
        let rack = props.currentRack;
        // Restore saved rack order from localStorage if tiles match.
        let restored = false;
        if (gameID) {
          try {
            const savedRack = localStorage.getItem(`rack_${gameID}`);
            if (savedRack) {
              const parsed = JSON.parse(savedRack) as Array<number>;
              if (
                parsed.length === rack.length &&
                parsed
                  .map(plainRackTile)
                  .sort()
                  .every((v, i) => v === [...rack].sort()[i])
              ) {
                rack = parsed;
                restored = true;
              }
            }
          } catch {
            // ignore invalid data
          }
        }
        const exchangedBlanks = exchangedBlanksRef.current;
        exchangedBlanksRef.current = 0;
        if (!restored && dep.drawnApart && justPlayed && !isExamining) {
          // after this player's own play: what was left, as arranged, then
          // what was drawn
          const { kept, drawn } = keptThenDrawn(dep.displayedRack, rack);
          rack = [
            ...kept,
            ...(sharedEnableAutoShuffle ? shuffleLetters(drawn) : drawn),
          ];
        } else if (!restored && sharedEnableAutoShuffle) {
          rack = shuffleLetters(rack);
        }
        if (!restored && !isExamining && lastGameIDRef.current === gameID) {
          rack = carryBlankLabels(dep.displayedRack, rack, exchangedBlanks);
        }
        setDisplayedRack(rack);
        setPlacedTiles(new Set<EphemeralTile>());
        setPlacedTilesTempScore(0);
        setArrowProperties({
          row: 0,
          col: 0,
          horizontal: false,
          show: false,
        });
      }
    }
    lastLettersRef.current = props.board.letters;
    lastNumEventsRef.current = props.events.length;
    lastRackRef.current = props.currentRack;
    lastGameIDRef.current = gameID;
  }, [
    isExamining,
    gameID,
    props.board.letters,
    props.boardEditingMode,
    props.currentRack,
    props.events.length,
    props.puzzleMode,
    setArrowProperties,
    setDisplayedRack,
    setPlacedTiles,
    setPlacedTilesTempScore,
  ]);

  // Persist rack order to localStorage for correspondence games.
  // Only save when the user has rearranged (order differs from server).
  useEffect(() => {
    if (!gameID || displayedRack.length === 0) return;
    if (examinableGameContext.playState === PlayState.GAME_OVER) {
      localStorage.removeItem(`rack_${gameID}`);
      return;
    }
    // Remove stale entry if rack is in server order (user hasn't rearranged).
    if (
      displayedRack.length === props.currentRack.length &&
      displayedRack.every((v, i) => v === props.currentRack[i])
    ) {
      localStorage.removeItem(`rack_${gameID}`);
      return;
    }
    const timer = setTimeout(() => {
      localStorage.setItem(`rack_${gameID}`, JSON.stringify(displayedRack));
    }, 500);
    return () => clearTimeout(timer);
  }, [
    gameID,
    displayedRack,
    examinableGameContext.playState,
    props.currentRack,
  ]);

  useEffect(() => {
    // Stop the clock if we unload the board panel.
    return () => {
      stopClock();
    };
  }, [stopClock]);

  useEffect(() => {
    const bag = { ...gameContext.pool };
    for (let i = 0; i < props.currentRack.length; i += 1) {
      bag[props.currentRack[i]] -= 1;
    }
    const tilesRemaining =
      Object.values(bag).reduce((acc, cur) => {
        return acc + cur;
      }, 0) - tileRules(props.alphabet).rackSize;
    // Subtract a full opponent rack, won't matter when the
    // rack is smaller than that because past the threshold by then
    if (isSpanish(props.lexicon)) {
      setExchangeAllowed(
        tilesRemaining >= 1 || props.boardEditingMode === true,
      );
    } else {
      setExchangeAllowed(
        tilesRemaining >= tileRules(props.alphabet).exchangeLimit ||
          props.boardEditingMode === true,
      );
    }
  }, [
    gameContext.pool,
    props.alphabet,
    props.currentRack,
    props.boardEditingMode,
    props.lexicon,
    setExchangeAllowed,
  ]);

  useEffect(() => {
    if (
      examinableGameContext.playState === PlayState.WAITING_FOR_FINAL_PASS &&
      isMyTurn
    ) {
      const finalAction = (
        <>
          Your opponent has played their final tiles. You must{" "}
          <span
            className="message-action"
            onClick={() => makeMove("pass")}
            role="button"
          >
            pass
          </span>{" "}
          or{" "}
          <span
            className="message-action"
            role="button"
            onClick={() => makeMove("challenge")}
          >
            challenge
          </span>
          .
        </>
      );

      message.info(
        {
          content: finalAction,
          className: "board-hud-message",
          key: "board-messages",
        },
        15,
      );
    }
  }, [examinableGameContext.playState, isMyTurn, makeMove, message]);

  useEffect(() => {
    if (!props.events.length) {
      return;
    }
    const evt = props.events[props.events.length - 1];
    const evtNickname = nicknameFromEvt(evt, props.playerMeta);
    if (evtNickname === props.username) {
      return;
    }
    let boardMessage = null;
    switch (evt.type) {
      case GameEvent_Type.PASS:
        boardMessage = `${evtNickname} passed`;
        break;
      case GameEvent_Type.EXCHANGE:
        boardMessage = `${evtNickname} exchanged ${
          evt.exchanged ||
          (isOMGNums(props.alphabet)
            ? singularCount(evt.numTilesFromRack, "tile", "tiles")
            : evt.numTilesFromRack)
        }`;
        break;
    }
    if (boardMessage && !props.puzzleMode) {
      message.info(
        {
          content: boardMessage,
          className: "board-hud-message",
          key: "board-messages",
        },
        3,
        undefined,
      );
    }
  }, [
    props.alphabet,
    props.events,
    props.playerMeta,
    props.username,
    props.puzzleMode,
    message,
  ]);

  // In OMGNums the digits are tiles, and so no shortcuts.
  const equations = isOMGNums(props.alphabet);
  // The digits typed after a "[", for a tile of 10 to 20; null when none are.
  const numberTyped = useRef<string | null>(null);

  const numTurns = examinableGameContext.turns.length;
  // Rack editor prefill when opened with Space; null shows the current rack.
  // The lab's what-if sets the rack under the board, that of the player to
  // move, with the same editor the board editor has.
  const [analyzerLab] = useLocalStorageBool(ANALYZER_LAB_KEY);
  const [labWhatIf] = useLocalStorageBool(ANALYZER_LAB_WHAT_IF_KEY);
  const { setRackWhatIf } = useExamineStoreContext();
  // Never in one's own game in play, which shows no analysis.
  const whatIfRackEditing =
    !equations &&
    !props.boardEditingMode &&
    isExamining &&
    analyzerLab &&
    labWhatIf &&
    !props.examiningOwnGameInPlay;
  const [rackEditorPrefill, setRackEditorPrefill] =
    useState<MachineWord | null>(null);

  useEffect(() => {
    // Set the current mode to "NORMAL" if we are editing the board,
    // and the user is moving around the analyzer. This prevents keeping
    // the rack editor or other modals open.
    if (props.boardEditingMode) {
      setCurrentMode("NORMAL");
    }
  }, [numTurns, props.boardEditingMode, setCurrentMode]);

  const squareClicked = useCallback(
    (row: number, col: number) => {
      if (board.letterAt(row, col) !== EmptyBoardSpaceMachineLetter) {
        // If there is a tile on this square, ignore the click.
        return;
      }
      setArrowProperties(nextArrowPropertyState(arrowProperties, row, col));
      handleUnsetHover?.();
    },
    [arrowProperties, board, handleUnsetHover, setArrowProperties],
  );

  // The board's typing field: a hidden text field the board's keys go to once
  // a key has been pressed on the board, so a character the OS makes from
  // several keys (a dead key's ü, Alt+0228, an input method's, a compose
  // key's) reaches the board as typed. Its keys still come to the board's
  // own handler, as before; a tap or a click never focuses it.
  const typingField = useRef<HTMLInputElement>(null);
  // whether the last keydown typed its own character; and whether Shift was
  // held for it, which a character composed from it takes (a letter's case
  // says only Caps Lock)
  const keydownTyped = useRef(false);
  const keydownShift = useRef(false);

  const keydown = useCallback(
    (evt: React.KeyboardEvent) => {
      keydownShift.current = evt.shiftKey;
      if (evt.nativeEvent.isComposing || evt.key === "Process") {
        // An input method is still making a character (a dead key's accent,
        // a compose sequence): the typing field types it once it is made.
        keydownTyped.current = false;
        return;
      }
      // A character made with Alt/Opt (AltGr is Ctrl+Alt) is typed as itself
      // when it is one of this game's tiles: Opt+a is a Norwegian game's Å.
      const altTile =
        evt.altKey && !evt.metaKey && isAltTileKey(evt.key, props.alphabet);
      // whether this key types its own character, so the text it leaves in
      // the typing field is not typed again
      keydownTyped.current =
        altTile ||
        (evt.key.length === 1 && !evt.ctrlKey && !evt.altKey && !evt.metaKey);
      if ((evt.ctrlKey || evt.altKey || evt.metaKey) && !altTile) {
        // Alt+3 should not challenge. Ignore Ctrl, Alt/Opt, and Win/Cmd.
        return;
      }
      let { key } = evt;
      // Neutralize caps lock to prevent accidental blank usage.
      if (key.length === 1) {
        if (!evt.shiftKey && key >= "A" && key <= "Z") {
          // Without shift, can only type lowercase.
          key = key.toLowerCase();
        } else if (evt.shiftKey && key >= "a" && key <= "z") {
          // With shift, can only type uppercase.
          key = key.toUpperCase();
        }
      }

      if (currentMode === "BLIND") {
        handleBlindfoldKeydown(evt, {
          key,
          blindfoldCommand,
          setBlindfoldCommand,
          blindfoldUseNPA,
          setBlindfoldUseNPA,
          isMyTurn,
          pool: gameContext.pool,
          players: gameContext.players,
          board: gameContext.board,
          turns: gameContext.turns,
          playState: examinableGameContext.playState,
          p0Time: examinableTimerContext.p0,
          p1Time: examinableTimerContext.p1,
          playerMeta,
          username,
          exchangeAllowed,
          setCurrentMode,
          makeMove,
          gameDone: props.gameDone,
          handleNeitherShortcut,
          setArrowProperties,
          nicknameFromEvt,
          currentRack: props.currentRack,
          alphabet: props.alphabet,
        });
      } else if (currentMode === "NORMAL") {
        if (
          key.toUpperCase() === ";" &&
          localStorage?.getItem("enableBlindfoldMode") === "true"
        ) {
          evt.preventDefault();
          if (handleNeitherShortcut.current) handleNeitherShortcut.current();
          setCurrentMode("BLIND");
          return;
        }
        if (equations) {
          const typed = numberTyped.current;
          numberTyped.current = null;
          if (key === "[") {
            evt.preventDefault();
            numberTyped.current = "";
            return;
          }
          if (typed !== null && /^[0-9]$/.test(key)) {
            if (typed === "") {
              evt.preventDefault();
              numberTyped.current = key;
              return;
            }
            key = `[${typed}${key}]`;
          }
        }
        if (key === "6" && !equations) {
          evt.preventDefault();
          flipBoard();
          return;
        }
        if (isMyTurn && !props.gameDone && !equations) {
          if (key === "2") {
            evt.preventDefault();
            if (handlePassShortcut.current) handlePassShortcut.current();
            return;
          }
          if (key === "3") {
            evt.preventDefault();
            if (handleChallengeShortcut.current)
              handleChallengeShortcut.current();
            return;
          }
          if (key === "4" && exchangeAllowed) {
            evt.preventDefault();
            if (handleNeitherShortcut.current) handleNeitherShortcut.current();
            setCurrentMode("EXCHANGE_MODAL");
            return;
          }
          if (key === "$" && exchangeAllowed) {
            evt.preventDefault();
            makeMove("exchange", props.currentRack);
            return;
          }
        }
        if (
          key === " " &&
          whatIfRackEditing &&
          !arrowProperties.show &&
          placedTiles.size === 0
        ) {
          // Space opens the rack editor on the rack as it is.
          evt.preventDefault();
          setRackEditorPrefill(null);
          setCurrentMode("EDITING_RACK");
          return;
        }
        if (
          key === " " &&
          props.boardEditingMode &&
          !arrowProperties.show &&
          placedTiles.size === 0 &&
          !props.gameDone
        ) {
          // Space opens the rack editor with the on-turn player's leave.
          evt.preventDefault();
          let leave: MachineWord = [];
          try {
            leave = rackToMachineWord(
              retainedLeave(
                examinableGameContext.turns,
                examinableGameContext.onturn,
              ),
              props.alphabet,
            );
          } catch {
            // Fall back to an empty rack.
          }
          setRackEditorPrefill(leave);
          setCurrentMode("EDITING_RACK");
          return;
        }
        if (key === "ArrowLeft" || key === "ArrowRight") {
          evt.preventDefault();
          setArrowProperties({
            ...arrowProperties,
            horizontal: !arrowProperties.horizontal,
          });
          return;
        }
        if (key === "ArrowDown") {
          evt.preventDefault();
          recallTiles();
          return;
        }
        if (key === "ArrowUp") {
          evt.preventDefault();
          shuffleTiles();
          return;
        }
        if (key === EnterKey) {
          evt.preventDefault();
          // as a tap on Play, which may ask first (game_controls.tsx)
          if (handlePlayShortcut.current) handlePlayShortcut.current();
          else makeMove("commit");
          return;
        }
        if (key === "?") {
          return;
        }
        // This should return a new set of arrow properties, and also set
        // some state further up (the tiles layout with a "just played" type
        // marker)
        const handlerReturn = handleKeyPress(
          arrowProperties,
          props.board,
          key,
          displayedRack,
          placedTiles,
          props.alphabet,
          props.boardEditingMode,
          examinableGameContext.pool,
        );

        if (handlerReturn === null) {
          return;
        }
        evt.preventDefault();

        setDisplayedRack(handlerReturn.newDisplayedRack);
        setArrowProperties(handlerReturn.newArrow);
        setPlacedTiles(handlerReturn.newPlacedTiles);
        setPlacedTilesTempScore(handlerReturn.playScore);
      }
    },
    [
      arrowProperties,
      blindfoldCommand,
      blindfoldUseNPA,
      examinableGameContext.playState,
      examinableTimerContext.p0,
      examinableTimerContext.p1,
      examinableGameContext.pool,
      examinableGameContext.turns,
      examinableGameContext.onturn,
      flipBoard,
      gameContext.pool,
      gameContext.board,
      gameContext.players,
      gameContext.turns,
      props.alphabet,
      props.boardEditingMode,
      whatIfRackEditing,
      equations,
      playerMeta,
      username,
      currentMode,
      displayedRack,
      exchangeAllowed,
      setDisplayedRack,
      setPlacedTiles,
      setPlacedTilesTempScore,
      setBlindfoldCommand,
      setBlindfoldUseNPA,
      isMyTurn,
      makeMove,
      placedTiles,
      props.board,
      props.currentRack,
      props.gameDone,
      recallTiles,
      shuffleTiles,
      setCurrentMode,
      setArrowProperties,
      handlePassShortcut,
      handleNeitherShortcut,
      handleChallengeShortcut,
      handlePlayShortcut,
    ],
  );

  // What the typing field holds, typed as a key on the board would be, unless
  // the key that left it there typed it already; the field is then emptied.
  const typeFromField = useCallback(() => {
    const field = typingField.current;
    if (!field) return;
    const text = field.value;
    field.value = "";
    if (keydownTyped.current || !isTileKey(text, props.alphabet)) return;
    // Shift as held for the keys that made it, so Caps Lock makes no blank,
    // as it makes none for a-z
    const shiftKey = keydownShift.current;
    keydown({
      key: shiftKey ? text.toUpperCase() : text.toLowerCase(),
      shiftKey,
      ctrlKey: false,
      altKey: false,
      metaKey: false,
      nativeEvent: { isComposing: false },
      preventDefault: () => {},
    } as unknown as React.KeyboardEvent);
  }, [keydown, props.alphabet]);

  const handleTileDrop = useCallback(
    (row: number, col: number, rackIndex = -1, tileIndex = -1) => {
      const handlerReturn = handleDroppedTile(
        row,
        col,
        props.board,
        displayedRack,
        placedTiles,
        rackIndex,
        tileIndex,
        props.alphabet,
      );
      if (handlerReturn === null) {
        return;
      }
      setDisplayedRack(handlerReturn.newDisplayedRack);
      setPlacedTiles(handlerReturn.newPlacedTiles);
      setPlacedTilesTempScore(handlerReturn.playScore);
      setArrowProperties({ row: 0, col: 0, horizontal: false, show: false });
      if (handlerReturn.isUndesignated) {
        setCurrentMode("BLANK_MODAL");
      }
    },
    [
      displayedRack,
      placedTiles,
      props.alphabet,
      props.board,
      setDisplayedRack,
      setPlacedTilesTempScore,
      setPlacedTiles,
      setArrowProperties,
      setCurrentMode,
    ],
  );

  // A blank on the rack is given a letter to try, one step at a time (see
  // isRackBlank): a reminder only, kept with the tile as the rack moves.
  const stepBlank = useCallback(
    (rackIndex: number, delta: number) => {
      const ml = displayedRack[rackIndex];
      if (ml === undefined || !isRackBlank(ml)) return;
      const rack = [...displayedRack];
      rack[rackIndex] = stepBlankLabel(
        ml,
        delta,
        blankLetters(props.alphabet).length + 1,
      );
      setDisplayedRack(rack);
    },
    [displayedRack, props.alphabet, setDisplayedRack],
  );

  const [labelBlanks] = useLocalStorageBool(BLANK_LETTERS_KEY);
  // turned off, here or in another tab, the blanks on the rack show no
  // letter again, before the rack is drawn
  useLayoutEffect(() => {
    if (labelBlanks) return;
    if (displayedRack.some((ml) => ml > EmptyRackSpaceMachineLetter)) {
      setDisplayedRack(displayedRack.map(plainRackTile));
    }
  }, [labelBlanks, displayedRack, setDisplayedRack]);

  const clickToBoard = useCallback(
    (rackIndex: number) => {
      if (
        !arrowProperties.show ||
        arrowProperties.row >= props.board.dim ||
        arrowProperties.col >= props.board.dim
      ) {
        return null;
      }
      const handlerReturn = handleDroppedTile(
        arrowProperties.row,
        arrowProperties.col,
        props.board,
        displayedRack,
        placedTiles,
        rackIndex,
        uniqueTileIdx(arrowProperties.row, arrowProperties.col),
        props.alphabet,
      );
      if (handlerReturn === null) {
        return;
      }
      setDisplayedRack(handlerReturn.newDisplayedRack);
      setPlacedTiles(handlerReturn.newPlacedTiles);
      setPlacedTilesTempScore(handlerReturn.playScore);
      if (handlerReturn.isUndesignated) {
        setCurrentMode("BLANK_MODAL");
      }
      // Create an ephemeral tile map with unique keys.
      const ephTileMap: { [tileIdx: number]: EphemeralTile } = {};
      handlerReturn.newPlacedTiles.forEach((t) => {
        ephTileMap[uniqueTileIdx(t.row, t.col)] = t;
      });

      setArrowProperties(
        nextArrowStateAfterTilePlacement(
          arrowProperties,
          ephTileMap,
          1,
          props.board,
        ),
      );
    },
    [
      arrowProperties,
      displayedRack,
      placedTiles,
      props.alphabet,
      setDisplayedRack,
      setPlacedTiles,
      setPlacedTilesTempScore,
      props.board,
      setArrowProperties,
      setCurrentMode,
    ],
  );

  const handleBoardTileClick = useCallback(
    (ml: MachineLetter) => {
      if (isUndecided(ml, props.alphabet)) {
        setCurrentMode("BLANK_MODAL");
      }
    },
    [props.alphabet, setCurrentMode],
  );

  // What the blank modal asks about: the blank, or the choice tile, that was
  // placed and not yet told what it is, the last one placed first.
  const undecidedTile = useMemo(
    () =>
      Array.from(placedTiles)
        .reverse()
        .find((t) => isUndecided(t.letter, props.alphabet))?.letter,
    [placedTiles, props.alphabet],
  );

  const handleBlankSelection = useCallback(
    (letter: MachineLetter) => {
      const handlerReturn = designateBlank(
        props.board,
        placedTiles,
        displayedRack,
        letter,
        props.alphabet,
      );
      if (handlerReturn === null) {
        return;
      }
      setCurrentMode("NORMAL");
      setPlacedTiles(handlerReturn.newPlacedTiles);
      setPlacedTilesTempScore(handlerReturn.playScore);
    },
    [
      displayedRack,
      placedTiles,
      props.alphabet,
      props.board,
      setPlacedTiles,
      setPlacedTilesTempScore,
      setCurrentMode,
    ],
  );

  const handleBlankModalCancel = useCallback(() => {
    setCurrentMode("NORMAL");
  }, [setCurrentMode]);

  const returnToRack = useCallback(
    (rackIndex: number | undefined, tileIndex: number | undefined) => {
      const handlerReturn = returnTileToRack(
        props.board,
        displayedRack,
        placedTiles,
        props.alphabet,
        rackIndex,
        tileIndex,
      );
      if (handlerReturn === null) {
        return;
      }
      setDisplayedRack(handlerReturn.newDisplayedRack);
      setPlacedTiles(handlerReturn.newPlacedTiles);
      setPlacedTilesTempScore(handlerReturn.playScore);
      setArrowProperties({ row: 0, col: 0, horizontal: false, show: false });
    },
    [
      displayedRack,
      placedTiles,
      setPlacedTilesTempScore,
      setDisplayedRack,
      setPlacedTiles,
      props.alphabet,
      props.board,
      setArrowProperties,
    ],
  );

  const showExchangeModal = useCallback(() => {
    setCurrentMode("EXCHANGE_MODAL");
  }, [setCurrentMode]);

  const handleExchangeModalOk = useCallback(
    (exchangedTiles: Array<MachineLetter>) => {
      setCurrentMode("NORMAL");
      exchangedBlanksRef.current = exchangedTiles.filter(
        (ml) => ml === BlankMachineLetter,
      ).length;
      makeMove("exchange", exchangedTiles);
    },
    [makeMove, setCurrentMode],
  );

  const rematch = useCallback(() => {
    const evt = create(SeekRequestSchema);
    const receiver = create(MatchUserSchema);

    let opp = "";
    playerMeta.forEach((p) => {
      if (!(p.nickname === username)) {
        opp = p.nickname;
      }
    });

    if (observer) {
      return;
    }

    receiver.displayName = opp;
    evt.receivingUser = receiver;
    evt.receiverIsPermanent = true;
    evt.userState = SeekState.READY;

    evt.rematchFor = gameID;
    if (props.tournamentID) {
      evt.tournamentId = props.tournamentID;
    }
    sendSocketMsg(
      encodeToSocketFmt(
        MessageType.SEEK_REQUEST,
        toBinary(SeekRequestSchema, evt),
      ),
    );

    notification.info({
      message: "Rematch",
      description: `Sent rematch request to ${opp}`,
    });
  }, [
    observer,
    gameID,
    playerMeta,
    sendSocketMsg,
    username,
    props.tournamentID,
    notification,
  ]);

  const handleKeyDown = useCallback(
    (e: React.KeyboardEvent<Element>) => {
      // A key pressed on the board itself: the keys after it go through the
      // typing field, still to this handler.
      if (e.target === e.currentTarget && currentMode !== "EDITING_RACK") {
        typingField.current?.focus({ preventScroll: true });
      }
      if (drawingCanBeEnabled) {
        // To activate a drawing hotkey, type 0, then the hotkey.
        if (currentMode === "NORMAL" || currentMode === "DRAWING_HOTKEY") {
          if (e.ctrlKey || e.altKey || e.metaKey) {
            // Do not prevent Ctrl+0/Cmd+0.
          } else {
            if (currentMode === "DRAWING_HOTKEY") {
              e.preventDefault();
              setCurrentMode("NORMAL");
              handleDrawingKeyDown(e);
              return;
            }
            if (e.key === "0" && !equations) {
              e.preventDefault();
              setCurrentMode("DRAWING_HOTKEY");
              console.log(drawingConsoleInstructions);
              return;
            }
          }
        }
      }
      if (e.ctrlKey || e.altKey || e.metaKey) {
        // If a modifier key is held, never mind.
      } else {
        // prevent page from scrolling
        if (e.key === "ArrowDown" || e.key === "ArrowUp" || e.key === " ") {
          e.preventDefault();
        }
      }
      keydown(e);
    },
    [
      currentMode,
      drawingCanBeEnabled,
      equations,
      handleDrawingKeyDown,
      keydown,
      setCurrentMode,
    ],
  );

  // Removed auto-open rack editor - users can now type directly on the board
  // without setting a rack first in editor mode (rack inference handles it)
  useEffect(() => {
    // This used to auto-open the rack editor when the rack was empty,
    // but now we allow typing directly on the board in editor mode
    // The backend will infer the rack from the placed tiles
  }, [currentMode, props.boardEditingMode, props.currentRack, setCurrentMode]);

  useEffect(() => {
    if (
      currentMode === "WAITING_FOR_RACK_EDIT" &&
      props.currentRack.filter((v) => v !== EmptyRackSpaceMachineLetter)
        .length > 0
    ) {
      setCurrentMode("NORMAL");
    }
  }, [currentMode, props.currentRack, setCurrentMode]);

  // Just put this in onKeyPress to block all typeable keys so that typos from
  // placing a tile not on rack also do not trigger type-to-find on firefox.
  const preventFirefoxTypeToSearch = useCallback(
    (e: { preventDefault: () => void; target: EventTarget }) => {
      // the typing field takes its keys' characters, to type them
      if (currentMode !== "EDITING_RACK" && e.target !== typingField.current) {
        e.preventDefault();
      }
    },
    [currentMode],
  );

  const metadataClient = useClient(GameMetadataService);

  const handlePass = useCallback(() => makeMove("pass"), [makeMove]);
  const handleResign = useCallback(() => makeMove("resign"), [makeMove]);
  const handleChallenge = useCallback(() => makeMove("challenge"), [makeMove]);
  const handleCommit = useCallback(() => makeMove("commit"), [makeMove]);
  // What Play (or Enter) asks first, when the setting is on: wherever tiles
  // are played, a game, a puzzle, or the editor (which examines, but plays),
  // and only for tiles that make a play, so anything else gets the warning it
  // always has. No score while scoring is practiced by hand, as the tentative
  // score is hidden then (tentative_score.tsx).
  const [confirmPlay] = useLocalStorageBool(CONFIRM_PLAY_KEY);
  const [hidePool] = useLocalStorageBool("hidePool");
  const playConfirm = useMemo(() => {
    if (
      !confirmPlay ||
      (isExamining && !boardEditingMode) ||
      pendingExchangeTiles
    ) {
      return undefined;
    }
    const play = tilesetToMoveDisplay(placedTiles, board, props.alphabet);
    if (!play) {
      return undefined;
    }
    return placedTilesTempScore === undefined || hidePool
      ? `Play ${play}?`
      : `Play ${play} for ${placedTilesTempScore}?`;
  }, [
    confirmPlay,
    hidePool,
    boardEditingMode,
    isExamining,
    pendingExchangeTiles,
    placedTiles,
    board,
    props.alphabet,
    placedTilesTempScore,
  ]);
  const handleExportGCG = useCallback(
    () => gcgExport(props.gameID, props.playerMeta, metadataClient),
    [props.gameID, props.playerMeta, metadataClient],
  );
  const handleExchangeTilesCancel = useCallback(() => {
    setCurrentMode("NORMAL");
  }, [setCurrentMode]);

  const handleChallengeConfirm = useCallback(
    (selectedIndices: number[]) => {
      const moveEvt = challengeMoveEvent(gameID, selectedIndices);
      sendGameplayEvent(moveEvt);
      setChallengeModalVisible(false);
    },
    [gameID, sendGameplayEvent],
  );

  const handleChallengeCancel = useCallback(() => {
    setChallengeModalVisible(false);
  }, []);
  const handleRequestAbort = useCallback(() => {
    sendMetaEvent(GameMetaEvent_EventType.REQUEST_ABORT);
  }, [sendMetaEvent]);
  const handleNudge = useCallback(() => {
    sendMetaEvent(GameMetaEvent_EventType.REQUEST_ADJUDICATION);
  }, [sendMetaEvent]);
  const showAbort = useMemo(() => {
    // This hardcoded number is also on the backend.
    const isCorrespondence = props.gameMode === 1;
    if (isCorrespondence) return false;
    return !props.vsBot && gameContext.turns.length <= 7;
  }, [gameContext.turns, props.vsBot, props.gameMode]);
  const showNudge = useMemo(() => {
    // Only show nudge if this is not a tournament/club game and it's not our turn.
    const isCorrespondence = props.gameMode === GameMode.CORRESPONDENCE;
    if (isCorrespondence) return false;
    return !isMyTurn && !props.vsBot && props.tournamentID === "";
  }, [isMyTurn, props.tournamentID, props.vsBot, props.gameMode]);
  const isCorrespondenceGame = props.gameMode === GameMode.CORRESPONDENCE;
  const anonymousTourneyViewer =
    props.tournamentID && props.anonymousViewer && !props.gameDone;
  const correspondenceSpectator =
    isCorrespondenceGame && !props.gameDone && props.currentRack.length === 0;
  const nonDirectorAnalyzerDisallowed =
    props.tournamentNonDirectorObserver && props.tournamentPrivateAnalysis;
  const stillWaitingForGameToStart =
    props.currentRack.length === 0 &&
    !props.gameDone &&
    examinableGameContext.playState !== PlayState.WAITING_FOR_FINAL_PASS &&
    !props.boardEditingMode;
  let gameMetaMessage;
  let hiddenRackSize: number | undefined;
  if (examinableGameEndMessage) {
    gameMetaMessage = examinableGameEndMessage;
  } else if (correspondenceSpectator && whatIfRackEditing) {
    // no message: the rack row stays, empty, so a what-if rack can be set
    // for the hidden one
  } else if (correspondenceSpectator) {
    gameMetaMessage = "Tiles are hidden for correspondence game spectators";
    // the tiles shown face down, as many as the rack holds
    hiddenRackSize =
      examinableGameContext.hiddenRackSizes?.[examinableGameContext.onturn];
  } else if (anonymousTourneyViewer) {
    gameMetaMessage = "Log in or register to see player tiles";
  } else if (stillWaitingForGameToStart) {
    gameMetaMessage = "Waiting for game to start...";
    if (gameContext.gameDocument?.uid) {
      gameMetaMessage = "Waiting for rack information...";
    }
  } else if (props.puzzleMode && props.anonymousViewer) {
    gameMetaMessage = "Log in or register to start solving puzzles";
  }

  // playerOrder enum seems to ensure we can only have two-player games :-(
  const myId = useMemo(() => {
    const myPlayerOrder = gameContext.nickToPlayerOrder[props.username];
    return myPlayerOrder === "p0" ? 0 : myPlayerOrder === "p1" ? 1 : null;
  }, [gameContext.nickToPlayerOrder, props.username]);

  const tileColorId =
    (props.gameDone ? null : myId) ?? examinableGameContext.onturn;

  // The board the placed tiles go on, if not the game's own.
  const shownBoard =
    placedTilesBoard?.placedTiles === placedTiles
      ? placedTilesBoard
      : undefined;

  // Challenge is only valid when it's my turn AND the last event was a tile placement by the opponent.
  const lastEvent =
    examinableGameContext.turns[examinableGameContext.turns.length - 1];
  const challengeAllowed =
    isMyTurn &&
    !!lastEvent &&
    lastEvent.type === GameEvent_Type.TILE_PLACEMENT_MOVE;

  const showControlsForGame = !anonymousTourneyViewer && !props.puzzleMode;
  const authedSolvingPuzzle = props.puzzleMode && !props.anonymousViewer;

  let gameControls = null;

  if (showControlsForGame || authedSolvingPuzzle || boardEditingMode) {
    gameControls = (
      <GameControls
        isExamining={isExamining}
        myTurn={authedSolvingPuzzle || boardEditingMode ? true : isMyTurn}
        finalPassOrChallenge={
          examinableGameContext.playState === PlayState.WAITING_FOR_FINAL_PASS
        }
        allowAnalysis={
          authedSolvingPuzzle
            ? props.puzzleSolved !== PuzzleStatus.UNANSWERED
            : nonDirectorAnalyzerDisallowed
              ? examinableGameContext.playState === PlayState.GAME_OVER
              : true
        }
        exchangeAllowed={exchangeAllowed}
        observer={authedSolvingPuzzle || boardEditingMode ? false : observer}
        onRecall={recallTiles}
        // as arranged, tiles on the board after it (New tiles apart on)
        rack={checkedRack(
          displayedRack,
          placedAsRackTiles(placedTiles, props.alphabet),
          props.currentRack,
          drawnApart,
        )
          .map((ml) =>
            equations
              ? machineLetterToRune(plainRackTile(ml), props.alphabet)
              : machineLetterToDisplayedTile(ml, props.alphabet),
          )
          .join("")}
        showExchangeModal={showExchangeModal}
        onPass={handlePass}
        onResign={handleResign}
        onRequestAbort={handleRequestAbort}
        onNudge={handleNudge}
        challengeAllowed={
          authedSolvingPuzzle || boardEditingMode ? true : challengeAllowed
        }
        onChallenge={handleChallenge}
        onCommit={handleCommit}
        playConfirm={playConfirm}
        onRematch={props.handleAcceptRematch ?? rematch}
        onExamine={() => handleExamineStart(props.gameDone)}
        onExportGCG={handleExportGCG}
        onFlipBoard={flipBoard}
        showNudge={authedSolvingPuzzle ? false : showNudge}
        showAbort={authedSolvingPuzzle ? false : showAbort}
        showRematch={
          authedSolvingPuzzle ? false : examinableGameEndMessage !== ""
        }
        gameEndControls={
          authedSolvingPuzzle
            ? props.puzzleSolved !== PuzzleStatus.UNANSWERED
            : props.annotated && !isExamining
              ? true
              : examinableGameEndMessage !== "" || props.gameDone
        }
        tournamentSlug={props.tournamentSlug}
        tournamentPairedMode={props.tournamentPairedMode}
        isLeagueGame={!!props.leagueID}
        examineInPlay={!authedSolvingPuzzle}
        lexicon={props.lexicon}
        challengeRule={props.challengeRule}
        setHandlePassShortcut={setHandlePassShortcut}
        setHandlePlayShortcut={setHandlePlayShortcut}
        setHandleChallengeShortcut={setHandleChallengeShortcut}
        setHandleNeitherShortcut={setHandleNeitherShortcut}
        exitableExaminer={props.exitableExaminer}
        puzzleMode={props.puzzleMode}
        boardEditingMode={props.boardEditingMode}
        annotated={props.annotated}
        hasNextCorresGame={props.hasNextCorresGame}
        corresGamesWaiting={props.corresGamesWaiting}
        onNextCorresGame={props.onNextCorresGame}
      />
    );
  }

  const gameBoard = (
    <div
      id="board-container"
      ref={boardContainer}
      className="board-container"
      onKeyDown={handleKeyDown}
      onKeyPress={preventFirefoxTypeToSearch}
      tabIndex={-1}
      role="textbox"
    >
      <input
        ref={typingField}
        className="board-typing-field"
        // no on-screen keyboard for it: it is only ever focused by a key
        inputMode="none"
        tabIndex={-1}
        // a screen reader, in blindfold mode above all, hears it as the
        // board it types on
        aria-label="Board"
        autoComplete="off"
        autoCorrect="off"
        autoCapitalize="off"
        spellCheck={false}
        onInput={(e) => {
          if (!(e.nativeEvent as InputEvent).isComposing) typeFromField();
        }}
        onCompositionEnd={typeFromField}
      />
      <GameBoard
        tileColorId={tileColorId}
        gridSize={props.board.dim}
        gridLayout={props.board.gridLayout}
        handleBoardTileClick={handleBoardTileClick}
        handleTileDrop={handleTileDrop}
        tilesLayout={shownBoard?.letters ?? props.board.letters}
        lastPlayedTiles={
          shownBoard?.lastPlayedTiles ?? examinableGameContext.lastPlayedTiles
        }
        playerOfTileAt={
          shownBoard?.playerOfTileAt ?? examinableGameContext.playerOfTileAt
        }
        tentativeTiles={placedTiles}
        tentativeTileScore={placedTilesTempScore}
        squareClicked={squareClicked}
        placementArrowProperties={arrowProperties}
        handleSetHover={props.handleSetHover}
        handleUnsetHover={props.handleUnsetHover}
        definitionPopover={props.definitionPopover}
        alphabet={props.alphabet}
        recallOneTile={recallOneTile}
        flipped={boardOrientation.flipped}
        animateFlip={boardOrientation.animate}
        onFlipBoard={flipBoard}
      />

      {gameMetaMessage && !props.puzzleMode ? (
        <>
          {hiddenRackSize ? <HiddenRack count={hiddenRackSize} /> : null}
          <GameMetaMessage message={gameMetaMessage} />
        </>
      ) : (
        <Affix offsetTop={126} className="rack-affix">
          <div className="rack-container">
            <Tooltip
              title="Reset Rack &darr;"
              placement="bottomRight"
              mouseEnterDelay={0.1}
              mouseLeaveDelay={0.01}
              color={colorPrimary}
            >
              <Button
                shape="circle"
                icon={<ArrowDownOutlined />}
                type="primary"
                onClick={recallTiles}
              />
            </Tooltip>
            {(props.boardEditingMode || whatIfRackEditing) && (
              <Tooltip
                title="Edit Rack (Space)"
                placement="bottomRight"
                mouseEnterDelay={0.1}
                mouseLeaveDelay={0.01}
                color={colorPrimary}
              >
                <Button
                  shape="circle"
                  icon={<EditOutlined />}
                  type="primary"
                  onClick={() => {
                    setRackEditorPrefill(null);
                    setCurrentMode("EDITING_RACK");
                  }}
                />
              </Tooltip>
            )}
            {/* the rack set in a dialog, as the blank is designated: typed,
                or tile by tile from the alphabet's */}
            <Modal
              className="rack-modal"
              title="Set the rack"
              open={currentMode === "EDITING_RACK"}
              onCancel={() => setCurrentMode("NORMAL")}
              // its tiles' rows, seven tiles wide, inside its padding
              width={390}
              footer={null}
              destroyOnHidden
            >
              <RackEditor
                tileColorId={tileColorId}
                boardLetters={props.board.letters}
                currentRack={
                  rackEditorPrefill ?? displayedRack.map(plainRackTile)
                }
                alphabet={props.alphabet}
                rackCallback={(rack: MachineWord) => {
                  if (whatIfRackEditing) {
                    // a rack made up on the position examined, for the
                    // player to move, any tile off the board
                    const of = whatIfSideOf(examinableGameContext);
                    if (!of) {
                      setCurrentMode("NORMAL");
                      return;
                    }
                    if (whatIfRack(rack, of.side) === null) {
                      message.warning({
                        content: whatIfRackRefusal(
                          rack,
                          of.side,
                          props.alphabet,
                        ),
                        duration: WHAT_IF_RACK_WARNING_SECONDS,
                      });
                      return;
                    }
                    setRackWhatIf(of.side.playerIndex, rack);
                    setCurrentMode("NORMAL");
                    return;
                  }
                  if (props.changeCurrentRack) {
                    props.changeCurrentRack(
                      rack,
                      examinableGameContext.turns.length,
                    );
                  }
                  setCurrentMode("WAITING_FOR_RACK_EDIT");
                }}
                cancelCallback={() => setCurrentMode("NORMAL")}
              />
            </Modal>
            <Rack
              tileColorId={tileColorId}
              letters={displayedRack}
              grabbable
              returnToRack={returnToRack}
              onTileClick={clickToBoard}
              onBlankStep={
                labelBlanks && !arrowProperties.show ? stepBlank : undefined
              }
              rearrangeRack={rearrangeRack}
              alphabet={props.alphabet}
            />
            <Tooltip
              title="Shuffle &uarr;"
              placement="bottomLeft"
              mouseEnterDelay={0.1}
              mouseLeaveDelay={0.01}
              color={colorPrimary}
            >
              <Button
                shape="circle"
                icon={<SyncOutlined />}
                type="primary"
                onClick={shuffleTiles}
                autoFocus={true}
              />
            </Tooltip>
          </div>
        </Affix>
      )}
      {gameMetaMessage && props.puzzleMode && (
        <GameMetaMessage message={gameMetaMessage} />
      )}
      <TilePreview gridDim={props.board.dim} />
      {gameControls}
      <ExchangeTiles
        tileColorId={tileColorId}
        alphabet={props.alphabet}
        rack={props.currentRack}
        modalVisible={currentMode === "EXCHANGE_MODAL"}
        onOk={handleExchangeModalOk}
        onCancel={handleExchangeTilesCancel}
      />
      <ChallengeWordsModal
        wordsFormed={lastWordsFormed}
        onCancel={handleChallengeCancel}
        onConfirm={handleChallengeConfirm}
        modalVisible={challengeModalVisible}
        challengeRule={props.challengeRule}
      />
      <Modal
        className="blank-modal"
        title={
          undecidedTile === undefined || undecidedTile === BlankMachineLetter
            ? "Designate your blank"
            : `Play the ${machineLetterToDisplayedTile(undecidedTile, props.alphabet)} as`
        }
        open={currentMode === "BLANK_MODAL"}
        onCancel={handleBlankModalCancel}
        width={360}
        footer={null}
      >
        <BlankSelector
          tileColorId={tileColorId}
          handleSelection={handleBlankSelection}
          alphabet={props.alphabet}
          tile={undecidedTile}
        />
      </Modal>
    </div>
  );
  return (
    <DndProvider backend={MultiBackend} options={MultiBackendOptions}>
      {gameBoard}
    </DndProvider>
  );
});
