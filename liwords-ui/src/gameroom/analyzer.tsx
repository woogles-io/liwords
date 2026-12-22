import React, {
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { App, Button, Card, Switch, Tooltip } from "antd";
import { BulbOutlined, RobotOutlined } from "@ant-design/icons";
import MacondoIcon from "../assets/macondo.svg?react";
import { openAnalysisBoard } from "../analysis_board/analysis_board";
import { useQuery, useMutation } from "@connectrpc/connect-query";
import { roomToGive } from "../chat/chat";
import { Giver, useGrowToWindowBottom } from "../utils/grow_to_window_bottom";
import { flashError } from "../utils/hooks/connect";
import { useLocalStorageBool } from "../utils/use_local_storage";
import {
  GetAnalysisStatusResponse_JobStatus,
  RequestAnalysisResponse_Status,
} from "../gen/api/proto/analysis_service/analysis_service_pb";
import {
  getAnalysisStatus,
  requestAnalysis as requestBestBotAnalysis,
} from "../gen/api/proto/analysis_service/analysis_service-AnalysisService_connectquery";
import {
  ChallengeRule,
  PlayState,
} from "../gen/api/proto/vendored/macondo/macondo_pb";
import { GameType } from "../gen/api/proto/ipc/omgwords_pb";
import { AnalysisFailedReason } from "./analysis_failed_reason";
import { ComputerAnalysis } from "./computer_analysis";
import {
  ANALYZER_LAB_KEY,
  ANALYZER_LAB_WHAT_IF_KEY,
  exchangesBySeat,
} from "./analyzer_lab";
import {
  EndgamePanel,
  LabButtons,
  LabView,
  SimPanel,
  useLabPosition,
  useLabSim,
  usePublishLabHooks,
} from "./analyzer_lab_panels";
import { InferPanel } from "./lab_infer_panel";
import { ThreatsPanel } from "./lab_threats_panel";
import { WhatIfBar } from "./what_if_buttons";
import { defaultLetterDistribution } from "../lobby/sought_game_interactions";
import {
  useExaminableGameContextStoreContext,
  useExamineStoreContext,
  useGameContextStoreContext,
  useTentativeTileContext,
} from "../store/store";
import { getLeaveKey, getLexiconKey, getWolges } from "../wasm/loader";
import { RedoOutlined } from "@ant-design/icons";
import {
  hasTouchPrimaryInput,
  EmptyBoardSpaceMachineLetter,
  EmptyRackSpaceMachineLetter,
  EphemeralTile,
  MachineLetter,
  MachineWord,
} from "../utils/cwgame/common";
import { Unrace } from "../utils/unrace";
import { sortTiles } from "../store/constants";
import {
  GameEvent_Type,
  GameEvent_Direction,
} from "../gen/api/proto/vendored/macondo/macondo_pb";
import { GameState } from "../store/reducers/game_reducer";
import {
  Alphabet,
  machineLetterToRune,
  machineWordToRunes,
  runesToMachineWord,
} from "../constants/alphabets";

type AnalyzerProps = {
  includeCard?: boolean;
  // In the board editor, Space opens the rack editor.
  boardEditingMode?: boolean;
  // An annotated game: Macondo can open it, finished or not.
  annotated?: boolean;
  style?: React.CSSProperties;
};

export type JsonMove =
  | {
      equity: number;
      action: "exchange";
      tiles: Array<number>;
      valid?: boolean;
      invalid_words?: Array<Array<number>>;
    }
  | {
      equity: number;
      action: "play";
      down: boolean;
      lane: number;
      idx: number;
      word: Array<number>;
      score: number;
      valid?: boolean;
      invalid_words?: Array<Array<number>>;
    };

const jsonMoveToKey = (v: JsonMove) => {
  switch (v.action) {
    case "exchange": {
      return JSON.stringify(
        ["action", "tiles"].reduce(
          (h: { [key: string]: unknown }, k: string) => {
            h[k] = (v as { [key: string]: unknown })[k];
            return h;
          },
          {},
        ),
      );
    }
    case "play": {
      return JSON.stringify(
        ["action", "down", "lane", "idx", "word"].reduce(
          (h: { [key: string]: unknown }, k: string) => {
            h[k] = (v as { [key: string]: unknown })[k];
            return h;
          },
          {},
        ),
      );
    }
    default: {
      return JSON.stringify({ invalid_object: v });
    }
  }
};

export type AnalyzerMove = {
  jsonKey: string;
  chosen?: boolean; // true for played, undefined for analyzer-generated moves
  valid?: boolean; // undefined for analyzer-generated moves
  invalid_words?: Array<string>;
  displayMove: string;
  coordinates: string;
  leave: MachineWord;
  leaveWithGaps: MachineWord;
  score: number;
  equity: number;
  row: number;
  col: number;
  vertical: boolean;
  tiles: MachineWord;
  isExchange: boolean;
};

export const wolgesLetterToLiwordsLetter = (i: number) => {
  if (i < 0) {
    // wolges-wasm encodes blanks as negative numbers. Convert to our internal
    // format.
    i = -i | 0x80;
  }
  return i;
};

export const liwordsLetterToWolgesLetter = (i: number) => {
  if ((i & 0x80) > 0) {
    // This is a blank. Convert to a wolges blank.
    return -(i & 0x7f);
  }
  return i;
};

export const wolgesLabelsToLetter = (runes: string, alphabet: Alphabet) => {
  const resp = runesToMachineWord(runes, alphabet);
  return resp.map(liwordsLetterToWolgesLetter);
};

const wolgesLetterToLabel = (i: number, alphabet: Alphabet) => {
  i = wolgesLetterToLiwordsLetter(i);
  return machineLetterToRune(i, alphabet, false, true);
};

export const analyzerMoveFromJsonMove = (
  move: JsonMove,
  dim: number,
  letters: Array<MachineLetter>,
  rackNum: MachineWord,
  alphabet: Alphabet,
): AnalyzerMove => {
  const jsonKey = jsonMoveToKey(move);
  const defaultRet = {
    jsonKey,
    displayMove: "",
    coordinates: "",
    // always leave out leave
    vertical: false,
    col: 0,
    row: 0,
    score: 0,
    equity: 0.0,
    tiles: new Array<MachineLetter>(),
    isExchange: false,
  };

  switch (move.action) {
    case "play": {
      let leaveNum = [...rackNum];
      const leaveWithGaps = [...rackNum];
      let displayMove = "";
      const tilesBeingMoved = new Array<MachineLetter>();
      const vertical = move.down;
      const row = vertical ? move.idx : move.lane;
      const col = vertical ? move.lane : move.idx;
      const rowStr = String(row + 1);
      const colStr = String.fromCharCode(col + 0x41);
      const coordinates = vertical
        ? `${colStr}${rowStr}`
        : `${rowStr}${colStr}`;
      let r = row;
      let c = col;
      let inParen = false;
      for (const t of move.word) {
        if (t === 0) {
          if (!inParen) {
            displayMove += "(";
            inParen = true;
          }
          displayMove += machineLetterToRune(
            letters[r * dim + c],
            alphabet,
            false,
            true,
          );
          tilesBeingMoved.push(0); // through space
        } else {
          if (inParen) {
            displayMove += ")";
            inParen = false;
          }
          const tileLabel = wolgesLetterToLabel(t, alphabet);
          displayMove += tileLabel;
          tilesBeingMoved.push(t);
          // When t is negative, consume blank tile from rack.
          const usedTileIndex = leaveNum.lastIndexOf(Math.max(t, 0));
          if (usedTileIndex >= 0) {
            leaveWithGaps[usedTileIndex] = EmptyRackSpaceMachineLetter;
            leaveNum[usedTileIndex] = EmptyRackSpaceMachineLetter;
          }
        }
        if (vertical) ++r;
        else ++c;
      }
      if (inParen) displayMove += ")";
      // sortTiles takes out the gaps:
      leaveNum = sortTiles(leaveNum, alphabet);
      return {
        jsonKey,
        displayMove,
        coordinates,
        leave: leaveNum,
        leaveWithGaps,
        vertical,
        col,
        row,
        score: move.score,
        equity: move.equity,
        tiles: tilesBeingMoved,
        isExchange: false,
      };
    }
    case "exchange": {
      let leaveNum = [...rackNum];
      const leaveWithGaps = [...rackNum];

      let tilesBeingMoved = new Array<MachineLetter>();
      for (const t of move.tiles) {
        tilesBeingMoved.push(t);
        const usedTileIndex = leaveNum.lastIndexOf(t);
        if (usedTileIndex >= 0) {
          leaveWithGaps[usedTileIndex] = EmptyRackSpaceMachineLetter;
          leaveNum[usedTileIndex] = EmptyRackSpaceMachineLetter;
        }
      }
      tilesBeingMoved = sortTiles(tilesBeingMoved, alphabet);
      leaveNum = sortTiles(leaveNum, alphabet);

      return {
        ...defaultRet,
        displayMove:
          tilesBeingMoved.length > 0
            ? `Exch. ${machineWordToRunes(
                tilesBeingMoved,
                alphabet,
                false,
                true,
              )}`
            : "Pass",
        leave: leaveNum,
        leaveWithGaps,
        equity: move.equity,
        tiles: tilesBeingMoved,
        isExchange: true,
      };
    }
    default: {
      const leaveNum = [...rackNum];

      return {
        ...defaultRet,
        leave: leaveNum,
        leaveWithGaps: leaveNum,
      };
    }
  }
};

export const parseExaminableGameContext = (
  examinableGameContext: GameState,
  lexicon: string,
  variant?: string,
) => {
  const {
    board: { dim, letters },
    onturn,
    players,
    alphabet,
    turns,
  } = examinableGameContext;

  const letterDistribution = defaultLetterDistribution(lexicon);
  // const labelToNum = labelToNumFor(letterDistribution);
  // const numToLabel = numToLabelFor(letterDistribution);

  const rackNum = sortTiles(players[onturn].currentRack, alphabet);

  let loadableKey = lexicon;
  let rules = "CrosswordGame";
  if (variant === "wordsmog" || variant === "wordsmog_super") {
    rules = "WordSmog";
    loadableKey += ".WordSmog";
  }
  if (variant === "classic_super" || variant === "wordsmog_super") {
    // only english, catalan, and german supported.
    rules += "Super";
    loadableKey = `super-${loadableKey}`;
  }
  if (letterDistribution !== "english") {
    rules += `/${letterDistribution}`;
  }
  const boardObj = {
    rack: rackNum,
    board: Array.from(new Array(dim), (_, row) =>
      Array.from(
        letters
          .slice(row * dim, row * dim + dim)
          // I like writing write-only code.
          .map((l) => (l & 0x80 ? -(l & 0x7f) : l)),
      ),
    ),
    lexicon: getLexiconKey(loadableKey),
    leave: getLeaveKey(loadableKey),
    rules,
    // the exchanges the player to move has made, which a rule capping them
    // counts
    exchanges: exchangesBySeat(turns)[onturn] ?? 0,
  };

  return {
    dim,
    letters,
    rackNum,
    loadableKey,
    boardObj,
    alphabet,
  };
};

type CachedAnalyzerMoves = {
  jsonKey: string;
  analyzerMoves: Array<AnalyzerMove> | null;
  // why the wasm could not analyze the position, if it could not
  error?: string;
};

const AnalyzerContext = React.createContext<{
  autoMode: boolean;
  setAutoMode: React.Dispatch<React.SetStateAction<boolean>>;
  cachedMoves: Array<AnalyzerMove> | null | undefined;
  analyzerError: string | undefined;
  examinerLoading: boolean;
  requestAnalysis: () => void;
  showMovesForTurn: number;
  setShowMovesForTurn: (a: number) => void;
  lexicon: string;
  variant?: string;
  challengeRule?: ChallengeRule;
  showComputerAnalysis: boolean;
  setShowComputerAnalysis: React.Dispatch<React.SetStateAction<boolean>>;
}>({
  autoMode: false,
  cachedMoves: null,
  analyzerError: undefined,
  examinerLoading: false,
  requestAnalysis: () => {},
  showMovesForTurn: -1,
  setShowMovesForTurn: (a: number) => {},
  setAutoMode: () => {},
  lexicon: "",
  variant: undefined,
  challengeRule: undefined,
  showComputerAnalysis: false,
  setShowComputerAnalysis: () => {},
});

export const useAnalyzerContext = () => useContext(AnalyzerContext);

type AnalyzerContextProviderProps = {
  children: React.ReactNode;
  lexicon: string;
  variant?: string;
  // the game's challenge rule, where the page knows it
  challengeRule?: ChallengeRule;
  // Bumping this shows the computer analysis, as its button does.
  openComputerAnalysisSignal?: number;
};

export const AnalyzerContextProvider = (
  props: AnalyzerContextProviderProps,
) => {
  const {
    children,
    lexicon,
    variant,
    challengeRule,
    openComputerAnalysisSignal = 0,
  } = props;
  const [, setMovesCacheId] = useState(0);
  const rerenderMoves = useCallback(
    () => setMovesCacheId((n) => (n + 1) | 0),
    [],
  );
  const [showMovesForTurn, setShowMovesForTurn] = useState(-1);
  const [autoMode, setAutoMode] = useState(false);
  const [showComputerAnalysis, setShowComputerAnalysis] = useState(false);
  const { freshExamineSignal } = useExamineStoreContext();
  useEffect(() => {
    if (freshExamineSignal > 0) {
      setAutoMode(true);
    }
  }, [freshExamineSignal]);
  useEffect(() => {
    if (openComputerAnalysisSignal > 0) {
      setShowComputerAnalysis(true);
    }
  }, [openComputerAnalysisSignal]);
  const [unrace, setUnrace] = useState(new Unrace());

  const { gameContext: examinableGameContext } =
    useExaminableGameContextStoreContext();

  const examinerId = useRef(0);
  const movesCacheRef = useRef<Array<CachedAnalyzerMoves>>([]);
  useEffect(() => {
    examinerId.current = (examinerId.current + 1) | 0;
    movesCacheRef.current = [];
    setUnrace(new Unrace());
  }, [examinableGameContext.gameID]);

  const parsedEgc = React.useMemo(() => {
    if (variant === "omgnums") {
      return null; // the analyzer doesn't know it
    }
    try {
      return parseExaminableGameContext(
        examinableGameContext,
        lexicon,
        variant,
      );
    } catch {
      return null;
    }
  }, [examinableGameContext, lexicon, variant]);
  const boardJsonKey = React.useMemo(
    () => JSON.stringify(parsedEgc?.boardObj),
    [parsedEgc],
  );
  const requestAnalysis = useCallback(() => {
    if (!parsedEgc) return;
    const examinerIdAtStart = examinerId.current;
    const turn = examinableGameContext.turns.length;
    const movesCache = movesCacheRef.current;
    // [boardJsonKey, null] = loading. undefined = not yet requested.
    // phrased this way so that in future it's possible for movesCache[turn] to be null (as opposed to undefined).
    if (
      (movesCache[turn] &&
        (movesCache[turn].jsonKey === boardJsonKey
          ? movesCache[turn].analyzerMoves
          : undefined)) !== undefined
    )
      return;
    movesCache[turn] = {
      jsonKey: boardJsonKey,
      analyzerMoves: null,
    };

    unrace.run(async () => {
      try {
        const {
          dim,
          letters,
          rackNum,
          loadableKey,
          boardObj: bareBoardObj,
          alphabet,
        } = parsedEgc;
        const boardObj = { ...bareBoardObj, count: 15 };

        const wolges = await getWolges(loadableKey);
        if (
          examinerIdAtStart !== examinerId.current ||
          movesCache[turn]?.jsonKey !== boardJsonKey
        )
          return;

        const boardStr = JSON.stringify(boardObj);
        const movesStr = await wolges.analyze(boardStr);
        if (
          examinerIdAtStart !== examinerId.current ||
          movesCache[turn]?.jsonKey !== boardJsonKey
        )
          return;
        const movesObj = JSON.parse(movesStr) as Array<JsonMove>;

        const formattedMoves = movesObj.map((move) =>
          analyzerMoveFromJsonMove(move, dim, letters, rackNum, alphabet),
        );
        movesCache[turn] = {
          jsonKey: boardJsonKey,
          analyzerMoves: formattedMoves,
        };
        rerenderMoves();
      } catch (e) {
        // The wasm turns down a position it cannot analyze, such as one in a
        // variant it does not have, with an error. Show that, rather than an
        // empty list and a rejection nothing catches.
        console.error("analysis failed", e);
        if (examinerIdAtStart === examinerId.current) {
          movesCache[turn] = {
            jsonKey: boardJsonKey,
            analyzerMoves: [],
            error: e instanceof Error ? e.message : String(e),
          };
          rerenderMoves();
        }
      }
    });
  }, [examinableGameContext, rerenderMoves, unrace, boardJsonKey, parsedEgc]);

  const cachedMovesThisTurn =
    movesCacheRef.current[examinableGameContext.turns.length];
  const cachedMoves =
    cachedMovesThisTurn &&
    (cachedMovesThisTurn.jsonKey === boardJsonKey
      ? cachedMovesThisTurn.analyzerMoves
      : undefined);
  const analyzerError =
    cachedMovesThisTurn && cachedMovesThisTurn.jsonKey === boardJsonKey
      ? cachedMovesThisTurn.error
      : undefined;
  const examinerLoading = cachedMoves === null;
  const contextValue = useMemo(
    () => ({
      autoMode,
      setAutoMode,
      cachedMoves,
      analyzerError,
      examinerLoading,
      requestAnalysis,
      showMovesForTurn,
      setShowMovesForTurn,
      lexicon,
      variant,
      challengeRule,
      showComputerAnalysis,
      setShowComputerAnalysis,
    }),
    [
      autoMode,
      setAutoMode,
      cachedMoves,
      analyzerError,
      examinerLoading,
      requestAnalysis,
      showMovesForTurn,
      setShowMovesForTurn,
      lexicon,
      variant,
      challengeRule,
      showComputerAnalysis,
      setShowComputerAnalysis,
    ],
  );

  return <AnalyzerContext.Provider value={contextValue} children={children} />;
};

export const usePlaceMoveCallback = () => {
  const { gameContext: examinableGameContext } =
    useExaminableGameContextStoreContext();
  const {
    setDisplayedRack,
    setPlacedTiles,
    setPlacedTilesBoard,
    setPlacedTilesTempScore,
    setPendingExchangeTiles,
  } = useTentativeTileContext();

  const placeMove = useCallback(
    // earlierMoves are the moves before this one in a line of moves: the board
    // shows them as played, and this move as placed after them.
    (move: AnalyzerMove, earlierMoves: Array<AnalyzerMove> = []) => {
      const {
        board: { dim },
      } = examinableGameContext;
      // The game's board with earlierMoves played on it, marked the way the
      // game marks a played move: its tiles the last played, each tile its
      // player's.
      const letters = [...examinableGameContext.board.letters];
      let { lastPlayedTiles, playerOfTileAt, onturn } = examinableGameContext;
      for (const earlier of earlierMoves) {
        if (!earlier.isExchange) {
          lastPlayedTiles = {};
          playerOfTileAt = { ...playerOfTileAt };
          let row = earlier.row;
          let col = earlier.col;
          for (const t of earlier.tiles) {
            if (t !== 0) {
              letters[row * dim + col] = wolgesLetterToLiwordsLetter(t);
              lastPlayedTiles[`R${row}C${col}`] = true;
              playerOfTileAt[`R${row}C${col}`] = onturn;
            }
            if (earlier.vertical) ++row;
            else ++col;
          }
        }
        onturn = 1 - onturn;
      }
      const newPlacedTiles = new Set<EphemeralTile>();
      let row = move.row;
      let col = move.col;
      let vertical = move.vertical;
      if (move.isExchange) {
        row = 0;
        col = 0;
        vertical = false;
      }
      for (const t of move.tiles) {
        if (move.isExchange) {
          while (letters[row * dim + col] !== EmptyBoardSpaceMachineLetter) {
            ++col;
            if (col >= dim) {
              ++row;
              if (row >= dim) {
                // Cannot happen with the standard number of tiles and squares.
                row = dim - 1;
                col = dim - 1;
                break;
              }
              col = 0;
            }
          }
        }
        if (t !== 0) {
          newPlacedTiles.add({
            row,
            col,
            letter: wolgesLetterToLiwordsLetter(t),
          });
        }
        if (vertical) ++row;
        else ++col;
      }
      setDisplayedRack(move.leaveWithGaps);
      setPlacedTiles(newPlacedTiles);
      setPlacedTilesBoard(
        earlierMoves.length
          ? {
              placedTiles: newPlacedTiles,
              letters,
              lastPlayedTiles,
              playerOfTileAt,
            }
          : undefined,
      );
      setPlacedTilesTempScore(move.score);
      // Set pending exchange tiles if this is an exchange move
      setPendingExchangeTiles(move.isExchange ? move.tiles : null);
    },
    [
      examinableGameContext,
      setDisplayedRack,
      setPlacedTiles,
      setPlacedTilesBoard,
      setPlacedTilesTempScore,
      setPendingExchangeTiles,
    ],
  );

  return placeMove;
};

// In an annotated game a rack holds only the tiles entered or shown by a
// move, so it can be empty or partial. A full rack is 7 tiles whenever more
// than an opponent's rack is unseen besides it; past that point a short rack
// may just be the endgame.
export const rackNote = (
  rackLength: number,
  unseenLength: number,
  gameOver: boolean,
  editorInput: "keyboard" | "touch" | null = null,
): string | null => {
  if (gameOver || unseenLength - rackLength <= 7 || rackLength >= 7) {
    return null;
  }
  // Space only enters a rack that is still empty.
  const hint =
    editorInput === "keyboard" && rackLength === 0
      ? " Press Space to enter the rack."
      : editorInput === "touch"
        ? " Tap the pencil to enter the rack."
        : "";
  if (rackLength === 0) {
    return `No rack entered for this turn.${hint}`;
  }
  return `Analyzing ${rackLength} known tile${rackLength === 1 ? "" : "s"}.${hint}`;
};

// The chat above the analyzer's card, which gives up height for the moves the
// card lists, as far as it can spare (chat.tsx).
const CHAT_ABOVE: Giver = {
  card: (growing) =>
    growing.closest(".chat-area")?.querySelector<HTMLElement>("#chat") ?? null,
  spare: roomToGive,
  list: ".suggestions",
};

// The same for the computer's analysis, whose turns are what it lists.
const CHAT_ABOVE_ANALYSIS: Giver = {
  ...CHAT_ABOVE,
  list: ".ca-turns",
};

// Opens the game, at the turn shown, in Macondo. `unfinished` is for games
// it can open before they're over: annotated ones.
const OpenInMacondo = (props: { unfinished?: boolean }) => {
  const { gameContext: examinableGameContext } =
    useExaminableGameContextStoreContext();
  const { gameContext } = useGameContextStoreContext();
  const { gameID, playState } = gameContext;
  if (!gameID || !(props.unfinished || playState === PlayState.GAME_OVER)) {
    return null;
  }
  return (
    <Tooltip title="Open this position in Macondo: sim plays, solve endgames and pre-endgames, read the opponent's rack">
      <Button
        className="macondo-btn"
        type="link"
        aria-label="Open in Macondo"
        icon={<MacondoIcon className="macondo-icon" />}
        onClick={() =>
          openAnalysisBoard(gameID, examinableGameContext.turns.length)
        }
      />
    </Tooltip>
  );
};

export const Analyzer = React.memo((props: AnalyzerProps) => {
  const { variant } = useContext(AnalyzerContext);
  if (variant !== "omgnums") {
    return <WordAnalyzer {...props} />;
  }
  // Laid out as the analyzer is, so the button is where it always is.
  const controls = (
    <div className="analyzer-controls">
      <OpenInMacondo unfinished={props.annotated || props.boardEditingMode} />
    </div>
  );
  const container = (
    <div className="analyzer-container">
      <div className="suggestions" style={props.style}>
        <p className="rack-note">
          OMGNums games can&apos;t be analyzed here yet, only in Macondo.
        </p>
      </div>
      {!props.includeCard ? controls : null}
    </div>
  );
  return props.includeCard ? (
    <Card
      title="Analyzer"
      className="analyzer-card"
      extra={controls}
      tabIndex={-1}
    >
      {container}
    </Card>
  ) : (
    container
  );
});

const WordAnalyzer = React.memo((props: AnalyzerProps) => {
  const {
    autoMode,
    setAutoMode,
    cachedMoves,
    analyzerError,
    examinerLoading,
    requestAnalysis,
    showMovesForTurn,
    setShowMovesForTurn,
    lexicon,
    variant,
    challengeRule,
    showComputerAnalysis,
    setShowComputerAnalysis,
  } = useContext(AnalyzerContext);

  const { gameContext: examinableGameContext } =
    useExaminableGameContextStoreContext();
  const { addHandleExaminer, removeHandleExaminer } = useExamineStoreContext();
  const { gameContext } = useGameContextStoreContext();
  const { modal } = App.useApp();

  const gameDone = gameContext.playState === PlayState.GAME_OVER;
  const gameID = gameContext.gameID;

  const { data: analysisStatusData, refetch: refetchStatus } = useQuery(
    getAnalysisStatus,
    { gameId: gameID },
    { enabled: gameDone && !!gameID },
  );
  const analysisStatus = analysisStatusData?.status ?? null;

  useEffect(() => {
    if (!gameDone || !gameID) {
      setShowComputerAnalysis(false);
    }
  }, [gameDone, gameID, setShowComputerAnalysis]);

  const requestAnalysisMutation = useMutation(requestBestBotAnalysis, {
    onSuccess: async (resp) => {
      switch (resp.status) {
        case RequestAnalysisResponse_Status.SUCCESS:
          modal.success({
            title: <p className="readable-text-color">Analysis Requested!</p>,
            content: (
              <p className="readable-text-color">{`Queued for analysis. You are #${resp.queuePosition} in the queue.`}</p>
            ),
          });
          await refetchStatus();
          break;
        case RequestAnalysisResponse_Status.ALREADY_REQUESTED:
          modal.info({
            title: (
              <p className="readable-text-color">Analysis Already Requested</p>
            ),
            content: <p className="readable-text-color">{resp.message}</p>,
          });
          await refetchStatus();
          break;
        case RequestAnalysisResponse_Status.RATE_LIMITED:
          modal.error({
            title: <p className="readable-text-color">Rate Limited</p>,
            content: <p className="readable-text-color">{resp.message}</p>,
          });
          break;
        default:
          modal.error({
            title: (
              <p className="readable-text-color">Cannot Request Analysis</p>
            ),
            content: <p className="readable-text-color">{resp.message}</p>,
          });
      }
    },
    onError: (e) => flashError(e),
  });

  const isLegacyAnalysis =
    analysisStatus === GetAnalysisStatusResponse_JobStatus.COMPLETED &&
    (analysisStatusData?.analysisVersion ?? 0) < 2;

  const handleRequestAnalysis = useCallback(() => {
    requestAnalysisMutation.mutate({ gameId: gameID });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [gameID]); // requestAnalysisMutation.mutate is stable

  const handleRequestReanalysis = useCallback(() => {
    requestAnalysisMutation.mutate({ gameId: gameID, force: true });
    setShowComputerAnalysis(false);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [gameID]); // requestAnalysisMutation.mutate is stable

  const analysisButtonLabel = () => {
    switch (analysisStatus) {
      case GetAnalysisStatusResponse_JobStatus.COMPLETED:
        return isLegacyAnalysis
          ? "View Analysis (Legacy)"
          : "View Computer Analysis";
      case GetAnalysisStatusResponse_JobStatus.PENDING:
        return "Analysis Queued…";
      case GetAnalysisStatusResponse_JobStatus.PROCESSING:
        return "Analyzing…";
      case GetAnalysisStatusResponse_JobStatus.FAILED:
        return "Analysis Failed";
      default:
        return "Request Computer Analysis";
    }
  };

  const failedReason =
    analysisStatus === GetAnalysisStatusResponse_JobStatus.FAILED
      ? (analysisStatusData?.errorMessage ?? "")
      : "";

  const handleAnalysisButtonClick = useCallback(() => {
    if (analysisStatus === GetAnalysisStatusResponse_JobStatus.COMPLETED) {
      setShowComputerAnalysis(true);
    } else if (failedReason) {
      // Say why the last analysis failed: the game can often be fixed
      // (an annotated game's partial rack) before asking again.
      modal.confirm({
        title: <p className="readable-text-color">Analysis Failed</p>,
        content: <AnalysisFailedReason reason={failedReason} />,
        okText: "Request Again",
        cancelText: "Cancel",
        onOk: handleRequestAnalysis,
      });
    } else if (
      analysisStatus === null ||
      analysisStatus === GetAnalysisStatusResponse_JobStatus.NOT_FOUND ||
      analysisStatus === GetAnalysisStatusResponse_JobStatus.FAILED
    ) {
      // Show confirmation dialog before requesting analysis
      modal.confirm({
        title: (
          <p className="readable-text-color">Request Computer Analysis?</p>
        ),
        content: (
          <p className="readable-text-color">
            This will queue your game for analysis by BestBot. Analysis
            typically takes a few minutes depending on queue length.
          </p>
        ),
        okText: "Request Analysis",
        cancelText: "Cancel",
        onOk: handleRequestAnalysis,
      });
    }
    // Pending/Processing: button is disabled, no action needed
  }, [
    analysisStatus,
    failedReason,
    handleRequestAnalysis,
    modal,
    setShowComputerAnalysis,
  ]);

  const placeMove = usePlaceMoveCallback();

  const handleExaminer = useCallback(() => {
    setShowMovesForTurn(examinableGameContext.turns.length);
    requestAnalysis();
  }, [
    examinableGameContext.turns.length,
    requestAnalysis,
    setShowMovesForTurn,
  ]);

  const toggleAutoMode = useCallback(() => {
    setAutoMode((autoMode) => !autoMode);
  }, [setAutoMode]);
  // Let ExaminableStore activate this.
  useEffect(() => {
    addHandleExaminer(handleExaminer);
    return () => {
      removeHandleExaminer(handleExaminer);
    };
  }, [addHandleExaminer, removeHandleExaminer, handleExaminer]);

  // When at the last move, examineStoreContext.examinedTurn === Infinity.
  // To also detect new moves, we use examinableGameContext.turns.length.
  useEffect(() => {
    setShowMovesForTurn(-1);
  }, [examinableGameContext.turns.length, setShowMovesForTurn]);

  useEffect(() => {
    if (autoMode) {
      handleExaminer();
    }
  }, [autoMode, handleExaminer, showMovesForTurn]);

  const showMoves = showMovesForTurn === examinableGameContext.turns.length;
  const actualEvent = useMemo(() => {
    for (
      let i = examinableGameContext.turns.length;
      i < gameContext.turns.length;
      ++i
    ) {
      const evt = gameContext.turns[i];
      switch (evt.type) {
        case GameEvent_Type.TILE_PLACEMENT_MOVE:
        case GameEvent_Type.PHONY_TILES_RETURNED:
        case GameEvent_Type.PASS:
        case GameEvent_Type.EXCHANGE:
          return evt;
      }
    }
    return null;
  }, [gameContext, examinableGameContext]);
  const actualMove = useMemo(() => {
    const evt = actualEvent;
    if (evt) {
      switch (evt.type) {
        case GameEvent_Type.TILE_PLACEMENT_MOVE: {
          const down = evt.direction === GameEvent_Direction.VERTICAL;
          return {
            action: "play",
            down,
            lane: down ? evt.column : evt.row,
            idx: down ? evt.row : evt.column,
            word: wolgesLabelsToLetter(
              evt.playedTiles,
              examinableGameContext.alphabet,
            ),
            score: evt.score,
          };
        }
        case GameEvent_Type.PHONY_TILES_RETURNED: {
          return null;
        }
        case GameEvent_Type.PASS: {
          return { action: "exchange", tiles: [] };
        }
        case GameEvent_Type.EXCHANGE: {
          return {
            action: "exchange",
            tiles: runesToMachineWord(
              evt.exchanged,
              examinableGameContext.alphabet,
            ),
          };
        }
      }
    }
    return null;
  }, [actualEvent, examinableGameContext.alphabet]);
  const evaluatedMoveId = useRef(0);
  const [evaluatedMove, setEvaluatedMove] = useState<{
    evaluatedMoveId: number;
    moveObj: JsonMove | null;
    analyzerMove: AnalyzerMove | null;
  }>({
    evaluatedMoveId: -1,
    moveObj: null,
    analyzerMove: null,
  });
  useEffect(() => {
    evaluatedMoveId.current = (evaluatedMoveId.current + 1) | 0;
    const evaluatedMoveIdAtStart = evaluatedMoveId.current;
    if (actualMove) {
      (async () => {
        const {
          dim,
          letters,
          rackNum,
          loadableKey,
          boardObj: bareBoardObj,
          alphabet,
        } = parseExaminableGameContext(examinableGameContext, lexicon, variant);
        const boardObj = { ...bareBoardObj, plays: [actualMove] };

        const wolges = await getWolges(loadableKey);
        if (evaluatedMoveIdAtStart !== evaluatedMoveId.current) return;

        const boardStr = JSON.stringify(boardObj);
        const movesStr = await wolges.play_score(boardStr);
        if (evaluatedMoveIdAtStart !== evaluatedMoveId.current) return;
        const movesObj = JSON.parse(movesStr);
        const moveObj = movesObj[0];

        if (moveObj.result === "scored") {
          const analyzerMove = analyzerMoveFromJsonMove(
            moveObj,
            dim,
            letters,
            rackNum,
            alphabet,
          );
          setEvaluatedMove({
            evaluatedMoveId: evaluatedMoveIdAtStart,
            moveObj: moveObj,
            analyzerMove: {
              ...analyzerMove,
              chosen: true,
              valid: moveObj.valid,
              invalid_words: moveObj.invalid_words?.map(
                (tiles: Array<number>) => machineWordToRunes(tiles, alphabet),
              ),
            },
          });
        } else {
          console.error("invalid move", moveObj);
          setEvaluatedMove({
            evaluatedMoveId: evaluatedMoveIdAtStart,
            moveObj: null,
            analyzerMove: null,
          });
        }
      })().catch((e) => {
        // As with the analysis, the wasm can turn the play down with an
        // error; the play then goes unscored.
        console.error("scoring failed", e);
      });
    }
  }, [actualMove, examinableGameContext, lexicon, variant]);
  const currentEvaluatedMove =
    evaluatedMove.evaluatedMoveId === evaluatedMoveId.current &&
    evaluatedMove.moveObj &&
    evaluatedMove.analyzerMove
      ? evaluatedMove
      : null;
  const moves = useMemo(() => {
    if (!showMoves) return null;
    if (cachedMoves == null) return cachedMoves;
    if (currentEvaluatedMove) {
      let found = false;
      const arr = [];
      for (const elt of cachedMoves) {
        if (!found) {
          if (currentEvaluatedMove.analyzerMove) {
            if (elt.jsonKey === currentEvaluatedMove.analyzerMove.jsonKey) {
              arr.push(currentEvaluatedMove.analyzerMove);
              found = true;
              continue;
            }
          }
          if (currentEvaluatedMove.moveObj) {
            if (elt.equity < currentEvaluatedMove.moveObj.equity) {
              // phonies may have better equity than valid plays
              if (currentEvaluatedMove.analyzerMove) {
                arr.push(currentEvaluatedMove.analyzerMove);
                found = true;
              }
            }
          }
        }
        arr.push(elt);
      }
      if (!found) {
        if (currentEvaluatedMove.analyzerMove) {
          arr.push(currentEvaluatedMove.analyzerMove);
        }
      }
      return arr;
    }
    return cachedMoves;
  }, [showMoves, cachedMoves, currentEvaluatedMove]);

  const [analyzerLab] = useLocalStorageBool(ANALYZER_LAB_KEY);
  const [labHooks, setLabHooks] = useLocalStorageBool("analyzerLabHooks");
  const [labWhatIf, setLabWhatIf] = useLocalStorageBool(
    ANALYZER_LAB_WHAT_IF_KEY,
  );
  const [labView, setLabView] = useState<LabView | null>(null);
  // The lab opens wherever the analyzer does, which a player's own game in
  // play never shows.
  const labOpen = analyzerLab && !showComputerAnalysis;
  const labPosition = useLabPosition(lexicon, variant, challengeRule);
  usePublishLabHooks(labPosition, labOpen && labHooks);
  // A sim takes the analyzer's moves, at each position it is shown. Each copy
  // of the analyzer on the page (the score card holds another) hides the moves
  // again when the position changes, so this asks again whenever they are
  // hidden, as Auto does.
  useEffect(() => {
    if (labOpen && labView === "sim") {
      handleExaminer();
    }
  }, [labOpen, labView, handleExaminer, showMovesForTurn]);
  const labSim = useLabSim(
    labOpen ? labPosition : null,
    moves,
    labOpen && labView === "sim",
  );

  const [showEquityLoss] = useLocalStorageBool("enableShowEquityLoss");
  const equityBase = React.useMemo(
    () =>
      showEquityLoss ? (moves?.find((x) => x.valid ?? true)?.equity ?? 0) : 0,
    [moves, showEquityLoss],
  );
  const renderAnalyzerMoves = useMemo(
    () =>
      moves?.map((m: AnalyzerMove, idx) => (
        <tr
          key={idx}
          onClick={() => {
            placeMove(m);
          }}
          {...((m.chosen ?? false) && { className: "move-chosen" })}
        >
          <td className="move-coords">{m.coordinates}</td>
          <td className="move">
            {m.displayMove}
            {m.invalid_words && m.invalid_words.length > 0 && (
              <React.Fragment>
                <br />(
                {m.invalid_words.map((word, idx) => (
                  <React.Fragment key={idx}>
                    {idx > 0 && ", "}
                    {word}*
                  </React.Fragment>
                ))}
                )
              </React.Fragment>
            )}
          </td>
          <td className="move-score">{m.score}</td>
          <td className="move-leave">
            {machineWordToRunes(m.leave, examinableGameContext.alphabet)}
          </td>
          <td className="move-equity">
            {(m.equity - equityBase).toFixed(2)}
            {!(m.valid ?? true) && <React.Fragment>*</React.Fragment>}
          </td>
        </tr>
      )) ?? null,
    [equityBase, examinableGameContext.alphabet, moves, placeMove],
  );
  const analyzerControls = (
    <div className="analyzer-controls">
      <Button
        className="analyze-trigger"
        shape="circle"
        icon={<BulbOutlined />}
        type="primary"
        onClick={() => {
          // from the computer's analysis, back to the analyzer's own
          setShowComputerAnalysis(false);
          handleExaminer();
        }}
        disabled={autoMode || examinerLoading}
      />
      <div className="auto-controls">
        <p className="auto-label">Auto</p>
        <Switch
          checked={autoMode}
          onChange={() => {
            setShowComputerAnalysis(false);
            toggleAutoMode();
          }}
          className="auto-toggle"
          size="small"
        />
      </div>
      <OpenInMacondo unfinished={props.annotated || props.boardEditingMode} />
      {gameDone && !variant?.includes("wordsmog") && (
        <Tooltip title={analysisButtonLabel()}>
          <Button
            className={`computer-analysis-btn${isLegacyAnalysis ? " legacy" : ""}`}
            shape="circle"
            type={isLegacyAnalysis ? "default" : "primary"}
            icon={<RobotOutlined />}
            onClick={handleAnalysisButtonClick}
            disabled={
              analysisStatus === GetAnalysisStatusResponse_JobStatus.PENDING ||
              analysisStatus === GetAnalysisStatusResponse_JobStatus.PROCESSING
            }
          />
        </Tooltip>
      )}
    </div>
  );

  // The card takes the room the chat above it leaves when collapsed
  // (chat.tsx); while the chat is expanded, on wider pages than a phone's,
  // the room below it in the window and what the chat gives up for what the
  // card lists (CHAT_ABOVE).
  const [chatHidden] = useLocalStorageBool("chatCollapsed");
  const card = useRef<HTMLDivElement>(null);
  const computerAnalysisShown = showComputerAnalysis && gameDone;
  useGrowToWindowBottom(
    card,
    !!props.includeCard && !computerAnalysisShown,
    chatHidden ? undefined : CHAT_ABOVE,
  );
  // The computer's analysis is a card of its own, grown the same way, the
  // chat giving up room for the turns it lists.
  const analysisCard = useRef<HTMLDivElement>(null);
  useGrowToWindowBottom(
    analysisCard,
    !!props.includeCard && computerAnalysisShown,
    chatHidden ? undefined : CHAT_ABOVE_ANALYSIS,
  );

  if (computerAnalysisShown) {
    const computerAnalysisContent = (
      <ComputerAnalysis
        gameID={gameID}
        currentTurn={examinableGameContext.turns.length}
        onBack={() => setShowComputerAnalysis(false)}
        isLegacy={isLegacyAnalysis}
        onRequestReanalysis={handleRequestReanalysis}
      />
    );
    if (props.includeCard) {
      return (
        <Card
          title="Analyzer"
          className="analyzer-card"
          extra={analyzerControls}
          tabIndex={-1}
          ref={analysisCard}
        >
          {computerAnalysisContent}
        </Card>
      );
    }
    return (
      // the room the score card gives the analyzer, as its moves take it
      <div className="analyzer-container" style={props.style}>
        {computerAnalysisContent}
        {analyzerControls}
      </div>
    );
  }

  const rackLength =
    examinableGameContext.players[examinableGameContext.onturn]?.currentRack
      .length ?? 0;
  // Only annotated racks can be partial; elsewhere a short rack is hidden or
  // the endgame, and the analyzer behaves as before.
  const note =
    gameContext.gameDocument.type === GameType.ANNOTATED
      ? rackNote(
          rackLength,
          Object.values(examinableGameContext.pool).reduce((a, b) => a + b, 0),
          // The examined position's playState is not tracked, so use the
          // game's, and only at its final position.
          gameDone &&
            examinableGameContext.turns.length === gameContext.turns.length,
          props.boardEditingMode
            ? hasTouchPrimaryInput()
              ? "touch"
              : "keyboard"
            : null,
        )
      : null;
  const labPanel =
    labOpen && labView && labPosition ? (
      <div className="suggestions" style={props.style}>
        {labView === "endgame" ? (
          <EndgamePanel lab={labPosition} onClose={() => setLabView(null)} />
        ) : labView === "infer" ? (
          <InferPanel lab={labPosition} onClose={() => setLabView(null)} />
        ) : labView === "threats" ? (
          <ThreatsPanel
            lab={labPosition}
            settings={labSim.settings}
            onClose={() => setLabView(null)}
          />
        ) : (
          <SimPanel
            lab={labPosition}
            moves={moves}
            sim={labSim}
            onClose={() => setLabView(null)}
          />
        )}
      </div>
    ) : null;
  const analyzerContainer = (
    <div className="analyzer-container">
      {labOpen && (
        <LabButtons
          view={labView}
          setView={setLabView}
          hooks={labHooks}
          setHooks={setLabHooks}
          whatIf={labWhatIf}
          setWhatIf={setLabWhatIf}
        />
      )}
      {labOpen && (
        <WhatIfBar lexicon={lexicon} variant={variant} on={labWhatIf} />
      )}
      {labPanel ? (
        labPanel
      ) : !examinerLoading ? (
        <div className="suggestions" style={props.style}>
          {note && <p className="rack-note">{note}</p>}
          {analyzerError && (
            <p className="analyzer-error">
              Could not analyze this position: {analyzerError}
            </p>
          )}
          {rackLength > 0 || !note ? (
            <table>
              <tbody>{renderAnalyzerMoves}</tbody>
            </table>
          ) : null}
        </div>
      ) : (
        <div className="suggestions suggestions-loading" style={props.style}>
          <RedoOutlined spin />
        </div>
      )}
      {!props.includeCard ? analyzerControls : null}
    </div>
  );
  if (props.includeCard) {
    return (
      <Card
        ref={card}
        title="Analyzer"
        className="analyzer-card"
        extra={analyzerControls}
        tabIndex={-1} /* enable Analyze shortcuts on clicking card title */
      >
        {analyzerContainer}
      </Card>
    );
  }
  return analyzerContainer;
});
