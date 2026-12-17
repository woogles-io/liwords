import React, {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useNavigate } from "react-router";
import { useOwnsAnnotatedGame } from "../utils/hooks/annotated_game_owner";
import { Affix, App, Button, Dropdown, MenuProps, Popconfirm } from "antd";

import {
  DoubleLeftOutlined,
  DoubleRightOutlined,
  ExclamationCircleOutlined,
  LeftOutlined,
  RightOutlined,
} from "@ant-design/icons";
import {
  useExaminableGameContextStoreContext,
  useExamineStoreContext,
  useGameContextStoreContext,
  useLoginStateStoreContext,
  useTentativeTileContext,
} from "../store/store";
import { EphemeralTile } from "../utils/cwgame/common";
import { ChallengeRule } from "../gen/api/proto/vendored/macondo/macondo_pb";
// React.lazy keeps Three.js (~600KB) out of the main bundle.
// The chunk only loads the first time the user opens the 3D view.
const Board3DModal = React.lazy(() => import("./board3d/Board3DModal"));
import { convertGameStateTo3DData } from "./board3d/convert";
import { Board3DData } from "./board3d/types";
import { WordCheck } from "./word_check";
import { localWordChecker } from "./word_check_local";
import { openAnalysisBoard } from "../analysis_board/analysis_board";

const downloadGameImg = (downloadFilename: string) => {
  const link = document.createElement("a");
  link.href = new URL(
    `/gameimg/${encodeURIComponent(downloadFilename)}`,
    window.location.href,
  ).href;
  link.setAttribute("download", downloadFilename);
  document.body.appendChild(link);
  link.onclick = () => {
    link.remove();
  };
  link.click();
};

