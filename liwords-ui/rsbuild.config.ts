import { pluginEslint } from "@rsbuild/plugin-eslint";
import { pluginReact } from "@rsbuild/plugin-react";
import { pluginSass } from "@rsbuild/plugin-sass";
import { pluginSvgr } from "@rsbuild/plugin-svgr";

// The Analysis Board (public/analysis-board, Macondo's web build) needs
// cross-origin isolation for its engine's threads: these headers, on its
// pages alone (they would break other pages' embeds).
const isolate = (
  req: { url?: string },
  res: { setHeader: (k: string, v: string) => void },
  next: () => void,
) => {
  if (req.url?.startsWith("/analysis-board/")) {
    res.setHeader("Cross-Origin-Opener-Policy", "same-origin");
    res.setHeader("Cross-Origin-Embedder-Policy", "require-corp");
  }
  next();
};

// The API: a local liwords, or another (LIWORDS_API_PROXY, e.g.
// https://woogles.io, to look at its games without running the backend).
const api = process.env.LIWORDS_API_PROXY
  ? { target: process.env.LIWORDS_API_PROXY, changeOrigin: true }
  : "http://localhost:8001";

export default {
  plugins: [
    pluginEslint({ eslintPluginOptions: { configType: "flat" } }),
    pluginReact(),
    pluginSass(),
    pluginSvgr(),
  ],
  dev: { client: { overlay: false } },
  // rsbuild 2's dev server binds localhost only by default; expose it on all
  // interfaces so the docker-compose proxy (frontend service) can reach it.
  server: {
    host: "0.0.0.0",
    // Before the built-in middlewares (which serve public/), dev and preview.
    setup: ({
      server,
    }: {
      server: { middlewares: { use: (fn: typeof isolate) => void } };
    }) => {
      server.middlewares.use(isolate);
    },
    proxy: {
      "/api": api,
      "/gameimg": "http://localhost:8001",
      "/debug": "http://localhost:8001",
      "/integrations": "http://localhost:8001",
      "/embed": "http://localhost:8001",
      "/ws": { target: "http://localhost:8087", ws: true },
    },
  },
  html: {
    template: "./index.html",
  },
  source: {
    entry: {
      index: "./src/index.tsx",
      //   embed: "./src/embed/embed-entry.tsx",
    },
  },
};
