import React, { useCallback, useState } from "react";
import { Col, Row, Select, Switch } from "antd";
import {
  useLocalStorage,
  useLocalStorageBool,
} from "../utils/use_local_storage";
import {
  CHAT_ALWAYS_TIMESTAMPS_KEY,
  CHAT_FONT_SCALE_KEY,
  CHAT_FONT_SCALE_OPTIONS,
} from "../chat/chat_prefs";
import { ABSOLUTE_TIMES_KEY } from "../profile/history_prefs";
import {
  BLANK_LETTERS_KEY,
  CONFIRM_PLAY_KEY,
  DRAWN_APART_KEY,
} from "../gameroom/play_prefs";
import {
  preferredSortOrder,
  setPreferredSortOrder,
  setSharedEnableAutoShuffle,
  sharedEnableAutoShuffle,
} from "../store/constants";
import "../gameroom/scss/gameroom.scss";
import { BoardPreview } from "./board_preview";
import { syncWebPush } from "./web_push_setting";
import { PushService } from "../gen/api/proto/push_service/push_service_pb";
import { useClient } from "../utils/hooks/connect";
import { MatchLexiconDisplay, puzzleLexica } from "../shared/lexicon_display";
import { TouchBackend } from "react-dnd-touch-backend";
import { DndProvider } from "react-dnd";
import {
  useUIStore,
  selectBoardMode,
  selectTileMode,
} from "../stores/ui-store";
import {
  getTurnNotificationPreference,
  setTurnNotificationPreference,
  requestNotificationPermission,
  getNotificationPermissionState,
} from "../utils/notifications";

const previewTilesLayout = [
  "               ",
  "               ",
  "               ",
  "               ",
  "               ",
  "               ",
  "               ",
  "  WOOGLES OmG  ",
  "               ",
  "               ",
  "               ",
  "               ",
  "               ",
  "               ",
  "               ",
];

const KNOWN_TILE_ORDERS = [
  {
    name: "Alphabetical",
    value: "",
  },
  {
    name: "Vowels first",
    value: "AÄEIOÖUÜÆØÅ",
  },
  {
    name: "Consonants first",
    value: "BCÇDFGHJKLMNPQRSTVWXYZ",
  },
  {
    name: "Descending points",
    value: "QZJXKFHVWYBCMPDG",
  },
  {
    name: "Blanks first",
    value: "?",
  },
];

const KNOWN_BOARD_STYLES = [
  {
    name: "Default",
    value: "",
  },
  {
    name: "Cheery",
    value: "cheery",
  },
  {
    name: "Almost Colorless",
    value: "charcoal",
  },
  {
    name: "Forest",
    value: "forest",
  },
  {
    name: "Aflame",
    value: "aflame",
  },
  {
    name: "Teal and Plum",
    value: "tealish",
  },
  {
    name: "Pastel",
    value: "pastel",
  },
  {
    name: "Vintage",
    value: "vintage",
  },
  {
    name: "Balsa",
    value: "balsa",
  },
  {
    name: "Mahogany",
    value: "mahogany",
  },
  {
    name: "Metallic",
    value: "metallic",
  },
];

const KNOWN_TILE_STYLES = [
  {
    name: "Default",
    value: "",
  },
  {
    name: "Charcoal",
    value: "charcoal",
  },
  {
    name: "White",
    value: "whitish",
  },
  {
    name: "Mahogany",
    value: "mahogany",
  },
  {
    name: "Balsa",
    value: "balsa",
  },
  {
    name: "Brick",
    value: "brick",
  },
  {
    name: "Forest",
    value: "forest",
  },
  {
    name: "Teal",
    value: "tealish",
  },
  {
    name: "Plum",
    value: "plumish",
  },
  {
    name: "Pastel",
    value: "pastel",
  },
  {
    name: "Fuchsia",
    value: "fuchsiaish",
  },
  {
    name: "Blue",
    value: "blueish",
  },
  {
    name: "Metallic",
    value: "metallic",
  },
];

const makeTileOrderValue = (tileOrder: string, autoShuffle: boolean) =>
  JSON.stringify({ tileOrder, autoShuffle });

