import { readFileSync } from "fs";
import { resolve } from "path";
import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";
import {
  PlayerStandingSchema,
  RoundControlSchema,
  RoundStandingsSchema,
  TournamentGameResult,
  TournamentPersonSchema,
} from "../gen/api/proto/ipc/tournament_pb";
import { Division, SinglePairing } from "../store/reducers/tournament_reducer";
import { tableNumbers } from "./tables";

// A player's pairing in a round that only has to have its results in, or not.
const entered = (id: string, result: TournamentGameResult): SinglePairing => ({
  players: [id, id].map((x) => create(TournamentPersonSchema, { id: x })),
  outcomes: [result, result],
  readyStates: [],
  games: [],
});

// Five players, seeded a to e. standings gives, by round, the order after it;
// the rounds through complete have every result in.
const SEEDS = ["a", "b", "c", "d", "e"];
const division = (
  standings: Record<number, Array<string>>,
  lags: Array<number>,
  complete: number,
): Division => ({
  tournamentID: "t",
  divisionID: "d",
  players: SEEDS.map((p) => create(TournamentPersonSchema, { id: p })),
  standingsMap: Object.fromEntries(
    Object.entries(standings).map(([round, order]) => [
      round,
      create(RoundStandingsSchema, {
        standings: order.map((playerId) =>
          create(PlayerStandingSchema, { playerId }),
        ),
      }),
    ]),
  ),
  pairings: lags.map((_, round) => ({
    roundPairings: SEEDS.map((p) =>
      entered(
        p,
        round <= complete
          ? TournamentGameResult.BYE
          : TournamentGameResult.NO_RESULT,
      ),
    ),
  })),
  divisionControls: undefined,
  roundControls: lags.map((pairingLag) =>
    create(RoundControlSchema, { pairingLag }),
  ),
  currentRound: 2,
  playerIndexMap: Object.fromEntries(SEEDS.map((p, idx) => [p, idx])),
  numRounds: lags.length,
});

const pair = (p: string, q: string): SinglePairing => ({
  players: [p, q].map((id) => create(TournamentPersonSchema, { id })),
  outcomes:
    p === q
      ? [TournamentGameResult.BYE, TournamentGameResult.BYE]
      : [TournamentGameResult.NO_RESULT, TournamentGameResult.NO_RESULT],
  readyStates: [],
  games: [],
});

// Each pairing that has a table as "table:p-q", or null if none is numbered.
const seating = (
  d: Division,
  round: number,
  pairings: Array<SinglePairing>,
) => {
  const tables = tableNumbers(d, round, pairings);
  return tables
    ? [...tables]
        .sort((a, b) => a[1] - b[1])
        .map(([p, n]) => `${n}:${p.players.map((x) => x.id).join("-")}`)
    : null;
};

// The cases are also those of the server, which numbers the tables of a
// broadcast (pkg/broadcasts/woogles_tournament.go).
const cases = JSON.parse(
  readFileSync(
    resolve(__dirname, "../../../pkg/broadcasts/testdata/table_numbers.json"),
    "utf8",
  ),
) as Array<{
  name: string;
  standings: Array<string>;
  lags: Array<number>;
  complete: number;
  round: number;
  pairings: Array<string>;
  want: Array<string> | null;
}>;

describe("table numbers", () => {
  it.each(cases)("$name", (c) => {
    const d = division(
      Object.fromEntries(c.standings.map((s, round) => [round, s.split("")])),
      c.lags,
      c.complete,
    );
    const pairings = c.pairings.map((p) => pair(p[0], p[2]));
    expect(seating(d, c.round, pairings)).toEqual(c.want);
  });
});
