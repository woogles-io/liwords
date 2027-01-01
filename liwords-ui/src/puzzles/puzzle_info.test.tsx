import { MantineProvider } from "@mantine/core";
import { render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { PuzzleStatus } from "../gen/api/proto/puzzle_service/puzzle_service_pb";
import { PuzzleInfo } from "./puzzle_info";
import { puzzleTagLabels } from "./puzzle_tags";

vi.mock("../shared/usernameWithContext", () => ({
  UsernameWithContext: ({ username }: { username: string }) => username,
}));
vi.mock("./hints", () => ({ Hints: () => null }));
vi.mock("./puzzle_share", () => ({ PuzzleShareButton: () => null }));

const show = (props: Partial<React.ComponentProps<typeof PuzzleInfo>>) =>
  render(
    <MantineProvider>
      <PuzzleInfo
        solved={PuzzleStatus.CORRECT}
        lexicon="CSW24"
        variantName="classic"
        player1={{ nickname: "a" }}
        player2={{ nickname: "b" }}
        challengeRule={undefined}
        attempts={1}
        dateSolved={new Date(2026, 11, 31)}
        loadNewPuzzle={() => {}}
        showSolution={() => {}}
        categoryTags={["EQUITY"]}
        descriptiveTags={["BINGO", "POWER_TILE"]}
        {...props}
      />
    </MantineProvider>,
  );

it("names the kinds of bingo, and leaves out tags that say little", () => {
  expect(puzzleTagLabels(["CEL_ONLY", "BINGO", "POINTS"])).toEqual([
    "Bingo",
    "Top-scoring play",
    "Common words",
  ]);
  expect(puzzleTagLabels(["BINGO", "ONLY_BINGO", "BLANK_BINGO"])).toEqual([
    "Only bingo",
    "Bingo with a blank",
  ]);
  expect(puzzleTagLabels(["NON_BINGO", "CEL_PLUS_TWOS", "NEW_TAG"])).toEqual(
    [],
  );
});

it("shows the tags of a finished puzzle, and no retry notice", () => {
  show({});
  expect(screen.getByText("Equity puzzle")).toBeInTheDocument();
  expect(screen.getByText("Bingo")).toBeInTheDocument();
  expect(screen.getByText("Power tile")).toBeInTheDocument();
  expect(screen.queryByText(/Try again/)).toBeNull();
});

it("hides them while the puzzle is being solved or retried", () => {
  const { unmount } = show({
    solved: PuzzleStatus.UNANSWERED,
    dateSolved: undefined,
  });
  expect(screen.getByText("Equity puzzle")).toBeInTheDocument();
  expect(screen.queryByText("Bingo")).toBeNull();
  unmount();
  show({ retryMode: true, retryCompleted: false });
  expect(screen.getByText(/You already solved this puzzle/)).toBeVisible();
  expect(screen.queryByText("Bingo")).toBeNull();
});
