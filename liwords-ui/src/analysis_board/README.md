# The Analysis Board

Macondo's app and engine, built as WebAssembly, analyzing a finished or
annotated game in the player's browser: sims, endgames, pre-endgames,
reads. The board is Macondo's (`gui/web` in domino14/macondo, whose
DESIGN.md says what it is and how it relates to annotation and
broadcasts); this folder links to it.

- Analyze is the way in: the analyzer's Macondo button (the logo, beside
  the computer analysis's) opens the board at the turn examined, in
  finished and annotated games; each turn of the computer analysis has an
  Open in Macondo link, at that turn; and so has the examine menu. They
  open it in the same tab, passing the page they're on as `back`, which
  the board's **Back to game** returns to (a path on this site only);
  `/analysis/<game id>[?turn=n]` sends the browser there. The top bar's
  and the footer's Analysis board links open it, with no game, in the
  same tab too. The board's turn is the number of events shown, as liwords
  counts them: Macondo has a turn for each event.
- It is its own page, `/analysis-board/web.html`, reached by a full page
  load: it needs headers no other page should have.
- It reads cross-tables' annotated games itself, from cross-tables' API
  (`api.cross-tables.com`) and its `annotatedGcg` function, which any
  site's pages may read. Boards up to Macondo v1.0.5 read them through
  Woogles instead (`CrossTablesService`, `pkg/crosstables`, which reads
  the same API), and it can go once no pinned board does.

## Trying it locally

Macondo's web build (`gui/web/build.sh`, then `gui/web/install-liwords.sh`)
goes under `public/analysis-board/` (git-ignored): the page, `gui.wasm`,
`macondo-zig.wasm`, `wasm_exec.js`, `assets/`, `data/` (letter
distributions, strategy files, `manifest.json`) and `site.json`, which
points the lexica at `/wasm/2026/`, where wolges' word graphs and leaves
already are. The dev server sends the board's headers for
`/analysis-board/` alone (`rsbuild.config.ts`);
`LIWORDS_API_PROXY=https://woogles.io npm start` runs it against Woogles'
API, to try the board on real games without the backend.

## The ways in

The Macondo button in Analyze (a finished, annotated or edited game), the
computer analysis's "Open in Macondo" on each turn, the game menu's "Open
in Macondo", and the top bar's and the footer's "Analysis board" links;
and `/analysis/<gameID>`. (They were behind a secret setting while the
board was tried out.)

## The live analysis for OBS

`/analysis-board/obs.html` is the engine without the board, for an OBS
browser source: the best plays in an annotated game's current position (or,
with `show=after`, how the last move ranked). It follows a game or a slot
through the events the other OBS sources use (`pkg/broadcasts/obs_handler.go`),
whose `game_id` tells it which game to load, and runs the engine in OBS's own
browser. The OBS Builder makes its address; its options are in Macondo's
`gui/frontend/src/web/obs/options.ts`. Like `web.html`, it forwards to the
pinned version's page, so an address in someone's scene keeps working.

## Deploying it