export const Preferences = React.memo(() => {
  const themeMode = useUIStore((state) => state.themeMode);
  const setThemeMode = useUIStore((state) => state.setThemeMode);

  // Use Zustand store for board and tile modes
  const boardMode = useUIStore(selectBoardMode);
  const setBoardMode = useUIStore((state) => state.setBoardMode);
  const tileMode = useUIStore(selectTileMode);
  const setTileMode = useUIStore((state) => state.setTileMode);

  const [chatFontScale, setChatFontScale] = useLocalStorage(
    CHAT_FONT_SCALE_KEY,
    "1",
  );
  const [alwaysShowChatTimestamps, setAlwaysShowChatTimestamps] =
    useLocalStorageBool(CHAT_ALWAYS_TIMESTAMPS_KEY);
  const [gameHistoryDates, setGameHistoryDates] =
    useLocalStorageBool(ABSOLUTE_TIMES_KEY);
  const [confirmPlay, setConfirmPlay] = useLocalStorageBool(CONFIRM_PLAY_KEY);
  const [blankLetters, setBlankLetters] =
    useLocalStorageBool(BLANK_LETTERS_KEY);
  const [drawnApart, setDrawnApart] = useLocalStorageBool(DRAWN_APART_KEY);

  const initialPuzzleLexicon =
    localStorage?.getItem("puzzleLexicon") || undefined;
  const [puzzleLexicon, setPuzzleLexicon] = useState<string | undefined>(
    initialPuzzleLexicon,
  );

  const [turnNotifications, setTurnNotifications] = useState(
    getTurnNotificationPreference(),
  );
  const [permissionState, setPermissionState] = useState(
    getNotificationPermissionState(),
  );

  const handleUserTileChange = useCallback(
    (tileStyle: string) => {
      // Zustand store handles localStorage and body class updates
      setTileMode(tileStyle || "");
    },
    [setTileMode],
  );

  const handlePuzzleLexiconChange = useCallback((lexicon: string) => {
    localStorage.setItem("puzzleLexicon", lexicon);
    setPuzzleLexicon(lexicon);
  }, []);

  // The switch also subscribes this device to web push, or unsubscribes it.
  // A failure there is only logged: the switch still works for notifications
  // in an open tab, and a server without web push is not an error.
  const pushClient = useClient(PushService);
  const syncPush = useCallback(
    (on: boolean) => {
      syncWebPush(pushClient, on).catch((e) =>
        console.log("Updating this device's web push failed:", e),
      );
    },
    [pushClient],
  );

  // Permission is asked for only when the switch is turned on: browsers expect
  // a click behind the prompt (Firefox refuses one without), and a prompt on
  // opening the page was easy to miss or dismiss.
  const handleTurnNotificationsChange = useCallback(
    async (checked: boolean) => {
      if (checked) {
        const currentPermission = getNotificationPermissionState();

        if (currentPermission === "denied") {
          // Show alert about blocked permission
          alert(
            "Notifications are blocked. Please enable them in your browser settings.",
          );
          return;
        }

        if (currentPermission === "default") {
          // Request permission first
          const granted = await requestNotificationPermission();
          setTurnNotificationPreference(granted);
          setTurnNotifications(granted);
          syncPush(granted);
          // Whatever the browser now says: a dismissed prompt leaves it
          // undecided, so the switch can be tried again rather than show as
          // blocked.
          setPermissionState(getNotificationPermissionState());
        } else if (currentPermission === "granted") {
          // Permission already granted, just update preference
          setTurnNotificationPreference(true);
          setTurnNotifications(true);
          syncPush(true);
        }
      } else {
        setTurnNotificationPreference(false);
        setTurnNotifications(false);
        syncPush(false);
      }
    },
    [syncPush],
  );

  const handleUserBoardChange = useCallback(
    (boardStyle: string) => {
      // Zustand store handles localStorage and body class updates
      setBoardMode(boardStyle || "");
    },
    [setBoardMode],
  );

  const [reevaluateTileOrderOptions, setReevaluateTileOrderOptions] =
    useState(0);
  const [tileOrder, setTileOrder] = useState(preferredSortOrder ?? "");
  const handleTileOrderAndAutoShuffleChange = useCallback((value: string) => {
    try {
      const parsedStuff = JSON.parse(value);
      const { tileOrder: newTileOrder, autoShuffle: newAutoShuffle } =
        parsedStuff;
      setTileOrder(newTileOrder);
      setPreferredSortOrder(newTileOrder);
      setSharedEnableAutoShuffle(newAutoShuffle);
      setReevaluateTileOrderOptions((x) => (x + 1) | 0);
    } catch (e) {
      console.error(e);
    }
  }, []);
  const localEnableAutoShuffle = sharedEnableAutoShuffle;
  const tileOrderValue = React.useMemo(
    () => makeTileOrderValue(tileOrder, localEnableAutoShuffle),
    [tileOrder, localEnableAutoShuffle],
  );
  const tileOrderOptions = React.useMemo(() => {
    void reevaluateTileOrderOptions;
    const ret: Array<{ name: React.ReactElement<Element>; value: string }> = [];
    const pushTileOrder = (
      name: string,
      value: string,
      autoShuffle: boolean,
    ) => {
      // Design only wants "Random" for "Alphabetical".
      if (
        !(
          (tileOrder === value && autoShuffle === localEnableAutoShuffle) ||
          name === "Alphabetical" ||
          !autoShuffle
        )
      ) {
        return;
      }
      let nameText = name;
      let hoverHelp = null;
      if (autoShuffle !== localEnableAutoShuffle) {
        hoverHelp = `(turn ${autoShuffle ? "on" : "off"} auto-shuffle)`;
      }
      if (name === "Alphabetical" && autoShuffle) {
        nameText = "Random";
        hoverHelp = "(automatically shuffle tiles at every turn)";
      } else if (autoShuffle) {
        // The page should still work logically if this is set manually.
        // localStorage.enableAutoShuffle = true;
        nameText = `${nameText} (auto-shuffle)`;
      }
      ret.push({
        name: (
          <React.Fragment>
            {nameText}
            {hoverHelp && (
              <React.Fragment>
                {" "}
                <span className="hover-help">{hoverHelp}</span>
              </React.Fragment>
            )}
          </React.Fragment>
        ),
        value: makeTileOrderValue(value, autoShuffle),
      });
    };
    const addTileOrder = ({ name, value }: { name: string; value: string }) => {
      pushTileOrder(name, value, false);
      pushTileOrder(name, value, true);
    };
    let found = false;
    for (const { name, value } of KNOWN_TILE_ORDERS) {
      if (value === tileOrder) found = true;
      addTileOrder({ name, value });
    }
    if (!found) {
      addTileOrder({ name: "Custom", value: tileOrder });
    }
    return ret;
  }, [reevaluateTileOrderOptions, tileOrder, localEnableAutoShuffle]);

  return (
    <div className="preferences">
      <h3>Preferences</h3>
      <div className="section-header">Display</div>
      <div className="toggles-section">
        <div className="toggle-fill">
          <div className="toggle-section">
            <div className="title">Dark mode</div>
            <div>
              <div>Use the dark version of the Woogles UI on Woogles.io</div>
              <Switch
                checked={themeMode === "dark"}
                onChange={(checked: boolean) =>
                  setThemeMode(checked ? "dark" : "light")
                }
                className="dark-toggle"
              />
            </div>
          </div>
          <div className="toggle-section">
            <div className="title">Notifications</div>
            <div>
              <div>
                Let Woogles notify you on this device, such as when it's your
                turn
                {permissionState === "denied" && (
                  <div style={{ marginTop: 8, fontSize: 12, color: "#ff4d4f" }}>
                    Permission blocked.{" "}
                    <a
                      href="#"
                      onClick={(e) => {
                        e.preventDefault();
                        alert(
                          "To enable notifications:\n\n" +
                            "Chrome/Edge: Click the icon at the left of the address bar > Site settings > Notifications > Allow. (Chrome always blocks them in incognito windows.)\n\n" +
                            "Firefox: Click the lock icon > Clear permissions > Refresh page\n\n" +
                            "Safari: Safari menu > Settings > Websites > Notifications > woogles.io > Allow",
                        );
                      }}
                    >
                      How to enable in browser settings
                    </a>
                  </div>
                )}
                {permissionState === "unsupported" && (
                  <div style={{ marginTop: 8, fontSize: 12, color: "#8c8c8c" }}>
                    Your browser doesn't support notifications
                  </div>
                )}
              </div>
              <Switch
                checked={turnNotifications}
                onChange={handleTurnNotificationsChange}
                disabled={
                  permissionState === "denied" ||
                  permissionState === "unsupported"
                }
                className="notification-toggle"
              />
            </div>
          </div>
          <div className="toggle-section">
            <div className="title">Dates in game history</div>
            <div>
              <div>
                Show when profile games were played as dates instead of &quot;13
                days ago&quot;
              </div>
              <Switch
                checked={gameHistoryDates}
                onChange={setGameHistoryDates}
                className="game-history-dates-toggle"
              />
            </div>
          </div>
        </div>
      </div>
      <div className="section-header">OMGWords settings</div>
      <Row>
        <Col span={12}>
          <div className="tile-order">Default tile order</div>
          <Select
            className="tile-order-select"
            size="large"
            defaultValue={tileOrderValue}
            onChange={handleTileOrderAndAutoShuffleChange}
          >
            {tileOrderOptions.map(({ name, value }) => (
              <Select.Option value={value} key={value}>
                {name}
              </Select.Option>
            ))}
          </Select>
          <div className="tile-order">Tile style</div>
          <div className="tile-selection">
            <Select
              className="tile-style-select"
              size="large"
              value={tileMode}
              onChange={handleUserTileChange}
            >
              {KNOWN_TILE_STYLES.map(({ name, value }) => (
                <Select.Option value={value} key={value}>
                  {name}
                </Select.Option>
              ))}
            </Select>
          </div>
          <div className="board-style">Board style</div>
          <div className="board-selection">
            <Select
              className="board-style-select"
              size="large"
              value={boardMode}
              onChange={handleUserBoardChange}
            >
              {KNOWN_BOARD_STYLES.map(({ name, value }) => (
                <Select.Option value={value} key={value}>
                  {name}
                </Select.Option>
              ))}
            </Select>
          </div>
          <div className="previewer">
            <DndProvider backend={TouchBackend}>
              <BoardPreview
                tilesLayout={previewTilesLayout}
                lastPlayedTiles={{
                  R7C10: true,
                  R7C11: true,
                  R7C12: true,
                }}
              />
            </DndProvider>
          </div>
        </Col>
      </Row>
      <div className="toggles-section">
        <div className="toggle-fill">
          <div className="toggle-section">
            <div className="title">Confirm plays</div>
            <div>
              <div>Ask before each play</div>
              <Switch
                checked={confirmPlay}
                onChange={setConfirmPlay}
                className="confirm-play-toggle"
              />
            </div>
          </div>
          <div className="toggle-section">
            <div className="title">Letters on blanks</div>
            <div>
              <div>
                Tap or hold a blank on the rack to show a letter on it, two
                fingers or right-click to go back
              </div>
              <Switch
                checked={blankLetters}
                onChange={setBlankLetters}
                className="blank-letters-toggle"
              />
            </div>
          </div>
          <div className="toggle-section">
            <div className="title">New tiles apart</div>
            <div>
              <div>
                After a play or a recall, keep the tiles left as arranged and
                put the others after them
              </div>
              <Switch
                checked={drawnApart}
                onChange={setDrawnApart}
                className="drawn-apart-toggle"
              />
            </div>
          </div>
        </div>
      </div>
      <div className="section-header">OMGWords Puzzle Mode settings</div>
      <Row>
        <Col span={12}>
          <Select
            className="puzzle-lexicon-selection"
            size="large"
            onChange={handlePuzzleLexiconChange}
            defaultValue={puzzleLexicon}
          >
            {puzzleLexica.map((k) => (
              <Select.Option key={k} value={k}>
                <MatchLexiconDisplay lexiconCode={k} useShortDescription />
              </Select.Option>
            ))}
          </Select>
        </Col>
      </Row>
      <div className="section-header">Chat</div>
      <Row>
        <Col span={12}>
          <div className="chat-text-size">Chat text size</div>
          <div className="chat-size-selection">
            <Select
              className="chat-font-size-select"
              size="large"
              value={chatFontScale}
              onChange={setChatFontScale}
            >
              {CHAT_FONT_SCALE_OPTIONS.map(({ label, value }) => (
                <Select.Option value={value} key={value}>
                  {label}
                </Select.Option>
              ))}
            </Select>
          </div>
        </Col>
      </Row>
      <div className="toggles-section">
        <div className="toggle-fill">
          <div className="toggle-section">
            <div className="title">Always show chat timestamps</div>
            <div>
              <div>Show chat timestamps instead of only on hover</div>
              <Switch
                checked={alwaysShowChatTimestamps}
                onChange={setAlwaysShowChatTimestamps}
                className="chat-timestamps-toggle"
              />
            </div>
          </div>
        </div>
      </div>
    </div>
  );
});
