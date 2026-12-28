import { create } from "@bufbuild/protobuf";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import {
  TournamentGameResult,
  TournamentPersonSchema,
} from "../gen/api/proto/ipc/tournament_pb";
import { ScoreEditPopover } from "./score_edit_popover";

const { client } = vi.hoisted(() => ({
  client: { setPairing: vi.fn() },
}));
vi.mock("../utils/hooks/connect", () => ({
  useClient: () => client,
  flashError: vi.fn(),
  flashWarnings: vi.fn(),
}));

it("records a forfeit for both players at once", async () => {
  client.setPairing.mockResolvedValue({ warnings: [] });
  render(
    <ScoreEditPopover
      tournamentID="t"
      division="A"
      round={2}
      players={["c:Carol", "d:Dave"].map((id) =>
        create(TournamentPersonSchema, { id }),
      )}
    >
      <span>edit</span>
    </ScoreEditPopover>,
  );
  await userEvent.click(screen.getByText("edit"));
  await userEvent.click(await screen.findByText("Dave forfeits"));
  expect(client.setPairing).toHaveBeenCalledExactlyOnceWith({
    id: "t",
    division: "A",
    pairings: [
      {
        playerOneId: "d:Dave",
        playerTwoId: "d:Dave",
        round: 2,
        selfPlayResult: TournamentGameResult.FORFEIT_LOSS,
      },
      {
        playerOneId: "c:Carol",
        playerTwoId: "c:Carol",
        round: 2,
        selfPlayResult: TournamentGameResult.FORFEIT_WIN,
      },
    ],
  });
});
