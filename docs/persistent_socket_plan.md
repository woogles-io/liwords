# One socket per tab, and page state that belongs to pages

> **This file is the source of truth for this project.** It is written for
> someone starting cold. Update the Progress table in the PR that lands each
> phase, and correct anything here that turns out to be wrong.
>
> File and line references are to master at `f2e4c6018` (2026-12-22). Lines
> drift: search for the names. Sizes are estimates. Items marked **[check]** come
> from a code survey and weren't confirmed: confirm them before relying on them.

## Progress

| #   | Phase                                              | Status | PR  |
| --- | -------------------------------------------------- | ------ | --- |
| 0   | Tests for today's navigation behavior              | todo   |     |
| 1   | Session state above the page reset                 | todo   |     |
| 2   | Socket server: page visits                         | todo   |     |
| 3   | Browser: one persistent socket, behind a switch    | todo   |     |
| 4   | Message router, and game IDs on every game message | todo   |     |
| 5   | `GameProvider`                                     | todo   |     |
| 6   | `TournamentProvider`                               | todo   |     |
| 7   | Lobby, chat and presence providers                 | todo   |     |
| 8   | Remove the global reset and the old socket path    | todo   |     |

Each phase is at least one PR, can ship alone, and leaves the site working.
**Phase 4 onward doesn't have to follow immediately:** after phase 3 the
single connection is already in place.

## 1. What we want

Changing pages should change the page and nothing else.

1. **One WebSocket per tab**, open for the life of the tab. Navigation sends a
   message on it instead of closing it.
2. **Session state survives navigation:** who you are, permissions, friends,
   blocks, moderators, lag, the socket.
3. **Page state belongs to the page.** A game's state lives in a provider that
   the game's page mounts, and goes away when React unmounts it. Nothing is
   cleared by a global wipe.
4. **Several games can be live on one page**, each in its own provider, over
   the one socket. This project makes that possible. It doesn't build it.

### Not in scope

- **Woogles TV** (watching several games in the lobby). It comes next and is
  the reason for goal 4. See section 10.
- **Entity-keyed stores** (`games[id]`, `tournaments[id]`) that keep pages'
  data after you leave them. Going back to a page loads it again, as today.
- Changing the lobby's broadcast traffic, or NATS subjects.
- Redesigning any page. Players should notice faster page changes and nothing
  else.

### Behavior that must not change

- Leaving a page cancels the real-time seeks and match requests made from it.
  Correspondence seeks stay.
- Leaving a page un-readies you for a tournament game whose opponent hasn't
  readied.
- You are listed in the chats of the page you're on, and only those.
- A new game opens in the tab that sought or accepted it, and in no other tab.
- Tabs that loaded the old frontend keep working through every deploy.

## 2. How it works today

### In the browser

- `index.tsx` renders `BrowserRouter > LegacyStore > TransportProvider >
QueryClientProvider > BriefProfiles > App`.
- `store/store.tsx`: `Store` renders `<RealStore key={storeId}>`.
  `resetStore()` bumps the key, which **remounts the whole tree**: about 20
  contexts, `App`, and the socket.
- `App.tsx` (~line 233) calls `resetStore()` whenever `location.pathname`
  changes, and renders `null` until the remount. `Store` also calls it on
  every `popstate`, even if only the query string changed.
- `socket/socket.ts`, `LiwordsSocket`: on each mount, fetches a token
  (`GetSocketToken`), then opens `/ws?token=…&path=<pathname>`. The token
  response also gives the connection ID (`cid`) and the current frontend
  version, which drives the "please reload" prompt.
- `store/socket_handlers.ts`, `useOnSocketMsg`: one ~900-line switch that
  writes to every context.

### On the servers

- `services/socketsrv/pkg/hub`: `ServeWS` checks the token, asks the API which
  _realms_ the path means (`ipc.request.registerRealm`; the lobby is answered
  locally), asks whom the user follows (`ipc.request.getFollows`), and
  registers the client. **Realms never change after that.**
