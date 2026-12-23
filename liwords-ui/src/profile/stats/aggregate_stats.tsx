import React from "react";
import { type PoolSummary } from "../../gen/api/proto/stats_service/stats_service_pb";

type Props = { pools: PoolSummary[] | undefined };

// The profile header's totals, over the games the page's stats are of.
export const AggregateStatsCard = React.memo(({ pools }: Props) => {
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
    </div>
  );
});
