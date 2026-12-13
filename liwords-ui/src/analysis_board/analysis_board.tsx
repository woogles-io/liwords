// The Analysis Board: Macondo (the engine and its app, as WebAssembly)
// analyzing a finished or annotated game in the browser. It is its own
// page, /analysis-board/web.html, outside this app: it needs the
// cross-origin isolation headers (for SharedArrayBuffer, the engine's
// threads) that would break embeds elsewhere on the site, so it is reached
// by a full page load, never by the router. Its analysis stays in the
// browser; nothing it does changes the game.
import { useEffect } from "react";
import { useParams, useSearchParams } from "react-router";

/** The Analysis Board's page, with no game: its search for games. */
export const BOARD_PATH = "/analysis-board/web.html";

/** The Analysis Board's address for a game, at a turn (the number of
 * events shown) if given. */
export function analysisBoardURL(gameID: string, turn?: number): string {
  const q = new URLSearchParams({ game: `woog:${gameID}` });
  if (turn !== undefined && Number.isFinite(turn)) q.set("turn", String(turn));
  return `${BOARD_PATH}?${q.toString()}`;
}

/** Opens a game in the Analysis Board, in a new tab: the game room (and
 * its chat) stays open. */
export function openAnalysisBoard(gameID: string, turn?: number) {
  window.open(analysisBoardURL(gameID, turn), "_blank", "noopener");
}

/** /analysis/:gameID: the friendly address, sent on to the board's page. */
export function AnalysisBoardRedirect() {
  const { gameID } = useParams();
  const [search] = useSearchParams();
  useEffect(() => {
    if (!gameID) return;
    const turn = search.get("turn");
    window.location.replace(
      analysisBoardURL(gameID, turn ? Number(turn) : undefined),
    );
  }, [gameID, search]);
  return <div style={{ padding: 24 }}>Opening the Analysis Board…</div>;
}
