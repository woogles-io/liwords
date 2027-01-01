import {
  type GameRef,
  type Record,
} from "../../gen/api/proto/stats_service/stats_service_pb";

export const percent = (share: number) => `${Math.round(share * 100)}%`;

export const signed = (n: number, digits = 0) => {
  const text = n.toFixed(digits);
  // "-0" is no loss.
  if (Number(text) === 0) return (0).toFixed(digits);
  return n > 0 ? `+${text}` : text;
};

// A draw is half a win.
export const winRate = (r: Record | undefined) =>
  r?.games ? (r.wins + r.draws / 2) / r.games : undefined;

export const winPercent = (r: Record | undefined) => {
  const rate = winRate(r);
  return rate === undefined ? "–" : percent(rate);
};

// 12–5, or 12–5–1 with draws.
export const recordText = (r: Record | undefined) =>
  r
    ? [r.wins, r.losses, ...(r.draws ? [r.draws] : [])]
        .map((n) => n.toLocaleString())
        .join("–")
    : "–";

// Scores can be negative, and then the dash needs room.
export const scoreText = (g: Pick<GameRef, "score" | "opponentScore">) =>
  g.score < 0 || g.opponentScore < 0
    ? `${g.score} – ${g.opponentScore}`
    : `${g.score}–${g.opponentScore}`;