const ExamineGameControls = React.memo(
  (props: {
    lexicon: string;
    darkMode: boolean;
    onExportGCG: () => void;
    onFlipBoard?: () => void;
    gameDone: boolean;
    puzzleMode: boolean;
    exitable: boolean;
    editMode: boolean;
  }) => {
    const { gameContext: examinableGameContext } =
      useExaminableGameContextStoreContext();
    const {
      examinedTurn,
      handleExamineEnd,
      handleExamineFirst,
      handleExaminePrev,
      handleExamineNext,
      handleExamineLast,
      doneButtonRef,
    } = useExamineStoreContext();
    const { gameContext } = useGameContextStoreContext();
    const { setPlacedTiles, setPlacedTilesTempScore } =
      useTentativeTileContext();
    const [board3DOpen, setBoard3DOpen] = useState(false);
    const [board3DData, setBoard3DData] = useState<Board3DData | null>(null);
    useEffect(() => {
      setPlacedTilesTempScore(undefined);
      setPlacedTiles(new Set<EphemeralTile>());
    }, [examinedTurn, setPlacedTiles, setPlacedTilesTempScore]);
    useEffect(() => {
      doneButtonRef.current?.focus();
    }, [doneButtonRef]);
    const numberOfTurns = gameContext.turns.length;
    const gameHasNotStarted = gameContext.players.length === 0; // :shrug:
    const gameDone = props.gameDone;
    const isAtLastTurn =
      gameDone &&
      examinableGameContext.turns.length === gameContext.turns.length;

    const exportMenuItems = useMemo(() => {
      const items = [
        {
          label: "PNG",
          key: isAtLastTurn ? "download-png" : "download-png-turn",
          disabled: gameHasNotStarted,
        },
      ];

      if (!isAtLastTurn) {
        items.push({
          label: "Animated GIF to this position",
          key: "download-animated-gif-turn",
          disabled: gameHasNotStarted,
        });
      }
      if (gameDone) {
        items.push({
          label: "Animated GIF of complete game",
          key: "download-animated-gif",
          disabled: gameHasNotStarted,
        });
      }
      if (gameDone || props.editMode) {
        items.push({
          label: "GCG",
          key: "download-gcg",
          disabled: gameHasNotStarted,
          // add onclick to menu parent.
        });
      }
      items.push({
        label: "3D Board",
        key: "view-3d-board",
        disabled: gameHasNotStarted,
      });
      if (gameDone || props.editMode) {
        items.push({
          label: "Open in Macondo",
          key: "analysis-board",
          disabled: gameHasNotStarted,
        });
      }
      if (props.onFlipBoard) {
        items.push({
          label: "Flip (6)",
          key: "flip-board",
          disabled: gameHasNotStarted,
        });
      }
      return items;
    }, [
      gameDone,
      gameHasNotStarted,
      isAtLastTurn,
      props.editMode,
      props.onFlipBoard,
    ]);

    const exportMenuOnClick: MenuProps["onClick"] = ({ key }) => {
      // When at the last move, examineStoreContext.examinedTurn === Infinity.
      // To also detect new moves, we use examinableGameContext.turns.length.
      switch (key) {
        case "download-png":
          downloadGameImg(`${gameContext.gameID}${gameDone ? "-v2" : ""}.png`);
          break;
        case "download-png-turn":
          downloadGameImg(
            `${gameContext.gameID}${gameDone ? "-v2" : ""}-${
              examinableGameContext.turns.length + 1
            }.png`,
          );
          break;
        case "download-animated-gif-turn":
          downloadGameImg(
            `${gameContext.gameID}${gameDone ? "-v2-b" : "-a"}-${
              examinableGameContext.turns.length + 1
            }.gif`,
          );
          break;
        case "download-animated-gif":
          downloadGameImg(
            `${gameContext.gameID}${gameDone ? "-v2-b" : "-a"}.gif`,
          );
          break;
        case "download-gcg":
          props.onExportGCG();
          break;
        case "analysis-board":
          openAnalysisBoard(
            gameContext.gameID,
            examinableGameContext.turns.length,
          );
          break;
        case "view-3d-board":
          setBoard3DData(
            convertGameStateTo3DData(
              examinableGameContext,
              examinableGameContext.alphabet,
              gameContext.gameDocument,
            ),
          );
          setBoard3DOpen(true);
          break;
        case "flip-board":
          props.onFlipBoard?.();
          break;
      }
    };
    return (
      <>
        <Affix offsetTop={210} className="examiner-controls">
          <div className="game-controls">
            <Dropdown
              menu={{
                items: exportMenuItems,
                onClick: exportMenuOnClick,
                theme: props.darkMode ? "dark" : "light",
              }}
              trigger={["click"]}
              placement="topLeft"
              disabled={props.puzzleMode}
            >
              <Button>Export</Button>
            </Dropdown>

            <Button
              shape="circle"
              icon={<DoubleLeftOutlined />}
              type="primary"
              onClick={handleExamineFirst}
              disabled={examinedTurn <= 0 || numberOfTurns <= 0}
            />
            <Button
              shape="circle"
              icon={<LeftOutlined />}
              type="primary"
              onClick={handleExaminePrev}
              disabled={examinedTurn <= 0 || numberOfTurns <= 0}
            />
            <Button
              shape="circle"
              icon={<RightOutlined />}
              type="primary"
              onClick={handleExamineNext}
              disabled={examinedTurn >= numberOfTurns}
            />
            <Button
              shape="circle"
              icon={<DoubleRightOutlined />}
              type="primary"
              onClick={handleExamineLast}
              disabled={examinedTurn >= numberOfTurns}
            />
            <Button
              onClick={handleExamineEnd}
              ref={doneButtonRef}
              hidden={!props.exitable}
            >
              Done
            </Button>
          </div>
        </Affix>
        {board3DData && (
          <React.Suspense fallback={null}>
            <Board3DModal
              open={board3DOpen}
              onClose={() => setBoard3DOpen(false)}
              data={board3DData}
              filename={`${gameContext.gameID}-3d${isAtLastTurn ? "" : `-${examinableGameContext.turns.length + 1}`}.png`}
            />
          </React.Suspense>
        )}
      </>
    );
  },
);

