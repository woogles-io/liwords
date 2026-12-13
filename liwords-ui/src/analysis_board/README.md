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
  open it in a new tab; `/analysis/<game id>[?turn=n]` sends the browser
  there. The board's turn is the number of events shown, as liwords
  counts them: Macondo has a turn for each event.
- It is its own page, `/analysis-board/web.html`, reached by a full page
  load: it needs headers no other page should have.
- It reads cross-tables' annotated games through Woogles
  (`CrossTablesService`, `pkg/crosstables`): cross-tables lets no other
  site's pages read it.

## Serving it

- Put Macondo's web build (`gui/web/build.sh`, then
  `gui/web/install-liwords.sh`) under `public/analysis-board/`: the page,
  `gui.wasm`, `macondo-zig.wasm`, `wasm_exec.js`, `data/` (letter
  distributions, strategy files, `manifest.json`) and `site.json`, which
  points the lexica at `/wasm/2026/`, where wolges' word graphs and
  leaves already are.
- `/analysis-board/*` must be served with
  `Cross-Origin-Opener-Policy: same-origin` and
  `Cross-Origin-Embedder-Policy: require-corp` (CloudFront: a response
  headers policy on that path), and `.wasm` as `application/wasm`,
  compressed (the two modules are 43 MB, 9.5 MB compressed). Everything it
  loads is same-origin: the page, `/wasm/2026/` and `/api/`.
- The dev server sends those headers for `/analysis-board/` alone
  (`rsbuild.config.ts`). `LIWORDS_API_PROXY=https://woogles.io npm start`
  runs it against Woogles' API, to try the board on real games without
  the backend.

Macondo is GPL-3.0: the board's About links to its source.