- `hub.addClient` joins the realms, then publishes `ipc.pb.initRealmInfo`. The
  API (`pkg/bus/bus.go`, `initRealmInfo`) sets presence and sends the page's
  starting state to `connid.<connID>`: seeks and games, a game's history, a
  tournament's games, who is in the chat.
- When the socket closes, `hub.removeClient` publishes `ipc.pb.leaveTab`, and
  `ipc.pb.leaveSite` too if it was the user's last socket on that server.
  `leaveTab` clears the connection's presence, deletes its real-time seeks and
  undoes its tournament readies, all keyed by connection ID. `leaveSite`
  deletes the user's remaining real-time seeks.
- Every tenth pong renews presence (`ipc.pb.pongReceived`, with the realms).

### What it costs

One production hour (2026-12-22, 02:00–03:00 UTC), logged-in users: 578 users
opened 3,784 connections. 2,071 of those (55%) came within 2 s of the same
user closing one, so were mostly page changes. The median connection lasted
about 30 s. Each costs a token request, a handshake, two API requests, a
`leaveTab` and usually a `leaveSite`.

## 3. The design in one page

```
BrowserRouter
└─ TransportProvider, QueryClientProvider
   └─ SessionProvider                      never remounts on navigation
      │  login, permissions, friends, blocks, mods, lag
      │  the socket, the current page visit, the message router
      └─ App → Routes
         ├─ /                 LobbyProvider        + chat, presence
         ├─ /game/:gameID     GameProvider key={gameID} + tournament, chat, …
         ├─ /tournament/…     TournamentProvider key={slug} + chat, presence
         └─ …
```

**A page visit** is the unit that replaces "a connection". Each navigation
starts one. The browser numbers them; the socket server gives each its own
connection ID, all over one WebSocket:

```
browser                      socket server                     API
  │ ws open ?token&path=/       │ registerRealm, getFollows      │
  │                             │ join realms, initRealmInfo ───▶│ (ID "abc")
  │                                                              │
  │ OPEN_PAGE{visit 1,          │                                │
  │   path "/game/xyz"} ───────▶│ registerRealm ────────────────▶│
  │                             │◀────────────────────── realms ─│
  │                             │ leaveTab for "abc" ───────────▶│ seeks, ready,
  │                             │ leave old realms, join new     │ presence of the
  │◀─ PAGE_OPENED{visit 1,      │                                │ old page go
  │     conn_id "abc_1"}        │                                │
  │                             │ initRealmInfo as "abc_1" ─────▶│
  │◀─ game history, chat list ──│◀─────────── connid.abc_1 ──────│
```

### Why a new connection ID for each visit

The API answers each message in its own goroutine, possibly on another server.
A slow reply to the lobby's `initRealmInfo` can arrive _after_ the switch to a
game. An acknowledgment alone can't catch that: nothing in the reply says which
page it was for.

With an ID per visit, late replies go to `connid.abc`, which no longer
resolves, and the socket server drops them, exactly as it drops messages for a
closed socket today. It also means:

- **The API needs no changes for page switching.** It treats connection IDs as
  opaque strings, and `leaveTab("abc")` does what it always did. (Phase 4 does
  add ID fields to some API messages.)
- Reusing one ID would be _wrong_: `clear_presence.lua` marks the ID closed for
  180 s and `renew_presence.lua` then refuses to renew it, so the user would
  drop out of chat lists.

## 4. Protocol

In `api/proto/ipc/ipc.proto`. Regenerate with `go generate`, never
`make proto`. Check that numbers 55 and 56 are still free on master.

```proto
OPEN_PAGE = 55;    // browser → socket server
PAGE_OPENED = 56;  // socket server → browser

// OpenPage says that the tab has moved to another page. The socket server
// handles it; it never reaches the API.
message OpenPage {
  // Counts up within a connection. The page in the socket's URL is visit 0.
  uint32 visit = 1;
  // The page's pathname, as in the socket's URL.
  string path = 2;
}

// PageOpened answers OpenPage. Everything sent before it belongs to an
// earlier visit; everything after it is for this one or for the whole session.
message PageOpened {
  uint32 visit = 1;
  // This visit's connection ID. NewGameEvent names tabs by it.
  string conn_id = 2;
}
```

