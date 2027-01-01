// The Analysis Board (Macondo in the browser): a Macondo release's bundle,
// which analysis-board.json pins (its version, URL and sha256). This puts it
// where the site serves it, under <into>/analysis-board/:
//   <version>/       the bundle (the page, gui.wasm, the engine, data/), with
//                    site.json (data beside it, lexica at /wasm/<dir>/, the
//                    Woogles look) and, in data/manifest.json, the lexica
//                    the analyzer's files have both a .kwg and a .klv2 of,
//                    and OMGNums' leaves (a game without a word graph)
//   web.html         a page that sends the browser on to <version>/web.html,
//                    query and all: liwords' links and old bookmarks
//   obs.html         the same for <version>/obs.html, the live analysis for
//                    OBS browser sources, whose addresses must outlive a
//                    version (only if the bundle has it)
//
// A version's files are its own: its page, gui.wasm and engine come from one
// build and their names carry no hash, so each version has its folder, and
// a browser never mixes one version's files with another's.
//
//   node scripts/fetch-board.mjs                 into public/ (the dev server)
//   node scripts/fetch-board.mjs --into dist     after a build, as CI runs it
//   node scripts/fetch-board.mjs --check         as CI runs it after a deploy:
//                                                exits 1 unless woogles.io
//                                                serves the pinned version as
//                                                the board needs it
//
// The bundle is kept in .analysis-board-cache/ and fetched again only when
// the pin changes. ANALYSIS_BOARD_BUNDLE, a bundle's path, is used in place
// of the pinned one, without its sha256 checked: for trying a build not yet
// released.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdir, readFile, rename, rm, stat, writeFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

const ui = path.dirname(path.dirname(fileURLToPath(import.meta.url)));
const pin = JSON.parse(
  await readFile(path.join(ui, "analysis-board.json"), "utf8"),
);
const wasmFiles = JSON.parse(
  await readFile(path.join(ui, "wasm-files.json"), "utf8"),
);
const sha256 = (bytes) => createHash("sha256").update(bytes).digest("hex");
const arg = (name) => {
  const i = process.argv.indexOf(name);
  return i < 0 ? undefined : process.argv[i + 1];
};

if (process.argv.includes("--check")) {
  await check(process.env.WOOGLES_SITE || "https://woogles.io");
} else {
  await install(path.resolve(ui, arg("--into") || "public"));
}

async function bundleBytes() {
  const local = process.env.ANALYSIS_BOARD_BUNDLE;
  if (local) {
    console.log(`the bundle ${local}, not the pinned one (not checked)`);
    return readFile(local);
  }
  const cache = path.join(ui, ".analysis-board-cache");
  const file = path.join(cache, `analysis-board-${pin.version}.tar.gz`);
  const have = await readFile(file).catch(() => null);
  if (have && sha256(have) === pin.sha256) return have;
  const response = await fetch(pin.url);
  if (!response.ok) throw new Error(`${pin.url}: HTTP ${response.status}`);
  const bytes = Buffer.from(await response.arrayBuffer());
  if (sha256(bytes) !== pin.sha256) {
    throw new Error(`${pin.url}: not the bundle analysis-board.json pins`);
  }
  await mkdir(cache, { recursive: true });
  await writeFile(`${file}.part`, bytes);
  await rename(`${file}.part`, file);
  console.log(`fetched the analysis board ${pin.version}`);
  return bytes;
}

