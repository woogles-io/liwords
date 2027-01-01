import React from "react";
import { create } from "@bufbuild/protobuf";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it } from "vitest";
import {
  PlyStatsSchema,
  SimmedPlayInfoSchema,
} from "../gen/api/proto/vendored/macondo/macondo_pb";
import { StandardEnglishAlphabet } from "../constants/alphabets";
import { SimPlaysTable } from "./computer_analysis";

afterEach(cleanup);

const boardCtx = {
  dim: 15,
  boardLetters: new Array(225).fill(0),
  alphabet: StandardEnglishAlphabet,
};

// A pass (no board needed) whose rollouts partly reached searched endgames.
const play = create(SimmedPlayInfoSchema, {
  moveDescription: "(Pass)",
  leave: "AEINRST",
  winProb: 0.25,
  equity: -3,
  iterations: 1090,
  endgameRollouts: 1012,
  endgameWinProb: 0.259,
  rolloutMs: 817.5,
  isPlayedMove: true,
  plyStats: [
    create(PlyStatsSchema, { ply: 1, scoreMean: 38.2, rollouts: 1090 }),
    create(PlyStatsSchema, { ply: 2, scoreMean: 12, rollouts: 78 }),
  ],
});

it("shows the sim's totals and a play's endgame result and time", () => {
  render(
    <SimPlaysTable
      plays={[play]}
      boardCtx={boardCtx}
      onClickPlay={() => {}}
      simRollouts={10944}
      simMs={8851}
      simThreads={16}
      simEndgamePlies={2}
    />,
  );
  // The totals at the bottom, not the played move's count in the header.
  expect(
    screen.getByText(/10,944 rollouts in all, 8\.9 s on 16 threads\./),
  ).toBeTruthy();
  expect(
    screen.getByText(/had their endgame solved \(2-ply search/),
  ).toBeTruthy();
  expect(screen.queryByText(/1,090 iters/)).toBeNull();

  fireEvent.click(screen.getByTitle("Show ply details"));
  expect(screen.getByText(/1,090 rollouts, 750 µs each/)).toBeTruthy();
  expect(screen.getByText(/The bag emptied in 1,012 of these/)).toBeTruthy();
  expect(screen.getByText(/won 25\.9%/)).toBeTruthy();
  // Each ply's rollouts, as fewer than all reached the second.
  expect(screen.getByText("Reached")).toBeTruthy();
  expect(screen.getByText("all")).toBeTruthy();
  expect(screen.getByText("78")).toBeTruthy();
});

it("shows older results as before", () => {
  const old = create(SimmedPlayInfoSchema, {
    moveDescription: "(Pass)",
    winProb: 0.5,
    iterations: 400,
    isPlayedMove: true,
    plyStats: [create(PlyStatsSchema, { ply: 1, scoreMean: 30 })],
  });
  render(
    <SimPlaysTable
      plays={[old]}
      boardCtx={boardCtx}
      onClickPlay={() => {}}
      simRollouts={0}
      simMs={0}
      simThreads={0}
      simEndgamePlies={0}
    />,
  );
  expect(screen.getByText(/400 iters/)).toBeTruthy();
  expect(screen.queryByText(/in all/)).toBeNull();
  fireEvent.click(screen.getByTitle("Show ply details"));
  expect(screen.queryByText(/bag emptied/)).toBeNull();
  expect(screen.queryByText("Reached")).toBeNull();
});