Rules:

- The full page is sent each time, never a difference. Repeating a message is
  harmless, and reconnecting needs no history.
- A `visit` not greater than the current one changes nothing; the server
  answers with the current `PageOpened`.
- A new WebSocket starts again at visit 0, for the path in its URL.
- **Any failure closes the socket** (API timeout, bad reply). The browser then
  reconnects with its current path. That is today's recovery, already exercised
  on every deploy; don't build a second one.

## 5. Socket server (phase 2)

`services/socketsrv/pkg/hub`. No API change.

1. `parseAndExecuteMessage` handles `OPEN_PAGE` itself instead of forwarding
   it. Everything else is forwarded as now.
2. On the read pump: resolve the path's realms with the same code as
   `registerRealm` (have it return realms rather than set fields). Use a
   timeout well under `pongWait` (15 s), say 5 s: a blocked read pump can't
   process pongs. `ipcTimeout` is 10 s.
3. Hand a `visitChange` to `Run`, and **wait for `Run` to finish it**. A
   message sent just after `OPEN_PAGE` (`READY_FOR_GAME`) must go out under the
   new ID.
4. `Run`, in one iteration:
   1. If the client is already gone, just release the read pump.
   2. Publish `leaveTab` for the old ID. **Not `leaveSite`.**
   3. Leave the old realms in `h.realms`, `h.clients[c]` and `c.realms`; delete
      empty realms.
   4. Set the new ID, `<cid>_<visit>`, and re-key `clientsByConnID`.
   5. Join the new realms.
   6. Queue `PageOpened` on `c.send` (if it's full, remove the client, as
      elsewhere).
   7. Publish `initRealmInfo` for the new ID. Joining comes first so that a
      move made meanwhile isn't missed.
5. Replace `pongRealms`, so that renewals carry the new page's realms.

### Traps

- **Data races.** `c.connID` is set once today and read without a lock by the
  read pump (`extendTopic`, pongs, `sendError`), by `Run`, and by the write
  pump (`recordWrites`). It is about to change while they run. Keep the token's
  `cid` immutable and put the visit's ID behind an atomic or a lock.
  `pongRealms` is documented as never changing: let only the read pump write
  it. CI runs `go test -race`; make a test that would catch this.
- **`validConnID`** allows `_`, letters, digits and `-`, up to 64 characters.
  `.`, `#` and `:` would corrupt NATS subjects and presence entries.
- **The empty realm.** When `registerRealm` fails in the API, the bus answers
  with one realm, `""`. Today that leaves you connected to nothing. Keep that,
  and don't join `""`.
- **The follow index.** `getFollows` runs once per connection and is kept
  current by `follows.>` messages. Connections used to be short, so a missed
  message healed on the next page. Now it wouldn't: when NATS reconnects
  (`h.resync`), reload follows as well as realms.
- **NATS resync** uses the current ID and realms. Check that it still does.
- **Path length.** Refuse absurd ones; the socket already limits messages to
  2,048 bytes.
- **Anything that parses connection IDs in logs** will now see `_<n>` suffixes.
  Search the scripts and `.claude/skills` for uses.

### Tests

- A visit change moves the client between realms, re-keys the ID, and publishes
  `leaveTab(old)`, then `initRealmInfo(new)`; never `leaveSite`.
- A message to the old ID after the change reaches nobody.
- `PageOpened` is queued before anything sent to the new realms.
- Old clients (never send `OPEN_PAGE`) behave exactly as before.
- Stale and repeated visit numbers do nothing but answer.
- Disconnecting mid-change leaks no realm, client or goroutine.
- With real NATS, Redis and Postgres, as in
  `pkg/bus/presence_jobs_internal_test.go`: a seek made in visit 1 is gone in
  visit 2; a tournament ready is undone; the user is in the new chat's list and
  not the old one's, still so after a pong renewal and 180 s of (faked) time.
  CI has no NATS server, so such tests skip there: run them locally, and test
  the hub's logic without NATS.

## 6. Browser: session and socket (phases 1 and 3)

### Phase 1: session state above the reset

