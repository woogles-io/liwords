---
name: deploy-macondo-web
description: Put the newest Macondo release's web bundle (the Analysis Board - gui.wasm, macondo-zig.wasm and its page) on woogles.io, by pinning it in liwords-ui/analysis-board.json, opening the PR, and checking the site after the merge. Use when the user says a new Macondo is out or tagged, or asks to deploy, update, bump, pin or roll back Macondo's web build, wasm or the Analysis Board.
---

# Deploying Macondo's web bundle

Nothing is compiled here. Each Macondo release (domino14/macondo) carries `analysis-board-<version>.tar.gz`, built by its CI, with `gui.wasm`, `macondo-zig.wasm`, the page and its data. liwords pins one release in `liwords-ui/analysis-board.json`; CI fetches it into the frontend build, and **merging to master deploys it**. `liwords-ui/src/analysis_board/README.md` has the details.

This is only the board in the browser. Macondo's bot, the `macondo` version in `go.mod` (puzzle generation) and the analysis workers are updated separately; don't touch them unless asked.

## 1. Find the version

```bash
gh release view -R domino14/macondo --json tagName,assets,body \
  -q '.tagName, (.assets[].name), .body'          # the latest; add a tag after "view" for another
git fetch origin && git show origin/master:liwords-ui/analysis-board.json
gh pr list --search "Pin the Analysis Board in:title"
```

- Use the version the user names, or else the latest release (previews, such as `v1.1.0-rc.1`, are never "latest").
- Stop if master already pins it, or an open PR does.
- The release must have both `analysis-board-<version>.tar.gz` and its `.sha256`. A release appears only once its workflow ends, 15 to 20 minutes after the tag: if the tag is there and the release isn't, look at `gh run list -R domino14/macondo --workflow build-and-upload-binaries.yml`. If the bundle is missing or the workflow failed, tell the user; don't build one by hand.

If several releases have come out since the pinned one, read the notes of each (`gh release view <tag> -R domino14/macondo`). Look for anything liwords must have first: a new lexicon, leaves or word map (listed in `wasm-files.json` and uploaded before the pin, as PR #2469 did for OMGNums), a new API call, or a change to the bundle's files that `scripts/fetch-board.mjs` relies on.

## 2. Pin it

Work in a worktree, as other sessions use the main checkout:

```bash
V=v1.0.8   # the version
git worktree add --no-track -b macondo-$V ../liwords-macondo-$V origin/master
cd ../liwords-macondo-$V/liwords-ui
node scripts/pin-board.mjs $V          # checks the bundle against the release's .sha256
```

Neither script needs `npm ci`. Then unpack it as CI does, into a scratch folder, and look at it:

```bash
OUT=$(mktemp -d)
node scripts/fetch-board.mjs --into "$OUT"
cat "$OUT/analysis-board/$V/VERSION"   # the version
ls -l "$OUT/analysis-board/$V/"*.wasm  # gui.wasm (about 35 MB) and macondo-zig.wasm (about 9 MB)
```

Stop if either `.wasm` is missing or the version is wrong. The script also prints how many lexica and word maps the board gets; a drop from the last pin's PR needs explaining.

## 3. Open the PR

`git diff` should show only `analysis-board.json` (version, url, sha256). Stage that file by name, commit, push, and open a PR to master titled `Pin the Analysis Board to Macondo <version>`. In the body:

- the pin, and the start of its sha256
- what the release changes **on the board**, from its notes; leave out what is only for the desktop app
- what was checked, and whether it was tried in a browser
- what to try on the site after the deploy

PR #2473 is an example. Then wait for CI (`gh pr checks <N> --watch`). `build_fe` is the job that fetches and unpacks the pinned bundle.

## 4. Merge, only when told

Merging deploys to production. Report the PR and CI, ask whether to merge, and wait for an explicit yes given then: "deploy the new Macondo" asks for the PR, not the merge. Don't put `[skip ci]` in the merge's subject, or nothing is deployed.

## 5. Check the site

Follow the merge commit's "Build and Deploy" run on master to the end of `deploy_fe`. Its last step checks the board; the same check by hand, from a checkout that has the pin:

```bash
node liwords-ui/scripts/fetch-board.mjs --check
```

Don't judge by a page's status alone: woogles.io answers a missing file with its own page and HTTP 200, so `/analysis-board/<version>/web.html` looks as if it's there before the deploy.

`deploy_fe` steps aside if master's `liwords-ui` has changed since; the newer commit's run then deploys the pin. If the check fails, give the user its output.

Once it's live, tell the user what to try: the Macondo button in a finished game's analyzer, and one thing that is new in the release. Then remove the worktree (`git worktree remove ../liwords-macondo-$V`).

## Going back

Pin the version before (`node scripts/pin-board.mjs <older version>`) in a PR of its own, merged the same way. Versions have folders of their own, so boards already open keep working.
