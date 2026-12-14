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
- It reads cross-tables' annotated games through Woogles
  (`CrossTablesService`, `pkg/crosstables`): cross-tables lets no other
  site's pages read it.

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

## Hidden until it's switched on

The ways into the board (the Macondo button in Analyze, the computer
analysis's "Open in Macondo", the game menu's item, the top bar's and the
footer's links) show only with the secret setting "Analysis board"
(Settings, Secret features: localStorage `enableAnalysisBoard`). The
board's page and `/analysis/<gameID>` work either way.

## Deploying it

The frontend goes to the `woogles.io` bucket (`scripts/deploy-s3.sh`, from
CI's `build_fe`), which CloudFront serves. The board adds three things to
that.

### Its files: Macondo's, pinned and versioned

| File                                                              | Size   | Brotli |
| ----------------------------------------------------------------- | ------ | ------ |
| `gui.wasm` (the app's Go side)                                    | 35 MB  | 4.7 MB |
| `macondo-zig.wasm` (the engine)                                   | 8 MB   | 1.7 MB |
| `data/`                                                           | 1.4 MB |        |
| `assets/` (hashed names), `web.html`, `site.json`, `wasm_exec.js` | small  |        |

- Macondo builds the board as one bundle, `analysis-board-<version>.tar.gz`,
  with its sha256 (its CI already builds both browser builds).
- liwords pins it as it pins wolges' files: `analysis-board.json` names the
  version, the bundle's URL and its sha256. `build_fe` fetches it, checks
  the sha256 and unpacks it into `dist/analysis-board/<version>/`.
- A version is a folder of its own, because the board's own files don't
  carry hashes in their names: `gui.wasm`, the engine and the page must
  come from one build, and a folder per version means no browser mixes a
  cached old one with a new one. A version's files never change: cached a
  year, immutable.
- `/analysis-board/web.html` is a small page, never cached, that sends the
  browser on to the pinned version's, query string and all: old links and
  bookmarks keep working. liwords' own links go to the pinned version's
  page directly.

### Uploading: compressed beforehand

CloudFront compresses only files of up to about 10 MB, so `gui.wasm` would
go out whole (35 MB). `deploy-s3.sh` gets a section for `analysis-board/`:

- `.wasm` (and the larger `.js`) compressed with brotli before upload, and
  uploaded with `Content-Encoding: br`; `.wasm` as `application/wasm`.
  Every browser that runs the threaded engine accepts brotli.
- `analysis-board/<version>/` cached a year, immutable; the forwarding page
  `no-cache`.
- The pinned version never expires (as the analyzer's folder doesn't);
  older versions go after the usual `RETAIN_DAYS`, so an open tab keeps
  working.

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
headers, so their embeds keep working. If the distribution answers a
missing file with `index.html` (the app's fallback), a missing `.wasm`
comes back as a page, with a 200: CI checks the pinned version's files are
served before a deploy links to it, as `fetch-wasm.mjs --check` does for
wolges' files, and without the headers (CloudFront adds none to
its error responses).

### In order

1. The API: it carries `CrossTablesService`, which the board's cross-tables
   games come through.
2. The CloudFront behavior (harmless before the files are there).
3. The frontend: the board's files, and the links to it (the top bar's
   menu, the footer, Analyze, the computer analysis's turns).
4. Checked live: `curl -I` on the pinned page shows both headers, and on
   `gui.wasm` `content-encoding: br` and `application/wasm`;
   `crossOriginIsolated` is true in the page; a game opens and a sim runs.

Going back is pinning the version before: its files are still there.

Macondo is GPL-3.0: the board's About links to its source.
