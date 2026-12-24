import React from "react";
import { type Totals } from "../../gen/api/proto/stats_service/stats_service_pb";

type Props = { totals: Totals | undefined };

// The profile header's totals: all time, whatever games the cards below are of.
export const AggregateStatsCard = React.memo(({ totals }: Props) => {
  if (!totals?.games) {
    return null;
  }
  const items: Array<[string, number | bigint, string]> = [
    ["games", totals.games, "games played"],
    ["win", totals.wins, "games won"],
    ["score", totals.points, "points scored"],
    ["bingos", totals.bingos, "bingos played"],
    ["phonies", totals.phoniesPlayed, "phonies played"],
    ["challenges", totals.challengesWon, "challenges won"],
  ];
  return (
    <div className="aggregate-stats">
      {items.map(([name, value, label]) => (
        <div className={`aggregate-item ${name}`} key={name}>
          <h4>{value.toLocaleString()}</h4>
          <p>{label}</p>
        </div>
      ))}
      <p className="aggregate-note">All rated games</p>
    </div>
  );
});
