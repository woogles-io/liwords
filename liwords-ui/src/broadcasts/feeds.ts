import type { ChallengeRule } from "../gen/api/proto/vendored/macondo/macondo_pb";
import type {
  Broadcast,
  BroadcastFeed,
} from "../gen/api/proto/broadcast_service/broadcast_service_pb";
import { challengeRuleNames } from "../constants/challenge_rules";

// The format of the feed of a tournament that is run on Woogles.
export const WOOGLES_TOURNAMENT = "woogles_tournament";

export const isTournamentFeed = (f?: BroadcastFeed) =>
  f?.settings?.urlFormat === WOOGLES_TOURNAMENT;

// What a feed is called where it has to be told from its broadcast's others: ""
// if there are none.
export const feedLabel = (feeds: BroadcastFeed[], id: number) =>
  feeds.length > 1
    ? (feeds.find((f) => f.id === id)?.settings?.label ?? "")
    : "";

// "CSW24, 5 Points"
export const gameSettings = (s: { lexicon: string; challengeRule: number }) =>
  [s.lexicon, challengeRuleNames[s.challengeRule as ChallengeRule]]
    .filter(Boolean)
    .join(", ");

// Every lexicon a listed broadcast uses.
export const lexiconsOf = (b: Pick<Broadcast, "lexicon" | "lexicons">) =>
  b.lexicons.length > 0 ? b.lexicons : [b.lexicon].filter(Boolean);

// A name for a feed after its divisions: "Division A", "Divisions A, B and C".
// "" if it has none, such as when it hasn't been fetched.
export const suggestedLabel = (divisions: string[]) => {
  const names = divisions.filter(Boolean);
  if (names.length < 2) return names.map((d) => `Division ${d}`).join("");
  const last = names[names.length - 1];
  return `Divisions ${names.slice(0, -1).join(", ")} and ${last}`.slice(0, 100);
};