async function install(into) {
  const board = path.join(into, "analysis-board");
  const dir = path.join(board, pin.version);
  const bytes = await bundleBytes();
  // unpacked whole, then moved into place
  const part = `${dir}.part`;
  await rm(part, { recursive: true, force: true });
  await mkdir(part, { recursive: true });
  execFileSync("tar", ["-xzf", "-", "-C", part], { input: bytes });
  const version = (await readFile(path.join(part, "VERSION"), "utf8")).trim();
  if (!process.env.ANALYSIS_BOARD_BUNDLE && version !== pin.version) {
    throw new Error(`the bundle is ${version}, not ${pin.version}`);
  }

  await writeFile(
    path.join(part, "site.json"),
    `${JSON.stringify({ dataUrl: "./data", lexicaUrl: `/wasm/${wasmFiles.dir}/`, woogles: true })}\n`,
  );
  // The lexica, which the site serves for its analyzer: those with both a
  // word graph and leaves.
  const sizes = new Map(wasmFiles.files.map((f) => [f.name, f.size]));
  const lexica = [...sizes.keys()]
    .filter((n) => n.endsWith(".kwg") && sizes.has(n.replace(/kwg$/, "klv2")))
    .map((n) => n.slice(0, -4))
    .sort();
  // And the leaves of a game played without a word graph: OMGNums, whose
  // plays are equations (a board from Macondo v1.0.7 on plays it).
  const leavesOnly = ["OMGNums"].filter((g) => sizes.has(`${g}.klv2`));
  const manifestPath = path.join(part, "data", "manifest.json");
  const manifest = JSON.parse(await readFile(manifestPath, "utf8"));
  // And their word maps, where the site serves one (<lexicon>.wmp.zst,
  // beside the word graph): the board reads those, which makes its sims
  // several times faster, rather than making each in memory, which takes
  // about six times the map (a phone has too little to make one). The board
  // finds them under lexicaUrl as lexica/<lexicon>.wmp.zst, and gives a
  // device only those that fit its memory.
  let wordMaps = 0;
  for (const lex of lexica) {
    for (const ext of ["kwg", "klv2"]) {
      manifest.files[`lexica/gaddag/${lex}.${ext}`] = sizes.get(
        `${lex}.${ext}`,
      );
    }
    if (sizes.has(`${lex}.wmp.zst`)) {
      manifest.files[`lexica/${lex}.wmp.zst`] = sizes.get(`${lex}.wmp.zst`);
      wordMaps++;
    }
  }
  for (const g of leavesOnly) {
    manifest.files[`lexica/gaddag/${g}.klv2`] = sizes.get(`${g}.klv2`);
  }
  await writeFile(manifestPath, JSON.stringify(manifest));

  await rm(dir, { recursive: true, force: true });
  await rename(part, dir);
  for (const page of ["web.html", "obs.html"]) {
    const has = await stat(path.join(dir, page)).catch(() => null);
    if (has || page === "web.html") {
      await writeFile(
        path.join(board, page),
        forwardingPage(`./${pin.version}/${page}`),
      );
    } else {
      await rm(path.join(board, page), { force: true });
    }
  }
  const size = (await stat(path.join(dir, "gui.wasm"))).size;
  console.log(
    `the analysis board ${version} in ${path.relative(ui, dir)} (gui.wasm ${Math.round(size / 1e6)} MB; ${lexica.length} lexica, ${wordMaps} word maps)`,
  );
}

function forwardingPage(to) {
  return `<!doctype html>
<meta charset="utf-8" />
<title>Analysis Board</title>
<script>
  location.replace(${JSON.stringify(to)} + location.search + location.hash);
</script>
<noscript><a href=${JSON.stringify(to)}>Analysis Board</a></noscript>
`;
}

async function check(site) {
  const at = `${site}/analysis-board/${pin.version}`;
  const problems = [];
  const expect = (what, ok, saw) => {
    if (!ok) problems.push(`${what}: ${saw}`);
  };
  const get = async (url, init) => {
    const r = await fetch(url, { cache: "no-store", ...init });
    return { r, h: (k) => r.headers.get(k) || "" };
  };

  const version = await get(`${at}/VERSION`);
  const text = (await version.r.text()).trim();
  expect(`${at}/VERSION`, text === pin.version, `"${text.slice(0, 40)}"`);

  for (const page of [`${at}/web.html`, `${site}/analysis-board/web.html`]) {
    const { r, h } = await get(page, { method: "HEAD" });
    expect(page, r.ok, `HTTP ${r.status}`);
    expect(
      `${page} COOP`,
      h("cross-origin-opener-policy") === "same-origin",
      h("cross-origin-opener-policy") || "none",
    );
    expect(
      `${page} COEP`,
      h("cross-origin-embedder-policy") === "require-corp",
      h("cross-origin-embedder-policy") || "none",
    );
  }
  for (const name of ["gui.wasm", "macondo-zig.wasm"]) {
    const url = `${at}/${name}`;
    const { r, h } = await get(url, {
      method: "HEAD",
      headers: { "accept-encoding": "br, gzip" },
    });
    expect(url, r.ok, `HTTP ${r.status}`);
    expect(
      `${url} type`,
      h("content-type") === "application/wasm",
      h("content-type"),
    );
    expect(
      `${url} encoding`,
      h("content-encoding") === "br",
      h("content-encoding") || "none",
    );
  }
  if (problems.length) {
    console.error(
      `woogles.io doesn't serve the analysis board ${pin.version} as it needs:\n  ${problems.join("\n  ")}`,
    );
    process.exit(1);
  }
  console.log(`woogles.io serves the analysis board ${pin.version}`);
}