Add `SessionProvider` outside `Store`. `TransportProvider` and
`QueryClientProvider` must move outside it too, because it makes API calls.
Move into it, keeping every hook's name so that consumers don't change:

| State              | Hook                             | Consumer files |
| ------------------ | -------------------------------- | -------------- |
| Login, permissions | `useLoginStateStoreContext`      | 52             |
| Blocks             | `useExcludedPlayersStoreContext` | 7              |
| Friends            | `useFriendsStoreContext`         | 5              |
| Moderators, admins | `useModeratorStoreContext`       | 2              |
| Lag                | `useLagStoreContext`             | 2              |

Move with it the effects in `App.tsx` that load them. The socket still remounts
on each page in this phase.

Traps:

- **Login (`lobby/login.tsx`) and logout (`navigation/topbar.tsx`,
  `settings/settings.tsx`)** call the API and then `resetStore()`, relying on the
  remount to fetch a new token, close the login window and forget the previous
  user. Give the session one `restartSession()`: clear session state, reset
  pages, reconnect with a new token. Nothing of the previous user may remain:
  friends, blocks, permissions, react-query's cache, unsent chat.
- **`/embed` pages open no socket** and must not start to (`isEmbeddedPath` in
  `App.tsx`).
- **Data that was refreshed by accident.** These are refetched on every page
  today: blocks (which include people who blocked _you_, so no local action
  announces it), friends, permissions, mods. Refetch each when the window
  regains focus and when the socket reconnects, with a staleness limit of a few
  minutes. react-query does this; 48 files use it already.
- **`SetPermissions`** is dispatched as `[]` before the query answers. Don't let
  permissions flicker for someone already logged in.

### Phase 3: the persistent socket

`LiwordsSocket` moves into `SessionProvider` and stops depending on `pathname`.

**One number drives both sides.** The session owns `visit`. It is the key of
the page tree (what `storeId` is now) _and_ what is sent in `OPEN_PAGE`. So page
state can never be reset without the server resending the page's starting state,
or the reverse. `resetStore()` becomes "start a new visit". Today one
back-button press can reset twice (`popstate`, then the pathname); send
`OPEN_PAGE` once, after React commits, for the latest visit. Skipped numbers
are fine.

**Sending.**

- _Page messages_ (moves, ready, seeks, timed out, meta events) wait until this
  visit's `PAGE_OPENED`, then go in order. If the visit ends first, drop them.
  Chat names its own channel and isn't tied to a visit: send it as soon as the
  socket is open, and never drop it silently. This matters because **React runs children's effects before their
  parents'**: a page can try to send `READY_FOR_GAME` before the session has
  sent `OPEN_PAGE`.
- `OPEN_PAGE` itself is never queued while disconnected. On (re)connecting,
  compare the path in the socket's URL with the current one, and send
  `OPEN_PAGE` only if they differ.

`react-use-websocket` queues messages sent while disconnected and flushes them
on reconnecting. Its queue used to die with the page. Pass `keep: false` and
own the queue, or a move could be sent long after its page has gone.

**Receiving.** From the moment a visit starts until its `PAGE_OPENED`, drop
page-scoped messages and handle session-wide ones. Section 7 says which are
which. While the page tree is remounting there may be no handler for a moment:
hold messages until there is, and don't capture the old tree's handler
(`decodeToMsg` decodes asynchronously, so look the handler up when decoding
finishes, not when the frame arrives).

**State the pages read:**

- `connectedToSocket`: the WebSocket is open. For the top bar.
- `pageReady`: open, _and_ this visit is open. `chat/chat.tsx` (catching up
  after a drop) and `tournament/utils.ts` (loading metadata) want this one. The order matters
  for tournaments: join first, then load, because the reducer throws away
  updates that come before the load.
- `connID`: the ID of the open visit, from the token for visit 0 and from
  `PAGE_OPENED` after. `NEW_GAME_EVENT` compares it.
- `path`: remove it. `tournament/room.tsx` takes its path from
  `loginState.path`, which is set only when a token is fetched, so **it would
  load the previous tournament**. Use the router's pathname, but keep waiting
  for the session to know who the user is.