The frontend goes to the `woogles.io` bucket (`scripts/deploy-s3.sh`, from
CI's `deploy_fe`), which CloudFront serves. The board is a Macondo
release's bundle, pinned.

### Its files: a Macondo release's, pinned and versioned

| File                                                            | Size   | Brotli |
| --------------------------------------------------------------- | ------ | ------ |
| `gui.wasm` (the app's Go side)                                  | 35 MB  | 5 MB   |
| `macondo-zig.wasm` (the engine)                                 | 8 MB   | 1.8 MB |
| `data/`                                                         | 1.4 MB |        |
| `assets/` (hashed names), `web.html`, `wasm_exec.js`, `VERSION` | small  |        |

- Each Macondo release has `analysis-board-<version>.tar.gz` (its
  `gui/web/bundle.sh`), with its sha256.
- `analysis-board.json` pins one, as `wasm-files.json` pins wolges' files:
  its version, URL and sha256. To move to another release, run
  `npm run pin-board -- v1.0.5` (it checks the bundle against the
  release's `.sha256`), commit, merge: the deploy puts it on the site.
- `scripts/fetch-board.mjs` (`build_fe`, after the build) fetches it,
  checks its sha256 and unpacks it into `dist/analysis-board/<version>/`,
  with `site.json` (data beside the page, lexica at `/wasm/<dir>/`, the
  Woogles look) and, in `data/manifest.json`, the lexica `wasm-files.json`
  has both a `.kwg` and a `.klv2` of, those lexica's word maps it lists
  (`<lexicon>.wmp.zst`, as `lexica/<lexicon>.wmp.zst`), and the leaves of
  OMGNums, a game of equations with no word graph (`OMGNums.klv2`). `npm run
fetch-board` does the same into `public/`, for the dev server.
- **Word maps** make the board's sims several times faster. A board from
  Macondo v1.0.5 on reads them from `/wasm/<dir>/`, beside the word
  graphs, rather than making each in memory (about six times the map,
  more than a phone has), and gives a device only those that fit its
  memory. They're wolges' files as the rest of `/wasm/<dir>/` is: listed
  in `wasm-files.json`, uploaded by `scripts/upload-wasm.mjs`, one copy
  for every version of the board, kept by the browser across them. Only
  `.wmp.zst` (a sixth of the map), never a plain `.wmp`; a lexicon
  without one is made in memory on a computer, and goes without on a
  phone. `fetch-wasm.mjs` leaves them out of a fetch (the dev server and
  the tests don't need them) unless `--word-maps`. The maps are those
  Woogles' data folder has (EFS, `lexica/<lexicon>.wmp.zst`), each made
  from the word list of the `.kwg` served beside it.
- A version is a folder of its own, because the board's own files don't
  carry hashes in their names: `gui.wasm`, the engine and the page must
  come from one build, and a folder per version means no browser mixes a
  cached old one with a new one.
- `/analysis-board/web.html`, which liwords' links open, sends the browser
  on to the pinned version's page, query string and all: old links and
  bookmarks keep working.

### Uploading: compressed beforehand

CloudFront compresses only files of up to about 10 MB, so `gui.wasm` would
go out whole. `deploy-s3.sh`, for `analysis-board/`:

- A version the bucket already has (its `web.html` is there) is not sent
  again: a version's files never change.
- Its `.wasm` files go compressed with brotli, with `Content-Encoding: br`
  and `application/wasm` (every browser that runs the threaded engine
  accepts brotli); everything is cached a year; its page goes last, once
  its files are there.
- The forwarding page is revalidated on every load.
- Expiry is the bucket's usual: the deployed version is in every deploy's
  record, so it stays; one that is no longer deployed goes after
  `RETAIN_DAYS`, so an open tab keeps working.

### The headers: one CloudFront behavior

The engine's threads need `SharedArrayBuffer`, which a page has only when
it is cross-origin isolated. The production distribution
(`aws/cfn/cloudfront.yaml`) has a cache behavior for `/analysis-board/*`, on
the S3 origin, with a response headers policy (`woogles-analysis-board`)
adding:

- `Cross-Origin-Opener-Policy: same-origin`
- `Cross-Origin-Embedder-Policy: require-corp`

Everything the board loads is on the same site (its files, `/wasm/2026/`,
`/api/`), so `require-corp` blocks nothing; no other page gets these
headers, so their embeds keep working. The distribution answers a missing
file with `index.html` (the app's fallback), with a 200 and without these
headers (CloudFront adds none to its error responses).

### Checked after each deploy

`deploy_fe`'s last step, `fetch-board.mjs --check`: the pinned version's
`VERSION` is served, its page and the forwarding page come with both
headers, and its `.wasm` files with `application/wasm` and
`Content-Encoding: br`. It fails the job, after everything else has run.

Going back is pinning the version before.

Macondo is GPL-3.0: the board's About links to its source.
