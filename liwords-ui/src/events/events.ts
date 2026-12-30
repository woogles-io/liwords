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