**New versions of the site.** The check runs on token fetches only, and a
frontend-only deploy doesn't restart the socket server, so a tab could go days
without hearing of one. Check on navigation and on window focus, at most every
30 minutes. `GetSocketToken` returns the version and is cheap (about 3 ms at the
median); use it until something better is needed.

**The switch.** Off by default, on with a `localStorage` key. Ship; use it
ourselves; then make it the default with the key as an opt-out. If
`PAGE_OPENED` doesn't come within 5 s, reconnect fully with the current path; if
that happens twice, use the old way for the rest of the tab's life. This covers
a socket server that was rolled back.

## 7. Messages (phase 4)

### Scope

A starting point, from who each message is published to. **Confirm each one**
by finding where it is sent (`AddAudience`, `pubToUser`, `pubToConnectionID`).

| Scope         | Messages                                                                                                                                                                                                                          |
| ------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Session       | `LAG_MEASUREMENT`, `ERROR_MESSAGE`, `SERVER_MESSAGE`, `PRESENCE_ENTRY`, `ACTIVE_GAME_ENTRY`, `NEW_GAME_EVENT`, `PROFILE_UPDATE_EVENT`, `ANALYSIS_COMPLETE`, `SEEK_REQUEST` addressed to you, `DECLINE_SEEK_REQUEST`, private chat |
| Game          | `GAME_HISTORY_REFRESHER`, `SERVER_GAMEPLAY_EVENT`, `SERVER_CHALLENGE_RESULT_EVENT`, `GAME_ENDED_EVENT`, `GAME_META_EVENT`, `REMATCH_STARTED`, `OMGWORDS_*`                                                                        |
| Tournament    | `TOURNAMENT_*`, `MONITORING_STREAM_STATUS_UPDATE`, `READY_FOR_TOURNAMENT_GAME`                                                                                                                                                    |
| Lobby, league | `SEEK_REQUEST(S)`, `SOUGHT_GAME_PROCESS_EVENT`, `ONGOING_GAMES`, `ONGOING_GAME_EVENT`, `GAME_DELETION`, `OUR_*`                                                                                                                   |
| Page chat     | `CHAT_MESSAGE`, `CHAT_MESSAGE_DELETED`, `USER_PRESENCE(S)`, by channel                                                                                                                                                            |
| Other pages   | `BROADCAST_*`, `LEAGUE_GAME_UPDATED`                                                                                                                                                                                              |

Some messages have more than one job. `TOURNAMENT_ROUND_STARTED` is also sent
to competitors on other pages, through their division's channel, though the
handler acts only where that tournament's state is loaded. A `SEEK_REQUEST` for you is a pop-up, a lobby row or a rematch prompt,
depending on where you are.

### The router

The session exposes `useSocketMessages(handler)`. Providers register handlers
and unregister on unmount. Split the switch in `socket_handlers.ts` along the
table above, one file per scope, **as a move with no behavior change** and its
own PR.

A page-scoped message that no provider takes is dropped, with a `console.warn`
in development. This matters: every context has no-op defaults, so a missing
provider otherwise **fails silently**.

Handlers must not ask "what is _the_ current game?". Where one needs to know
(a match request arriving during a game), the session keeps the set of games
the page has mounted.

### Identifiers

Before two games can be live, every game message must be matched to its game:

| Message                                            | Today                             | Do                                                        |
| -------------------------------------------------- | --------------------------------- | --------------------------------------------------------- |
| `SERVER_GAMEPLAY_EVENT`, `OMGWORDS_GAMEPLAY_EVENT` | have `game_id`; reducer checks it | nothing                                                   |
| `SERVER_CHALLENGE_RESULT_EVENT`                    | no ID                             | add `game_id` (`pkg/gameplay/game.go`, `handleChallenge`) |
| `REMATCH_STARTED`                                  | only the new game's ID            | add the finished game's ID                                |
| `GAME_HISTORY_REFRESHER`, `GAME_ENDED_EVENT`       | `history.uid`, ignored            | check it                                                  |
| `GAME_META_EVENT`                                  | `game_id`, ignored                | check it                                                  |
| `OMGWORDS_GAMEDOCUMENT`                            | `doc.uid`, ignored                | check it                                                  |

