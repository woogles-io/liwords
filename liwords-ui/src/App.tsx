import { AnalysisBoardRedirect } from "./analysis_board/analysis_board";
import React, {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  Navigate,
  Route,
  Routes,
  useLocation,
  useSearchParams,
} from "react-router";
import "./App.scss";

import { Table as GameTable } from "./gameroom/table";
import { SinglePuzzle } from "./puzzles/puzzle";
import TileImages from "./gameroom/tile_images";
import { Lobby } from "./lobby/lobby";
import {
  useExcludedPlayersStoreContext,
  useLoginStateStoreContext,
  useResetStoreContext,
  useModeratorStoreContext,
  FriendUser,
  useFriendsStoreContext,
} from "./store/store";

import { LiwordsSocket } from "./socket/socket";
import { DocsIndex } from "./docs/DocsIndex";
import { DocPage } from "./docs/DocPage";
import { Team } from "./about/team";
import { Register } from "./lobby/register";
import { PlayerProfile } from "./profile/profile";
import { Settings } from "./settings/settings";
import { useWebPushSync } from "./settings/web_push_setting";
import { PasswordReset } from "./lobby/password_reset";
import { NewPassword } from "./lobby/new_password";
import { VerifyEmail } from "./lobby/verify_email";
import { ConfirmEmailChange } from "./lobby/confirm_email_change";
import { applyHandoverStorage } from "./utils/handover";
import { encodeToSocketFmt } from "./utils/protobuf";
import { Clubs } from "./clubs";
import { TournamentRoom } from "./tournament/room";
import { TournamentWizard } from "./tournament/tournament_wizard";
import { TournamentsPage } from "./tournament/tournaments_page";
import { Admin } from "./admin/admin";
import { LeaguesList } from "./leagues/leagues_list";
import { LeaguePage } from "./leagues/league_page";
import { LeagueAdmin } from "./leagues/admin";
import { DonateSuccess } from "./donate_success";
import { TermsOfService } from "./about/termsOfService";
import { ChatMessageSchema } from "./gen/api/proto/ipc/chat_pb";
import { MessageType } from "./gen/api/proto/ipc/ipc_pb";
import Footer from "./navigation/footer";
import { Embed } from "./embed/embed";
import { ComponentGallery } from "./dev/component_gallery";

import { App as AntDApp } from "antd";
import { ConfigProvider } from "antd";
import { StyleProvider } from "@ant-design/cssinjs";
import { MantineProvider } from "@mantine/core";
import {
  wooglesTheme,
  wooglesCssVariablesResolver,
} from "./theme/woogles-theme";
import { liwordsDefaultTheme, liwordsDarkTheme } from "./themes";
import { useUIStore, selectThemeMode } from "./stores/ui-store";

import {
  connectErrorMessage,
  flashError,
  useClient,
} from "./utils/hooks/connect";
import {
  AuthenticationService,
  SocializeService,
} from "./gen/api/proto/user_service/user_service_pb";
import { BoardEditor } from "./boardwizard/editor";
import { CallbackHandler as ScrabblecamCallbackHandler } from "./boardwizard/callback_handler";
import { CollectionViewer } from "./collections/CollectionViewer";
import { BroadcastRoom } from "./broadcasts/BroadcastRoom";
import { BroadcastsList } from "./broadcasts/BroadcastsList";
import { EventsList } from "./events/EventsList";
import { EventPage } from "./events/EventPage";
import { EditBroadcast } from "./broadcasts/EditBroadcast";
import { create, toBinary } from "@bufbuild/protobuf";
import { useQuery } from "@connectrpc/connect-query";
import {
  getModList,
  getSelfPermissions,
} from "./gen/api/proto/user_service/user_service-AuthorizationService_connectquery";
import { ActionType } from "./actions/actions";

// Theme, board, and tile classes are now managed by Zustand store (see stores/ui-store.ts)
// The store automatically applies body classes on module load

const bnjyTile = localStorage?.getItem("bnjyMode") === "true";
if (bnjyTile) {
  document?.body?.classList?.add(`bnjyMode`);
}

// Migrate default lexicons on frontend.
const puzzleLexicon = localStorage?.getItem("puzzleLexicon");
switch (puzzleLexicon) {
  case "NWL20":
    localStorage.setItem("puzzleLexicon", "NWL23");
    break;
  case "FRA20":
    localStorage.setItem("puzzleLexicon", "FRA24");
    break;
  case "RD28":
    localStorage.setItem("puzzleLexicon", "RD29");
    break;
  case "CSW21":
    localStorage.setItem("puzzleLexicon", "CSW24");
    break;
}

