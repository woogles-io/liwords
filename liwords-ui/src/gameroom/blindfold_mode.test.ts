import { create } from "@bufbuild/protobuf";
import React from "react";
import { afterEach, expect, it, vi } from "vitest";
import {
  Alphabet,
  OMGNumsAlphabet,
  StandardEnglishAlphabet,
} from "../constants/alphabets";
import {
  GameEvent_Type,
  GameEventSchema,
} from "../gen/api/proto/vendored/macondo/macondo_pb";
import * as blindfold from "../utils/cwgame/blindfold";
import { handleBlindfoldKeydown } from "./blindfold_mode";

afterEach(() => {
  vi.restoreAllMocks();
});

// What is said of the last play when "C" is entered.
const saidOf = (
  alphabet: Alphabet,
  play: { position: string; playedTiles: string; wordsFormed: string[] },
) => {
  const say = vi.spyOn(blindfold, "say").mockImplementation(() => {});
  handleBlindfoldKeydown(
    {} as React.KeyboardEvent,
    {
      key: "Enter",
      blindfoldCommand: "C",
      setBlindfoldCommand: () => {},
      setCurrentMode: () => {},
      blindfoldUseNPA: false,
      nicknameFromEvt: () => "them",
      username: "me",
      alphabet,
      turns: [
        create(GameEventSchema, {
          type: GameEvent_Type.TILE_PLACEMENT_MOVE,
          score: 12,
          ...play,
        }),
      ],
    } as unknown as Parameters<typeof handleBlindfoldKeydown>[1],
  );
  return say.mock.calls[0];
};

it("says an equation's tiles, blanks and played-through ones included", () => {
  expect(
    saidOf(OMGNumsAlphabet, {
      position: "8D",
      playedTiles: "1.?5=[16]",
      wordsFormed: ["1+?5=[16]"],
    })[1],
  ).toBe("1. plus. blank, 5. equals. 16.  12");
});

it("still says a word as before", () => {
  expect(
    saidOf(StandardEnglishAlphabet, {
      position: "8D",
      playedTiles: "C.t",
      wordsFormed: ["CAT"],
    })[1],
  ).toBe("C, A, blank, T,  12");
});