New fields are additions. Until the API that sends them is deployed, treat an
empty ID as "the only game on the page".

`ONGOING_GAMES` doesn't say whether it is for the lobby or a tournament; the
handler guesses from its contents (see liwords issue 614). Add the tournament's
ID. `TOURNAMENT_GAME_ENDED_EVENT` and `MONITORING_STREAM_STATUS_UPDATE` have
none either. Other tournament messages have one that handlers mostly ignore:
check it.

## 8. Page providers (phases 5 to 8)

Move state out of `RealStore` into providers mounted by routes. **Keep hook
names**, so that most consumers need no edit. While both exist, the global reset
stays; it is removed last.

### Phase 5: `GameProvider gameID`

Holds the game, examinable game, examine mode, tentative tiles, pool format,
timers, meta events, end message, rematch request and challenge result. It
registers for its own game's messages and **owns its clock**.

Mount it with `key={gameID}` around the _page component too_, not just its
state: `gameroom/table.tsx` relies on remounting for refs and local state
(`hasActivatedExamineRef`, the pinned next game, and others).

Mount it on every page that uses these hooks: `game/:gameID`, `anno/:gameID`,
`embed/game/:gameID`, `editor`, `puzzle`, and the lobby's puzzle preview
(`puzzles/puzzle_preview.tsx`), which has a game but isn't a game page.

What breaks without the reset, so what to test:

- **The next game has no clock.** `EndGame` in `game_reducer.ts` builds a state
  whose `clockController` is `null`, and `RefreshHistory` starts a clock only if
  it isn't.
- **A rematch can stay on the old board.** `RefreshHistory` ignores an empty
  history after the first one, without checking which game it is for.
- **Old clocks keep running,** and can report a time-out (`pTimedOut`) under the
  new page's game ID **[check]**. Stop the clock on unmount.
- Examine mode, placed tiles, end message and rematch prompt carry over.
- `handleNextCorresGame` in `table.tsx` forces a full page load to get a clean
  mount. Make it a normal navigation once this works.

Sounds, pop-ups and toasts must be switchable per provider. One game per page
keeps them on.

### Phase 6: `TournamentProvider`

27 consumer files. Mount it on `tournament/:slug` and `club/:slug`, keyed by
slug, and on game pages, keyed by game (a game learns its tournament from its
metadata). The top bar, seek form and chat's channel list read this context on
pages with no tournament. Give those a real "no tournament" value on purpose.

Going from one tournament to another must not apply updates for one to the
other: `initializedFromXHR` staying true would allow it **[check]**.

### Phase 7: lobby, chat, presence

- **Lobby:** `useLobbyStoreContext` is also used by the game table, league pages
  and tournament action panel, for your correspondence games and match requests **[check]**.
  Those parts belong to the session. Active games and open seeks belong to the
  lobby.
- **Chat:** messages of the page's channels belong to the page. The list of your
  private chats and their unread marks belong to the session. Keep the widget
  behaving as now: it returns to the page's default channel on navigation.
- **Presence:** the list only ever gains entries from `USER_PRESENCES`. Without
  a reset, people who left stay listed. Treat it as the full list for its
  channel. The seek form also reads presence; check what it needs.
- `useContextMatchContext` (3 files): keep it with the page.

### Phase 8: remove the reset

Delete `RealStore`'s key, `popstate` handling, `isCurrentLocation` in `App.tsx`,
and the old socket path in the browser. **Keep the server's `?path=`**: it is
how every connection starts, and how old tabs work. `visit` no longer resets
state; it still identifies pages to the server. Pages that share a component
across params (`profile/:username`, `leagues/:slug`, `broadcasts/:slug`,
`collections/:uuid`, `docs/…`, `settings/:section`, `puzzle/:puzzleID`,
`editor/:gameID`) have never seen a param change without a remount: review each,
and give it a `key` unless keeping its state is clearly right.

## 9. Order, size and shipping

