import { useQuery } from "@connectrpc/connect-query";
import { keepPreviousData } from "@tanstack/react-query";
import { Window } from "../../gen/api/proto/stats_service/stats_service_pb";
import { getPlayerSummary } from "../../gen/api/proto/stats_service/stats_service-StatsService_connectquery";

export type Rating = {
  r: number;
  rd: number;
  v: number;
  ts: number;
};

export type ProfileRatings = { [variant: string]: Rating };

// Stats change by a game at a time, and the server limits how often they can
// be asked for: keep what was fetched, and don't ask again after a refusal.
export const statsQueryOptions = {
  staleTime: 5 * 60 * 1000,
  retry: false,
  refetchOnWindowFocus: false,
} as const;

export const usePlayerSummary = (
  username: string | undefined,
  window: Window,
) =>
  useQuery(
    getPlayerSummary,
    { username, window },
    {
      ...statsQueryOptions,
      enabled: !!username,
      // The last numbers stay up while the other window loads, but not on
      // another player's profile.
      placeholderData: (prev, query) =>
        (query?.queryKey[1].input as { username?: string } | undefined)
          ?.username === username
          ? keepPreviousData(prev)
          : undefined,
    },
  );
