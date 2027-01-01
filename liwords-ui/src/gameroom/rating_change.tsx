import React, { useState } from "react";
import { Button } from "@mantine/core";
import { useQuery } from "@connectrpc/connect-query";
import { getGameRatingChange } from "../gen/api/proto/stats_service/stats_service-StatsService_connectquery";
import { signed } from "../profile/stats/format";
import { statsQueryOptions } from "../profile/stats/queries";
import { connectErrorMessage } from "../utils/hooks/connect";

// What a finished rated game did to its players' ratings, looked up when
// asked for.
export const RatingChange = React.memo(({ gameID }: { gameID: string }) => {
  const [asked, setAsked] = useState(false);
  const { data, error, isFetching, refetch } = useQuery(
    getGameRatingChange,
    { gameId: gameID },
    // A game that just ended may have none for a moment, so an empty answer
    // isn't kept.
    { ...statsQueryOptions, enabled: asked, gcTime: 0 },
  );
  if (!asked || isFetching) {
    return (
      <div className="rating-change">
        <Button
          variant="default"
          loading={isFetching}
          onClick={() => setAsked(true)}
        >
          Show rating change
        </Button>
      </div>
    );
  }
  if (error || !data?.changes.length) {
    return (
      <div className="rating-change">
        <p>
          {error
            ? connectErrorMessage(error)
            : "No rating change recorded for this game."}
        </p>
        <Button variant="default" onClick={() => refetch()}>
          Try again
        </Button>
      </div>
    );
  }
  return (
    <div className="rating-change">
      {data.changes.map((c) => {
        const before = Math.round(c.before);
        const after = Math.round(c.after);
        return (
          <p key={c.player?.userId}>
            {c.player?.username}{" "}
            {c.fixed ? (
              <>
                <strong>{after}</strong> (fixed rating)
              </>
            ) : (
              <>
                {before} → <strong>{after}</strong> ({signed(after - before)})
              </>
            )}
          </p>
        );
      })}
    </div>
  );
});
