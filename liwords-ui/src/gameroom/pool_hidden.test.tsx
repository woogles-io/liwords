import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import Pool from "./pool";
import { PoolFormatType } from "../constants/pool_formats";
import { StandardEnglishAlphabet } from "../constants/alphabets";

// A full English pool: 100 tiles unseen.
const fullPool = () => {
  const pool: { [ml: number]: number } = {};
  StandardEnglishAlphabet.letters.forEach((l, idx) => {
    pool[idx] = l.count;
  });
  return pool;
};

const renderPool = (hiddenRackTotal?: number) =>
  render(
    <Pool
      tilesHidden
      hiddenRackTotal={hiddenRackTotal}
      pool={fullPool()}
      poolFormat={PoolFormatType.Alphabet}
      setPoolFormat={() => {}}
      currentRack={[]}
      alphabet={StandardEnglishAlphabet}
    />,
  );

describe("Pool with the racks hidden", () => {
  it("counts the bag when the server says how many tiles the racks hold", () => {
    renderPool(13);
    expect(screen.getByText("87 tiles in bag")).toBeTruthy();
  });

  it("counts every unseen tile when it doesn't", () => {
    renderPool(undefined);
    expect(screen.getByText("100 tiles unseen")).toBeTruthy();
  });
});
