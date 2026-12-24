import React from "react";
import {
  Window,
  type PoolSummary,
} from "../../gen/api/proto/stats_service/stats_service_pb";

type Props = { pools: PoolSummary[] | undefined; statsWindow: Window };

// The window is of each rating's games, so the totals can be of many more
// than 100: say so.
const totalsOf = (w: Window, ratings: number) => {
  if (w === Window.ALL_TIME) {
    return "All rated games";
  }
  const games = `Last ${w === Window.LAST_500 ? 500 : 100} games`;
  return ratings > 1 ? `${games} of each rating below, added up` : games;
};

// The profile header's totals, over the games the page's stats are of.
export const AggregateStatsCard = React.memo(
  ({ pools, statsWindow }: Props) => {
    if (!pools?.length) {
      return null;
    }
    const total = (of: (p: PoolSummary) => number) =>
      pools.reduce((sum, p) => sum + of(p), 0).toLocaleString();
    const items: Array<[string, string, string]> = [
      ["games", total((p) => p.record?.games ?? 0), "games played"],
      ["win", total((p) => p.record?.wins ?? 0), "games won"],
      ["score", total((p) => p.points), "points scored"],
      ["bingos", total((p) => p.bingos), "bingos played"],
      ["phonies", total((p) => p.phoniesPlayed), "phonies played"],
      ["challenges", total((p) => p.challengesWon), "challenges won"],
    ];
    return (
      <div className="aggregate-stats">
        {items.map(([name, value, label]) => (
          <div className={`aggregate-item ${name}`} key={name}>
            <h4>{value}</h4>
            <p>{label}</p>
          </div>
        ))}
        <p className="aggregate-note">{totalsOf(statsWindow, pools.length)}</p>
      </div>
    );
  },
);