export type Props = {
  isExamining: boolean;
  exchangeAllowed?: boolean;
  finalPassOrChallenge?: boolean;
  myTurn?: boolean;
  observer?: boolean;
  allowAnalysis: boolean;
  showExchangeModal: () => void;
  onPass: () => void;
  onResign: () => void;
  onRequestAbort: () => void;
  onNudge: () => void;
  onRecall: () => void;
  onChallenge: () => void;
  challengeAllowed?: boolean;
  onCommit: () => void;
  // Set when Play asks first (Settings > Preferences): the question, showing
  // the play. Yes plays it, and so does a second tap on Play or a second
  // Enter, as a second press does for Pass and Challenge.
  playConfirm?: string;
  onExamine: () => void;
  onExportGCG: () => void;
  onFlipBoard?: () => void;
  onRematch: () => void;
  gameEndControls: boolean;
  showRematch: boolean;
  tournamentSlug?: string;
  lexicon: string;
  variant?: string;
  // the player's rack as its tiles show, for the word check
  rack?: string;
  challengeRule: ChallengeRule;
  puzzleMode?: boolean;
  setHandlePassShortcut:
    | ((
        makeNewValue:
          | ((oldValue: (() => void) | null) => (() => void) | null)
          | null,
      ) => void)
    | null;
  setHandleChallengeShortcut:
    | ((
        makeNewValue:
          | ((oldValue: (() => void) | null) => (() => void) | null)
          | null,
      ) => void)
    | null;
  // Enter's handler, as a tap on Play
  setHandlePlayShortcut?:
    | ((
        makeNewValue:
          | ((oldValue: (() => void) | null) => (() => void) | null)
          | null,
      ) => void)
    | null;
  setHandleNeitherShortcut:
    | ((
        makeNewValue:
          | ((oldValue: (() => void) | null) => (() => void) | null)
          | null,
      ) => void)
    | null;
  tournamentPairedMode?: boolean;
  isLeagueGame?: boolean;
  // A player may examine this game while it is in play, without analysis.
  examineInPlay?: boolean;
  showNudge: boolean;
  showAbort: boolean;
  exitableExaminer?: boolean;
  boardEditingMode?: boolean;
  annotated?: boolean;
  // Correspondence-only: jump to the user's next on-turn game.
  // nextCorresGame is non-null only when such a game exists (set by table.tsx).
  hasNextCorresGame?: boolean;
  corresGamesWaiting?: number;
  onNextCorresGame?: () => void;
};

