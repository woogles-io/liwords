import { create } from "@bufbuild/protobuf";
import { EventGameSchema } from "../gen/api/proto/irl_event_service/irl_event_service_pb";
import {
  eventDates,
  findAnnotation,
  groupVersions,
  matchEffect,
} from "./events";

const game = (
  gameUuid: string,
  player1Name: string,
  player2Name: string,
  round: number,
  inBroadcast = false,
) =>
  create(EventGameSchema, {
    gameUuid,
    player1Name,
    player2Name,
    round,
    inBroadcast,
    division: "A",
  });

const ids = (games: Parameters<typeof groupVersions>[0]) =>
  groupVersions(games).map((vs) => vs.map((g) => g.gameUuid));

it("groups annotations of one game, the broadcast's first", () => {
  expect(
    ids([
      game("a", "José Díaz", "Bo Li", 1),
      game("b", "Li, Bo", "Jose Diaz", 1, true),
      game("c", "José Díaz", "Bo Li", 2),
    ]),
  ).toEqual([["b", "a"], ["c"]]);
});

it("leaves games without a round apart", () => {
  expect(ids([game("a", "X", "Y", 0), game("b", "X", "Y", 0)])).toEqual([
    ["a"],
    ["b"],
  ]);
});

it("finds the annotation of a tournament's game", () => {
  const find = (
    games: Parameters<typeof findAnnotation>[0],
    round: number,
    metOnce = true,
  ) => findAnnotation(games, ["Bo Li", "Jose Diaz"], round, metOnce)?.gameUuid;
  const games = [
    game("a", "José Díaz", "Bo Li", 1),
    game("b", "Li, Bo", "Jose Diaz", 1, true),
    game("c", "Bo Li", "Al Ng", 2),
  ];
  expect(find(games, 1)).toBe("b"); // the broadcast's
  expect(find(games, 2)).toBeUndefined();
  const noRound = [game("d", "Bo Li", "José Díaz", 0)];
  expect(find(noRound, 3)).toBe("d");
  expect(find(noRound, 3, false)).toBeUndefined();
});

it("shows one date for a one-day event", () => {
  expect(eventDates({ startDate: "2026-10-16", endDate: "2026-10-16" })).toBe(
    "Oct 16, 2026",
  );
  expect(eventDates({ startDate: "2026-10-16", endDate: "2026-10-18" })).toBe(
    "Oct 16, 2026 – Oct 18, 2026",
  );
});

it("says what matching an event does", () => {
  const bethel = { source: "woogles_tournament", eventSlug: "" };
  expect(matchEffect("xt_tourney", bethel)).toMatch(/only adds a link/);
  expect(matchEffect("", bethel)).toMatch(/will come from that listing/);
  expect(
    matchEffect("", { source: "wespa", eventSlug: "bethel-2025-09" }),
  ).toMatch(/merged into it/);
});
