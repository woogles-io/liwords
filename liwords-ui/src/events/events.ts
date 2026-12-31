import { dayjs } from "../utils/datetime";
import type { EventGame } from "../gen/api/proto/irl_event_service/irl_event_service_pb";

// An event that a game, collection or broadcast can be put in.
export type PickedEvent = { uuid: string; slug: string; name: string };

// Where in an event a game was played.
export type GamePlace = {
  event: PickedEvent;
  division: string;
  round: number; // 0 if unknown
};

const sourceNames: { [source: string]: string } = {
  xt_tourney: "cross-tables",
  xt_upcoming: "cross-tables calendar",
  wespa: "WESPA",
  woogles_tournament: "Woogles tournament",
};

// Which source of an event owns its details: the highest. As sourceRank in
// pkg/irlevents.
const sourceRanks: { [source: string]: number } = {
  woogles_tournament: 1,
  xt_upcoming: 2,
  wespa: 3,
  xt_tourney: 3,
};

// What matching an event to a listing does, to say before it is done.
export const matchEffect = (
  primarySource: string,
  listing: { source: string; eventSlug: string },
) => {
  if (listing.eventSlug)
    return "That listing has an event on Woogles already, so this one will be merged into it. This can't be undone.";
  const rank = (s: string) => sourceRanks[s] ?? 0;
  return rank(listing.source) > rank(primarySource)
    ? "Its name, dates and location will come from that listing, and can't be edited here afterwards."
    : `This only adds a link to it. The name and location still come from ${sourceName(primarySource)}. This can't be undone.`;
};

export const sourceName = (source: string) =>
  source ? (sourceNames[source] ?? source) : "Added by hand";

// The page of an event at its source: another site, or a tournament here.
export const sourceHref = (url: string) =>
  url.startsWith("https://") || url.startsWith("http://") ? url : undefined;

export const eventDates = (e: { startDate: string; endDate: string }) => {
  const fmt = (d: string) => dayjs(d).format("MMM D, YYYY");
  return e.startDate === e.endDate
    ? fmt(e.startDate)
    : `${fmt(e.startDate)} – ${fmt(e.endDate)}`;
};

// The event last used, offered again so that uploading a whole tournament
// doesn't mean finding it each time.
const lastPlaceKey = "lastIRLEvent";

export const rememberPlace = (p: GamePlace) =>
  localStorage.setItem(lastPlaceKey, JSON.stringify(p));

export const lastPlace = (): GamePlace | undefined => {
  try {
    const p = JSON.parse(localStorage.getItem(lastPlaceKey) ?? "null");
    return p?.event?.uuid ? p : undefined;
  } catch {
    return undefined;
  }
};

const playerKey = (name: string) =>
  name
    .normalize("NFD")
    .replace(/\p{M}/gu, "")
    .toLowerCase()
    .split(/[^\p{L}\p{N}]+/u)
    .filter(Boolean)
    .sort()
    .join(" ");

// The annotation of a game between two players of a tournament, the one its
// broadcast shows if there are several. An annotation whose round isn't known
// counts only if they met once.
export const findAnnotation = (
  games: EventGame[],
  players: [string, string],
  round: number, // from 1
  metOnce: boolean,
): EventGame | undefined => {
  const pairKey = (names: string[]) => names.map(playerKey).sort().join("|");
  const found = games.filter(
    (g) =>
      (g.round ? g.round === round : metOnce) &&
      pairKey([g.player1Name, g.player2Name]) === pairKey(players),
  );
  return found.find((g) => g.inBroadcast) ?? found[0];
};

// Groups the annotations of the same real game: the same division, round and
// two players, whoever is said to go first. The one shown in the broadcast
// comes first. Without a round, two players may have met twice, so those games
// are left apart.
export const groupVersions = (games: EventGame[]): EventGame[][] => {
  const groups = new Map<string, EventGame[]>();
  games.forEach((g) => {
    const players = [g.player1Name, g.player2Name].map(playerKey).sort();
    const key = g.round
      ? JSON.stringify([g.division.toLowerCase(), g.round, ...players])
      : g.gameUuid;
    groups.set(key, [...(groups.get(key) ?? []), g]);
  });
  return [...groups.values()].map((versions) =>
    versions.sort((a, b) => Number(b.inBroadcast) - Number(a.inBroadcast)),
  );
};