const GameControls = React.memo((props: Props) => {
  const { gameContext } = useGameContextStoreContext();
  const { loginState } = useLoginStateStoreContext();
  const { userID } = loginState;
  const gameHasNotStarted = gameContext.players.length === 0; // :shrug:
  const [board3DOpen, setBoard3DOpen] = useState(false);
  const [board3DData, setBoard3DData] = useState<Board3DData | null>(null);

  // Poka-yoke against accidentally having multiple pop-ups active.
  const [actualCurrentPopUp, setCurrentPopUp] = useState<
    "NONE" | "CHALLENGE" | "PASS" | "PLAY"
  >("NONE");
  // This should match disabled= and/or hidden= props.
  const currentPopUp =
    (actualCurrentPopUp === "CHALLENGE" &&
      (!props.challengeAllowed ||
        props.challengeRule === ChallengeRule.VOID)) ||
    (actualCurrentPopUp === "PASS" && !props.myTurn) ||
    (actualCurrentPopUp === "PLAY" &&
      (!props.myTurn || props.finalPassOrChallenge || !props.playConfirm))
      ? "NONE"
      : actualCurrentPopUp;
  useEffect(() => {
    if (currentPopUp !== actualCurrentPopUp) {
      // Although this will still take another render, make this render correct
      // to avoid temporarily showing confirmation dialog.
      setCurrentPopUp(currentPopUp);
    }
  }, [currentPopUp, actualCurrentPopUp]);

  // VOID games have no Challenge; their players get Check in its place while
  // the game is in play (word_check.tsx).
  const wordCheckShown =
    props.challengeRule === ChallengeRule.VOID &&
    !props.isExamining &&
    !props.boardEditingMode &&
    !props.observer;

  // the page's own word check, from the game's lexicon
  const { alphabet, board } = gameContext;
  const localWordCheck = useMemo(
    () =>
      wordCheckShown && props.lexicon
        ? localWordChecker(props.lexicon, props.variant, alphabet, board.dim)
        : undefined,
    [wordCheckShown, props.lexicon, props.variant, alphabet, board.dim],
  );

  const passButton = useRef<HTMLButtonElement>(null);
  const challengeButton = useRef<HTMLButtonElement>(null);

  const darkMode = useMemo(
    () => localStorage?.getItem("darkMode") === "true",
    [],
  );

  const navigate = useNavigate();
  const ownsAnnotatedGame = useOwnsAnnotatedGame(
    gameContext.gameID,
    props.annotated,
  );
  const handleExitToLobby = useCallback(() => {
    navigate(
      props.boardEditingMode || ownsAnnotatedGame
        ? "/editor"
        : props.tournamentSlug || "/",
    );
  }, [
    navigate,
    ownsAnnotatedGame,
    props.boardEditingMode,
    props.tournamentSlug,
  ]);

  const {
    isExamining,
    gameEndControls,
    observer,
    onChallenge,
    onPass,
    onCommit,
    playConfirm,
    setHandlePassShortcut,
    setHandleChallengeShortcut,
    setHandlePlayShortcut,
    setHandleNeitherShortcut,
  } = props;
  // The board editor always examines, but its buttons are live.
  const hasRegularButtons = !(
    (isExamining && !props.boardEditingMode) ||
    gameEndControls ||
    observer
  );
  const handlePassShortcut = useCallback(() => {
    if (!hasRegularButtons) return;
    if (!passButton.current) return;
    passButton.current.focus();
    setCurrentPopUp((v) => {
      if (v !== "PASS") return "PASS";
      if (onPass) onPass();
      return "NONE";
    });
  }, [hasRegularButtons, onPass]);
  const handleChallengeShortcut = useCallback(() => {
    if (!hasRegularButtons) return;
    if (!challengeButton.current) return;
    challengeButton.current.focus();
    setCurrentPopUp((v) => {
      if (v !== "CHALLENGE") return "CHALLENGE";
      if (onChallenge) onChallenge();
      return "NONE";
    });
  }, [hasRegularButtons, onChallenge]);
  // Enter, as a tap on Play: it plays at once, or, when Play asks first, the
  // first opens the question and the second plays.
  const handlePlayShortcut = useCallback(() => {
    if (!playConfirm || !hasRegularButtons) {
      onCommit();
      return;
    }
    setCurrentPopUp((v) => {
      if (v !== "PLAY") return "PLAY";
      onCommit();
      return "NONE";
    });
  }, [playConfirm, hasRegularButtons, onCommit]);
  const handleNeitherShortcut = useCallback(() => {
    if (!hasRegularButtons) return;
    setCurrentPopUp("NONE");
  }, [hasRegularButtons]);
  useEffect(() => {
    if (!setHandlePassShortcut) return;
    return () => {
      setHandlePassShortcut(null);
    };
  }, [setHandlePassShortcut]);
  useEffect(() => {
    if (!setHandleChallengeShortcut) return;
    return () => {
      setHandleChallengeShortcut(null);
    };
  }, [setHandleChallengeShortcut]);
  useEffect(() => {
    if (!setHandlePlayShortcut) return;
    return () => {
      setHandlePlayShortcut(null);
    };
  }, [setHandlePlayShortcut]);
  useEffect(() => {
    if (!setHandleNeitherShortcut) return;
    return () => {
      setHandleNeitherShortcut(null);
    };
  }, [setHandleNeitherShortcut]);
  useEffect(() => {
    if (!setHandlePassShortcut) return;
    setHandlePassShortcut(() => handlePassShortcut);
  }, [handlePassShortcut, setHandlePassShortcut]);
  useEffect(() => {
    if (!setHandleChallengeShortcut) return;
    setHandleChallengeShortcut(() => handleChallengeShortcut);
  }, [handleChallengeShortcut, setHandleChallengeShortcut]);
  useEffect(() => {
    if (!setHandlePlayShortcut) return;
    setHandlePlayShortcut(() => handlePlayShortcut);
  }, [handlePlayShortcut, setHandlePlayShortcut]);
  useEffect(() => {
    if (!setHandleNeitherShortcut) return;
    setHandleNeitherShortcut(() => handleNeitherShortcut);
  }, [handleNeitherShortcut, setHandleNeitherShortcut]);

  const { modal } = App.useApp();

  const optionsMenuItems = useMemo(() => {
    const items = [];

    // Don't allow resign in league games
    if (!props.isLeagueGame) {
      items.push({
        label: "Resign",
        key: "resign",
      });
    }

    if (props.showAbort) {
      items.push({
        label: "Cancel Game",
        key: "abort",
      });
    }
    if (props.showNudge) {
      items.push({
        label: "Nudge",
        key: "nudge",
      });
    }
    if (props.examineInPlay) {
      items.push({
        label: "Examine",
        key: "examine",
      });
    }
    items.push({
      label: "PNG",
      key: "download-png-turn",
    });
    items.push({
      label: "Animated GIF to this position",
      key: "download-animated-gif-turn",
    });
    items.push({
      label: "3D Board",
      key: "view-3d-board",
    });
    if (props.onFlipBoard) {
      items.push({
        label: "Flip (6)",
        key: "flip-board",
      });
    }
    return items;
  }, [
    props.showAbort,
    props.showNudge,
    props.examineInPlay,
    props.isLeagueGame,
    props.onFlipBoard,
  ]);

  // this gameDone is slightly different from the one in table.tsx,
  // but it's good enough, otherwise we need to prop-drill further.
  const gameDone = !!gameEndControls;

  if (isExamining && !props.boardEditingMode) {
    return (
      <ExamineGameControls
        lexicon={props.lexicon}
        darkMode={darkMode}
        onExportGCG={props.onExportGCG}
        onFlipBoard={props.onFlipBoard}
        gameDone={gameDone}
        puzzleMode={!!props.puzzleMode}
        exitable={props.exitableExaminer ?? true}
        editMode={false}
      />
    );
  }

  if (gameEndControls) {
    return (
      <EndGameControls
        onRematch={props.onRematch}
        onExamine={props.onExamine}
        onExportGCG={props.onExportGCG}
        onFlipBoard={props.onFlipBoard}
        showRematch={props.showRematch && !props.observer}
        tournamentPairedMode={props.tournamentPairedMode}
        onExit={handleExitToLobby}
        darkMode={darkMode}
        puzzleMode={!!props.puzzleMode}
        gameID={gameContext.gameID}
        hasNextCorresGame={props.hasNextCorresGame}
        onNextCorresGame={props.onNextCorresGame}
        corresGamesWaiting={props.corresGamesWaiting}
      />
    );
  }

  if (observer) {
    return (
      <div className="game-controls">
        <Button
          onClick={props.onExamine}
          disabled={gameHasNotStarted || !props.allowAnalysis}
        >
          Analyze
        </Button>
        <Button onClick={handleExitToLobby}>Exit</Button>
      </div>
    );
  }

  const optionsMenuOnClick: MenuProps["onClick"] = ({ key }) => {
    switch (key) {
      case "resign":
        modal.confirm({
          title: (
            <p className="readable-text-color">
              Are you sure you wish to resign?
            </p>
          ),
          icon: <ExclamationCircleOutlined />,
          // XXX: what if it's unrated?
          content: (
            <p className="readable-text-color">
              If this is a rated game, your rating may be affected.
            </p>
          ),
          onOk() {
            props.onResign();
          },
        });
        break;
      case "abort":
        props.onRequestAbort();
        break;
      case "nudge":
        props.onNudge();
        break;
      case "examine":
        props.onExamine();
        break;
      case "download-png-turn":
        downloadGameImg(
          `${gameContext.gameID}${gameDone ? "-v2" : ""}-${
            gameContext.turns.length + 1
          }.png`,
        );
        break;
      case "download-animated-gif-turn":
        downloadGameImg(
          `${gameContext.gameID}${gameDone ? "-v2-b" : "-a"}-${
            gameContext.turns.length + 1
          }.gif`,
        );
        break;
      case "view-3d-board":
        setBoard3DData(
          convertGameStateTo3DData(
            gameContext,
            gameContext.alphabet,
            gameContext.gameDocument,
            userID,
          ),
        );
        setBoard3DOpen(true);
        break;
      case "flip-board":
        props.onFlipBoard?.();
        break;
    }
  };

  return (
    <div className={props.boardEditingMode ? "board-editor-controls" : ""}>
      <div className="game-controls">
        <div className="secondary-controls">
          {!props.puzzleMode && !props.boardEditingMode && (
            <Dropdown
              menu={{
                items: optionsMenuItems,
                onClick: optionsMenuOnClick,
                theme: darkMode ? "dark" : "light",
              }}
              trigger={["click"]}
              disabled={gameHasNotStarted}
              placement="topLeft"
            >
              <Button>Options</Button>
            </Dropdown>
          )}
          {!props.puzzleMode && (
            <Popconfirm
              title="Are you sure you wish to pass?"
              onCancel={() => {
                setCurrentPopUp("NONE");
              }}
              onConfirm={() => {
                props.onPass();
                setCurrentPopUp("NONE");
              }}
              onOpenChange={(visible) => {
                setCurrentPopUp(visible ? "PASS" : "NONE");
              }}
              okText="Yes"
              cancelText="No"
              open={currentPopUp === "PASS"}
            >
              <Button
                ref={passButton}
                onClick={() => {
                  if (currentPopUp === "PASS") {
                    props.onPass();
                    setCurrentPopUp("NONE");
                  }
                }}
                disabled={!props.myTurn}
                type={
                  props.finalPassOrChallenge && props.myTurn
                    ? "primary"
                    : "default"
                }
              >
                Pass
                <span className="key-command">2</span>
              </Button>
            </Popconfirm>
          )}
        </div>
        <div className="secondary-controls">
          {!props.puzzleMode &&
            (wordCheckShown ? (
              <WordCheck
                gameID={gameContext.gameID}
                disabled={gameHasNotStarted}
                rack={props.rack}
                local={localWordCheck}
              />
            ) : props.isExamining &&
              props.challengeRule === ChallengeRule.FIVE_POINT ? (
              // For editor mode + 5-point challenges, skip the confirmation popover
              // since the word selection modal already serves as confirmation
              <Button
                ref={challengeButton}
                onClick={props.onChallenge}
                disabled={!props.challengeAllowed}
              >
                Challenge
                <span className="key-command">3</span>
              </Button>
            ) : (
              <Popconfirm
                title="Are you sure you wish to challenge?"
                onCancel={() => {
                  setCurrentPopUp("NONE");
                }}
                onConfirm={() => {
                  props.onChallenge();
                  setCurrentPopUp("NONE");
                }}
                onOpenChange={(visible) => {
                  setCurrentPopUp(visible ? "CHALLENGE" : "NONE");
                }}
                okText="Yes"
                cancelText="No"
                open={currentPopUp === "CHALLENGE"}
              >
                <Button
                  ref={challengeButton}
                  onClick={() => {
                    if (currentPopUp === "CHALLENGE") {
                      props.onChallenge();
                      setCurrentPopUp("NONE");
                    }
                  }}
                  disabled={!props.challengeAllowed}
                  hidden={props.challengeRule === ChallengeRule.VOID}
                >
                  Challenge
                  <span className="key-command">3</span>
                </Button>
              </Popconfirm>
            ))}
          <Button
            onClick={props.showExchangeModal}
            disabled={!(props.myTurn && props.exchangeAllowed)}
          >
            Exchange
            <span className="key-command">4</span>
          </Button>
        </div>
        {(() => {
          // Correspondence-only: when it is NOT the user's turn, the Play button
          // is a dead disabled control, so show "Next" in its place to jump to
          // the user's next on-turn game. This Next targets the exact same game
          // as the top-bar next-game cycler (props.onNextCorresGame ->
          // nextCorresGame in table.tsx), so the two always agree. Puzzles never
          // show it. We never render Next beside a live Play -- doing so led
          // players to misclick Next instead of Play.
          const showNext = !props.puzzleMode && !!props.hasNextCorresGame;
          if (!props.myTurn && showNext) {
            return (
              <Button
                type="primary"
                className="play next-game"
                onClick={props.onNextCorresGame}
              >
                <RightOutlined /> Next
                {props.corresGamesWaiting && props.corresGamesWaiting > 1 ? (
                  <span className="next-game-count">
                    ({props.corresGamesWaiting})
                  </span>
                ) : null}
              </Button>
            );
          }
          if (!props.playConfirm) {
            return (
              <Button
                type="primary"
                className="play"
                onClick={props.onCommit}
                disabled={!props.myTurn || props.finalPassOrChallenge}
              >
                {props.puzzleMode ? "Solve" : "Play"}
              </Button>
            );
          }
          // Asks first, above the button: a phone has no room below it, and
          // every screen asks in the same place. A tap on Play opens the
          // question; a second tap plays.
          return (
            <Popconfirm
              title={props.playConfirm}
              placement="top"
              onCancel={() => {
                setCurrentPopUp("NONE");
              }}
              onConfirm={() => {
                props.onCommit();
                setCurrentPopUp("NONE");
              }}
              onOpenChange={(visible) => {
                setCurrentPopUp(visible ? "PLAY" : "NONE");
              }}
              okText="Yes"
              cancelText="No"
              open={currentPopUp === "PLAY"}
            >
              <Button
                type="primary"
                className="play"
                onClick={() => {
                  if (currentPopUp === "PLAY") {
                    props.onCommit();
                    setCurrentPopUp("NONE");
                  }
                }}
                disabled={!props.myTurn || props.finalPassOrChallenge}
              >
                {props.puzzleMode ? "Solve" : "Play"}
              </Button>
            </Popconfirm>
          );
        })()}
      </div>
      {props.boardEditingMode && (
        <div className="secondary-controls">
          <ExamineGameControls
            lexicon={props.lexicon}
            darkMode={darkMode}
            onExportGCG={props.onExportGCG}
            gameDone={gameDone}
            puzzleMode={!!props.puzzleMode}
            exitable={props.exitableExaminer ?? true}
            editMode={!!props.boardEditingMode}
          />
        </div>
      )}
      {board3DData && (
        <React.Suspense fallback={null}>
          <Board3DModal
            open={board3DOpen}
            onClose={() => setBoard3DOpen(false)}
            data={board3DData}
            filename={`${gameContext.gameID}-3d-${gameContext.turns.length + 1}.png`}
          />
        </React.Suspense>
      )}
    </div>
  );
});