| Phase | PRs | Risk                                           |
| ----- | --- | ---------------------------------------------- |
| 0     | 1   | Low                                            |
| 1     | 1   | Medium: login and logout                       |
| 2     | 1   | Medium: concurrency; nobody uses it until 3    |
| 3     | 1–2 | **High:** touches every page. Hence the switch |
| 4     | 1–2 | Medium                                         |
| 5     | 1–2 | High: live games and clocks                    |
| 6     | 1   | Medium                                         |
| 7     | 1–2 | Medium                                         |
| 8     | 1   | Medium: pages nobody thought of                |

Roughly 1,900–3,100 hand-written lines, tests included.

**Phase 0** pins down today's behavior first; there is almost no coverage of
navigation. Browser: lobby → tournament → lobby, game → rematch, a message
arriving after leaving its page, login, logout, back and forward.
`socket/socket.test.tsx` and `store/store.test.tsx` show how to mock the socket
and mount the store. Server: a closing tab's seeks, readies and presence.

**Deploying.** Phase 2 must be live on the socket server before phase 3 is
turned on: an old socket server forwards `OPEN_PAGE` to the API, which answers
with an error message the user sees. Deploying the socket server disconnects
everyone once. `.github/workflows/deploy-fargate.yml` redeploys it only if its
binary changed.

**Rolling back.** Phase 3: turn the switch off. Phase 2: safe while the switch is
off; with it on, tabs fall back by themselves (section 6).

**Did it work?** Compare the same hours before and after, with the `jaeger`
skill (traces are kept for about a day, so record the "before" first):

- `GetSocketToken` and `nats.request.getFollows` should fall by about half.
- `nats.publish.leaveSite` should fall sharply.
- `nats.publish.initRealmInfo`, `nats.publish.leaveTab` and
  `nats.request.registerRealm` should stay about level: pages still open and
  close.
- `ERROR_MESSAGE` and failed `READY_FOR_GAME` should not rise.
- Add a count of `PAGE_OPENED` time-outs. It should be near zero.

**Try by hand** before turning it on for everyone: two tabs, one seeking and one
idle, accept from a second account; navigate quickly through ten pages; navigate
with the network off, then on; restart the socket server during a game; restart
the API during a navigation; sleep a phone for ten minutes; log out in one tab
with another open; play a tournament round end to end; a rematch, watched by a
spectator.

## 10. What TV will need later

Don't build this now, but don't block it.

- A second list, separate from the page: games to watch without opening their
  pages, and which one's chat to be in. Changing it must **not** start a new
  visit, or it would cancel the viewer's seeks. So it will be its own message.
- The API must say which games may be watched: spectators can see both racks, so
  never a game the user is playing in.
- One `GameProvider` per game, side by side, with sound and pop-ups on for the
  main one only.
- An unfinished draft sits uncommitted in the local worktree
  `.claude/worktrees/tv-watch-signals`. It has the access check and a numbered presence update. It
  predates this design and is untested. **Leave it alone, and don't build on it
  for this project.**

## 11. Decisions

Settled:

- Middle path: session plus page providers, not entity-keyed stores. If one page
  proves slow to return to, keep that page's data then.
- One socket per tab, with a new connection ID for each visit.
- Any failure reconnects. No partial recovery.
- No new caches in server processes: the site is moving to several app servers.
  What a socket server knows about its own connections is fine.

Kept as today unless the owner says otherwise. **Ask, don't decide:**

1. Leaving the lobby cancels a real-time seek. A persistent socket would allow
   keeping it while you browse.
2. Leaving a tournament room un-readies you.
3. Chat returns to the page's channel on navigation, rather than staying in the
   private chat you had open.

## 12. Working on this

- Read `CLAUDE.md`. `source local.env` before Go tests; many need Postgres and
  Redis, and some need NATS.
- Run what CI runs: `go test -race ./...`, and in `liwords-ui`, `npm run test`
  and `npm run build`.
- One phase per branch: `persistent-socket-N-<slug>`, off master.
- Don't mix in cleanups. Moves and behavior changes go in separate commits.
- If the code contradicts this document, trust the code, fix the document, and
  say so in the PR. If it undermines a _decision_ above, stop and ask.
