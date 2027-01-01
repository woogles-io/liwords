// Pins a Macondo release's Analysis Board: analysis-board.json gets the
// release's version, its bundle's URL and the bundle's sha256. Each Macondo
// release carries the bundle and a .sha256 of it; this fetches both, checks
// one against the other, and keeps the bundle where fetch-board.mjs looks
// for it.
//
//   npm run pin-board -- v1.0.5
//
// Then commit analysis-board.json: the deploy after the merge puts that
// version on woogles.io.
import { createHash } from "node:crypto";
import { mkdir, writeFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

const version = process.argv[2];
if (!/^v\d+\.\d+\.\d+(-[\w.]+)?$/.test(version || "")) {
  console.error("usage: npm run pin-board -- <Macondo release, as v1.0.5>");
  process.exit(1);
}
const ui = path.dirname(path.dirname(fileURLToPath(import.meta.url)));
const name = `analysis-board-${version}.tar.gz`;
const url = `https://github.com/domino14/macondo/releases/download/${version}/${name}`;

const get = async (u) => {
  const r = await fetch(u);
  if (!r.ok) throw new Error(`${u}: HTTP ${r.status}`);
  return Buffer.from(await r.arrayBuffer());
};
const listed = (await get(`${url}.sha256`)).toString().split(/\s+/)[0];
const bytes = await get(url);
const sha256 = createHash("sha256").update(bytes).digest("hex");
if (sha256 !== listed) {
  throw new Error(
    `${name}: its sha256 is ${sha256}, the release lists ${listed}`,
  );
}

const cache = path.join(ui, ".analysis-board-cache");
await mkdir(cache, { recursive: true });
await writeFile(path.join(cache, name), bytes);
await writeFile(
  path.join(ui, "analysis-board.json"),
  `${JSON.stringify({ version, url, sha256 }, null, 2)}\n`,
);
console.log(
  `analysis-board.json pins ${version} (${Math.round(bytes.length / 1e5) / 10} MB, sha256 ${sha256.slice(0, 12)}…)`,
);