type EGCProps = {
  onRematch: () => void;
  showRematch: boolean;
  onExamine: () => void;
  onExportGCG: () => void;
  onFlipBoard?: () => void;
  onExit: () => void;
  tournamentPairedMode?: boolean;
  darkMode: boolean;
  puzzleMode: boolean;
  gameID: string;
  hasNextCorresGame?: boolean;
  onNextCorresGame?: () => void;
  corresGamesWaiting?: number;
};

const EndGameControls = (props: EGCProps) => {
  const [rematchDisabled, setRematchDisabled] = useState(false);
  const [board3DOpen, setBoard3DOpen] = useState(false);
  const [board3DData, setBoard3DData] = useState<Board3DData | null>(null);
  const { gameContext } = useGameContextStoreContext();
  const { loginState } = useLoginStateStoreContext();
  const { userID } = loginState;
  const gameHasNotStarted = gameContext.players.length === 0; // :shrug:
  const gameDone = true; // it is endgame controls after all

  return (
    <>
      <div className="game-controls">
        <div className="secondary-controls">
          {!props.puzzleMode && (
            <Dropdown
              menu={{
                items: [
                  {
                    key: "download-png",
                    label: "PNG",
                    disabled: gameHasNotStarted,
                  },
                  {
                    key: "download-animated-gif",
                    label: "Animated GIF of complete game",
                    disabled: gameHasNotStarted,
                  },
                  {
                    key: "download-gcg",
                    label: "GCG",
                    disabled: gameHasNotStarted,
                  },
                  {
                    key: "view-3d-board",
                    label: "3D Board",
                    disabled: gameHasNotStarted,
                  },
                  ...(props.onFlipBoard
                    ? [
                        {
                          key: "flip-board",
                          label: "Flip (6)",
                          disabled: gameHasNotStarted,
                        },
                      ]
                    : []),
                ],
                onClick: ({ key }) => {
                  switch (key) {
                    case "download-png":
                      downloadGameImg(
                        `${gameContext.gameID}${gameDone ? "-v2" : ""}.png`,
                      );
                      break;
                    case "download-animated-gif":
                      downloadGameImg(
                        `${gameContext.gameID}${gameDone ? "-v2-b" : "-a"}.gif`,
                      );
                      break;
                    case "download-gcg":
                      props.onExportGCG();
                      break;
                    case "view-3d-board":
                      setBoard3DData(
                        convertGameStateTo3DData(
                          gameContext,
                          gameContext.alphabet,
                          gameContext.gameDocument,
                          userID,
                        ),
                      );
                      setBoard3DOpen(true);
                      break;
                    case "flip-board":
                      props.onFlipBoard?.();
                      break;
                  }
                },
              }}
              trigger={["click"]}
              placement="topLeft"
            >
              <Button>Export</Button>
            </Dropdown>
          )}
          <Button disabled={gameHasNotStarted} onClick={props.onExamine}>
            Analyze
          </Button>
        </div>
        <div className="secondary-controls">
          {!props.puzzleMode && <Button onClick={props.onExit}>Exit</Button>}
        </div>
        {props.showRematch &&
          !props.tournamentPairedMode &&
          !rematchDisabled &&
          (props.hasNextCorresGame ? (
            // When a "Next" game is also available (correspondence/league),
            // the play-slot button was "Next" during the game and then
            // silently became "Rematch" at game end, so muscle-memory clicks
            // fired accidental rematch requests. Offer both actions in a menu
            // instead, so a click opens choices rather than firing Rematch.
            <Dropdown
              menu={{
                items: [
                  {
                    key: "next",
                    label: props.corresGamesWaiting
                      ? `Next (${props.corresGamesWaiting})`
                      : "Next",
                  },
                  {
                    key: "rematch",
                    label: "Rematch",
                  },
                ],
                onClick: ({ key }) => {
                  if (key === "next") {
                    props.onNextCorresGame?.();
                  } else if (key === "rematch") {
                    setRematchDisabled(true);
                    props.onRematch();
                  }
                },
              }}
              trigger={["click"]}
              placement="topLeft"
            >
              <Button type="primary" className="play">
                Game over
                {props.corresGamesWaiting ? (
                  <span className="next-game-count">
                    {" "}
                    <RightOutlined />
                    {props.corresGamesWaiting}
                  </span>
                ) : null}
              </Button>
            </Dropdown>
          ) : (
            <Button
              type="primary"
              data-testid="rematch-button"
              className="play"
              onClick={() => {
                setRematchDisabled(true);
                if (!rematchDisabled) {
                  props.onRematch();
                }
              }}
            >
              Rematch
            </Button>
          ))}
      </div>
      {board3DData && (
        <React.Suspense fallback={null}>
          <Board3DModal
            open={board3DOpen}
            onClose={() => setBoard3DOpen(false)}
            data={board3DData}
            filename={`${gameContext.gameID}-3d.png`}
          />
        </React.Suspense>
      )}
    </>
  );
};

export default GameControls;
