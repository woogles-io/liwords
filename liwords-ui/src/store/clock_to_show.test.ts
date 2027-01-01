import { expect, it } from "vitest";
import { PlayState } from "../gen/api/proto/vendored/macondo/macondo_pb";
import { clockToShow, keepsRunningClock } from "./store";
import { Times } from "./timer_controller";

const live: Times = { p0: 60000, p1: 45000, lastUpdate: 0 };
const examined: Times = { p0: 120000, p1: 90000, lastUpdate: 0 };
const players = ["alice", "bob"];

it("keeps the running clock for a player examining their game in play", () => {
  expect(keepsRunningClock(true, PlayState.PLAYING, players, "bob")).toBe(true);
  expect(
    keepsRunningClock(true, PlayState.WAITING_FOR_FINAL_PASS, players, "alice"),
  ).toBe(true);
});

it("does not keep it for an observer, a finished game or no examining", () => {
  expect(keepsRunningClock(true, PlayState.PLAYING, players, "carol")).toBe(
    false,
  );
  expect(keepsRunningClock(true, PlayState.PLAYING, players, "")).toBe(false);
  expect(keepsRunningClock(true, PlayState.GAME_OVER, players, "bob")).toBe(
    false,
  );
  expect(keepsRunningClock(false, PlayState.PLAYING, players, "bob")).toBe(
    false,
  );
});

it("shows the running clock when it is kept", () => {
  expect(clockToShow(true, true, examined, live)).toBe(live);
});

it("shows each position's clock otherwise while examining", () => {
  expect(clockToShow(true, false, examined, live)).toBe(examined);
});

it("shows the running clock when not examining", () => {
  expect(clockToShow(false, false, examined, live)).toBe(live);
});

it("falls back to the running clock with no examined clock", () => {
  expect(clockToShow(true, false, undefined, live)).toBe(live);
});