// A temporary component until we auto-redirect with Cloudfront
const HandoverSignedCookie = () => {
  // No render.
  const [searchParams] = useSearchParams();
  const jwt = searchParams.get("jwt");
  const ls = searchParams.get("ls");
  const path = searchParams.get("path");

  const successFn = useCallback(() => {
    if (ls) {
      applyHandoverStorage(JSON.parse(ls));
    }
    if (path) {
      window.location.replace(path);
    }
  }, [ls, path]);
  const authClient = useClient(AuthenticationService);
  const cookieSetFunc = useCallback(async () => {
    if (!jwt) {
      return;
    }
    try {
      await authClient.installSignedCookie({ jwt });
      successFn();
    } catch (e) {
      flashError(e);
    }
  }, [authClient, jwt, successFn]);

  useEffect(() => {
    if (jwt) {
      cookieSetFunc();
    } else {
      successFn();
    }
  }, [cookieSetFunc, jwt, successFn]);

  return null;
};

const App = React.memo(() => {
  const {
    setExcludedPlayers,
    setBlockedPlayers,
    setExcludedPlayersFetched,
    pendingBlockRefresh,
    setPendingBlockRefresh,
  } = useExcludedPlayersStoreContext();

  const { loginState, dispatchLoginState } = useLoginStateStoreContext();
  const { loggedIn, userID } = loginState;
  useWebPushSync(loggedIn ? userID : undefined);

  const { setAdmins, setModerators } = useModeratorStoreContext();

  const { setFriends, pendingFriendsRefresh, setPendingFriendsRefresh } =
    useFriendsStoreContext();

  const { resetStore } = useResetStoreContext();
  const location = useLocation();

  const isEmbeddedPath = useMemo(() => {
    const embedPrefixes = ["/embed"];
    return embedPrefixes.some((v) => location.pathname.startsWith(v));
  }, [location.pathname]);

  const { data: modList } = useQuery(
    getModList,
    {},
    { enabled: !isEmbeddedPath },
  );
  // Fetch the current user's effective permission codes whenever they log in/out.
  // These drive all UI gating via hasPermission() in perms.ts.
  const { data: selfPerms } = useQuery(
    getSelfPermissions,
    {},
    { enabled: !isEmbeddedPath && loggedIn },
  );
  useEffect(() => {
    dispatchLoginState({
      actionType: ActionType.SetPermissions,
      payload: selfPerms?.permissions ?? [],
    });
  }, [selfPerms, loggedIn, dispatchLoginState]);

  // Get theme from Zustand store. The mode--* classes and the darkMode
  // localStorage key are written by src/stores/ui-store.ts, which owns them --
  // at module-evaluation time for the initial value, and in setThemeMode
  // thereafter. An effect here used to duplicate both writes, but it only ever
  // touched body, not documentElement, which is where the --woogles-* tokens are
  // declared. Two writers with different targets is a bug waiting to happen.
  const themeMode = useUIStore(selectThemeMode);

  const antdTheme = useMemo(() => {
    if (themeMode === "dark") {
      console.log("Using antd dark theme");
      return liwordsDarkTheme;
    }
    console.log("Using antd-default-theme");
    return liwordsDefaultTheme;
  }, [themeMode]);

  // See store.tsx for how this works.
  const [socketId, setSocketId] = useState(0);
  const resetSocket = useCallback(() => setSocketId((n) => (n + 1) | 0), []);

  const [liwordsSocketValues, setLiwordsSocketValues] = useState({
    sendMessage: (msg: Uint8Array) => {
      console.log("fakesend", msg);
    },

    justDisconnected: false,
  });
  const { sendMessage } = liwordsSocketValues;
  const knownLocation = useRef(location.pathname); // Remember the location on first render.
  const isCurrentLocation = knownLocation.current === location.pathname;
  useEffect(() => {
    if (!isCurrentLocation) {
      resetStore();
    }
  }, [isCurrentLocation, resetStore]);

  // Scroll to top on route change (unless there's a hash anchor)
  useEffect(() => {
    if (!location.hash) {
      window.scrollTo(0, 0);
    }
  }, [location.pathname, location.hash]);

  const socializeClient = useClient(SocializeService);
  const getFullBlocks = useCallback(() => {
    void userID; // used only as effect dependency
    (async () => {
      let toExclude = new Set<string>();
      let blocked = new Set<string>();
      try {
        if (loggedIn) {
          const resp = await socializeClient.getFullBlocks({});
          toExclude = new Set<string>(resp.userIds);
          blocked = new Set<string>(resp.blockedUserIds);
        }
      } catch (e) {
        console.log(e);
      } finally {
        setExcludedPlayers(toExclude);
        setBlockedPlayers(blocked);
        setExcludedPlayersFetched(true);
        setPendingBlockRefresh(false);
      }
    })();
  }, [
    loggedIn,
    userID,
    setExcludedPlayers,
    setBlockedPlayers,
    setExcludedPlayersFetched,
    setPendingBlockRefresh,
    socializeClient,
  ]);

  useEffect(() => {
    getFullBlocks();
  }, [getFullBlocks]);

  useEffect(() => {
    if (pendingBlockRefresh) {
      getFullBlocks();
    }
  }, [getFullBlocks, pendingBlockRefresh]);

  useEffect(() => {
    if (modList) {
      setAdmins(new Set<string>(modList?.adminUserIds));
      setModerators(new Set<string>(modList?.modUserIds));
    }
  }, [modList, setAdmins, setModerators]);

  const getFriends = useCallback(async () => {
    if (loggedIn) {
      try {
        const resp = await socializeClient.getFollows({});
        const friends: { [uuid: string]: FriendUser } = {};
        resp.users.forEach((f: FriendUser) => {
          friends[f.uuid] = f;
        });
        setFriends(friends);
      } catch (e) {
        console.log(e);
      } finally {
        setPendingFriendsRefresh(false);
      }
    }
  }, [setFriends, setPendingFriendsRefresh, loggedIn, socializeClient]);

  useEffect(() => {
    getFriends();
  }, [getFriends]);

  useEffect(() => {
    if (pendingFriendsRefresh) {
      getFriends();
    }
  }, [getFriends, pendingFriendsRefresh]);

  const sendChat = useCallback(
    (msg: string, chan: string) => {
      const evt = create(ChatMessageSchema, { message: msg, channel: chan });
      sendMessage(
        encodeToSocketFmt(
          MessageType.CHAT_MESSAGE,
          toBinary(ChatMessageSchema, evt),
        ),
      );
    },
    [sendMessage],
  );

  const authClient = useClient(AuthenticationService);
  // Some magic code here to force everyone to use the naked domain before
  // using Cloudfront to redirect:
  {
    const loc = window.location;
    if (loc.hostname.startsWith("www.")) {
      const redirectToHandoff = (path: string) => {
        const protocol = loc.protocol;
        const hostname = loc.hostname;
        const nakedHost = hostname.replace(/www\./, "");
        localStorage.clear();
        window.location.replace(`${protocol}//${nakedHost}${path}`);
      };
      authClient
        .getSignedCookie({})
        .then((response) => {
          console.log("got jwt", response.jwt);
          const newPath = `/handover-signed-cookie?${new URLSearchParams({
            jwt: response.jwt,
            ls: JSON.stringify(localStorage),
            path: loc.pathname,
          })}`;
          redirectToHandoff(newPath);
        })
        .catch((e) => {
          if (connectErrorMessage(e) === "need auth for this endpoint") {
            // We don't have a jwt because we're not logged in. That's ok;
            // let's hand off just the local storage then.
            const newPath = `/handover-signed-cookie?${new URLSearchParams({
              ls: JSON.stringify(localStorage),
              path: loc.pathname,
            })}`;
            redirectToHandoff(newPath);
          }
        });
    }
  }

  // Avoid useEffect in the new path triggering xhr twice.
  if (!isCurrentLocation) return null;

  return (
    // `layer` wraps antd's runtime CSS-in-JS in @layer antd, whose order is
    // declared in src/theme/layers.css. Layered CSS loses to unlayered CSS
    // regardless of specificity, so our SCSS reliably beats antd's generated
    // rules instead of having to out-specify them.
    // forceColorScheme rather than Mantine's own colour-scheme manager: the
    // Zustand store already owns the mode (and the legacy `darkMode` localStorage
    // key), and letting Mantine keep a second `mantine-color-scheme` key would
    // give us two sources of truth that can disagree.
    <MantineProvider
      theme={wooglesTheme}
      cssVariablesResolver={wooglesCssVariablesResolver}
      forceColorScheme={themeMode === "dark" ? "dark" : "light"}
    >
      <StyleProvider layer>
        <ConfigProvider theme={antdTheme}>
          <AntDApp>
            <div className="App">
              {!isEmbeddedPath && (
                <LiwordsSocket
                  key={socketId}
                  resetSocket={resetSocket}
                  setValues={setLiwordsSocketValues}
                />
              )}
              <Routes>
                <Route
                  path="/"
                  element={
                    <Lobby
                      sendSocketMsg={sendMessage}
                      sendChat={sendChat}
                      DISCONNECT={resetSocket}
                    />
                  }
                />
                <Route
                  path="tournament/:partialSlug/*"
                  element={
                    <TournamentRoom
                      sendSocketMsg={sendMessage}
                      sendChat={sendChat}
                    />
                  }
                />
                <Route
                  path="club/:partialSlug/*"
                  element={
                    <TournamentRoom
                      sendSocketMsg={sendMessage}
                      sendChat={sendChat}
                    />
                  }
                />
                <Route path="clubs" element={<Clubs />} />
                <Route path="tournaments" element={<TournamentsPage />} />
                <Route path="new-tournament" element={<TournamentWizard />} />
                <Route path="leagues" element={<LeaguesList />} />
                <Route path="leagues/admin" element={<LeagueAdmin />} />
                <Route
                  path="leagues/:slug"
                  element={
                    <LeaguePage
                      sendSocketMsg={sendMessage}
                      sendChat={sendChat}
                    />
                  }
                />
                <Route
                  path="game/:gameID"
                  element={
                    <GameTable
                      sendSocketMsg={sendMessage}
                      sendChat={sendChat}
                    />
                  }
                />
                <Route
                  path="puzzle"
                  element={<SinglePuzzle sendChat={sendChat} />}
                >
                  <Route
                    path=":puzzleID"
                    element={<SinglePuzzle sendChat={sendChat} />}
                  />
                </Route>
                <Route
                  path="anno/:gameID"
                  element={
                    <GameTable
                      sendSocketMsg={sendMessage}
                      sendChat={sendChat}
                      annotated
                    />
                  }
                />

                <Route
                  path="analysis/:gameID"
                  element={<AnalysisBoardRedirect />}
                />
                <Route path="embed/game/:gameID" element={<Embed />} />
                <Route path="editor" element={<BoardEditor />}>
                  <Route path=":gameID" element={<BoardEditor />} />
                </Route>
                <Route path="events" element={<EventsList />} />
                <Route path="events/:slug" element={<EventPage />} />
                <Route path="broadcasts" element={<BroadcastsList />} />
                <Route
                  path="broadcasts/new"
                  element={<Navigate to="/events" replace />}
                />
                <Route
                  path="broadcasts/:slug/edit"
                  element={<EditBroadcast />}
                />
                <Route path="broadcasts/:slug" element={<BroadcastRoom />} />
                <Route path="collections/:uuid" element={<CollectionViewer />}>
                  <Route
                    path="chapter/:chapterNumber"
                    element={<CollectionViewer />}
                  />
                </Route>
                <Route
                  path="scrabblecam/callback"
                  element={<ScrabblecamCallbackHandler />}
                />
                <Route path="docs" element={<DocsIndex />} />
                <Route path="docs/:manualId" element={<DocPage />} />
                <Route path="docs/:manualId/:sectionId" element={<DocPage />} />
                <Route path="about" element={<Team />} />
                <Route path="team" element={<Team />} />
                {/* Side-by-side antd/Mantine reference for the migration.
                    import.meta.env.DEV is statically false in production, so
                    the whole component tree-shakes out. It deliberately imports
                    no stylesheet -- a stylesheet import is a side effect that
                    survives tree-shaking even when the component does not.
                    Removed in Phase 9 with antd. */}
                {import.meta.env.DEV && (
                  <Route path="dev/components" element={<ComponentGallery />} />
                )}
                <Route path="terms" element={<TermsOfService />} />
                <Route path="register" element={<Register />} />
                <Route path="verify-email" element={<VerifyEmail />} />
                <Route
                  path="confirm-email-change"
                  element={<ConfirmEmailChange />}
                />
                <Route path="password">
                  <Route path="reset" element={<PasswordReset />} />
                  <Route path="new" element={<NewPassword />} />
                </Route>
                <Route path="profile/:username" element={<PlayerProfile />} />
                <Route path="profile/" element={<PlayerProfile />} />
                <Route path="settings" element={<Settings />}>
                  <Route path=":section" element={<Settings />} />
                </Route>
                <Route path="tile_images" element={<TileImages />}>
                  <Route path=":letterDistribution" element={<TileImages />} />
                </Route>
                <Route path="admin" element={<Admin />} />
                <Route
                  path="donate"
                  element={<Navigate replace to="/settings/donate" />}
                />
                <Route path="donate_success" element={<DonateSuccess />} />
                <Route
                  path="handover-signed-cookie"
                  element={<HandoverSignedCookie />}
                />
              </Routes>
              {!isEmbeddedPath && <Footer />}
            </div>
          </AntDApp>
        </ConfigProvider>
      </StyleProvider>
    </MantineProvider>
  );
});

export default App;
