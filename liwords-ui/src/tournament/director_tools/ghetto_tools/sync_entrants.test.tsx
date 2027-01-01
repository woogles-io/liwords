import { create, MessageInitShape } from "@bufbuild/protobuf";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { SyncEntrantsResponseSchema } from "../../../gen/api/proto/tournament_service/tournament_service_pb";
import { SyncEntrants } from "./sync_entrants";

const { client } = vi.hoisted(() => ({ client: { syncEntrants: vi.fn() } }));
vi.mock("../../../utils/hooks/connect", () => ({
  useClient: () => client,
  flashError: vi.fn(),
}));

const response = (r: MessageInitShape<typeof SyncEntrantsResponseSchema>) =>
  create(SyncEntrantsResponseSchema, r);

const linked = {
  source: "https://www.cross-tables.com/entrants/10",
  eventName: "Stamford, CT",
  fingerprint: "f1",
};

describe("SyncEntrants", () => {
  beforeEach(() => client.syncEntrants.mockReset());

  it("shows what a sync would do, and applies just that", async () => {
    client.syncEntrants
      .mockResolvedValueOnce(
        response({
          ...linked,
          divisionsDeleted: ["CSW"],
          playersMoved: [
            {
              name: "Bo Day",
              oldDivision: "NWL 1",
              division: "NWL 2",
              oldRating: 1400,
              rating: 1390,
            },
          ],
          playersRemoved: [{ name: "Cy Ng", division: "CSW" }],
        }),
      )
      .mockResolvedValueOnce(response({ ...linked, applied: true }));
    render(<SyncEntrants tournamentID="t1" />);

    expect(await screen.findByText("Delete 1 division")).toBeInTheDocument();
    expect(
      screen.getByText("Bo Day: NWL 1 → NWL 2 (1400 → 1390)"),
    ).toBeInTheDocument();
    expect(screen.getByText("Cy Ng (CSW)")).toBeInTheDocument();
    expect(client.syncEntrants).toHaveBeenCalledTimes(1);

    await userEvent.click(screen.getByText("Apply these changes"));
    expect(client.syncEntrants).toHaveBeenLastCalledWith({
      id: "t1",
      fingerprint: "f1",
    });
    expect(await screen.findByText(/already match/)).toBeInTheDocument();
  });

  it("shows the new changes if they are no longer the ones approved", async () => {
    client.syncEntrants
      .mockResolvedValueOnce(
        response({ ...linked, playersAdded: [{ name: "Ann", division: "A" }] }),
      )
      .mockResolvedValueOnce(
        response({
          ...linked,
          fingerprint: "f2",
          playersAdded: [
            { name: "Ann", division: "A" },
            { name: "Di", division: "A" },
          ],
        }),
      );
    render(<SyncEntrants tournamentID="t1" />);
    await userEvent.click(await screen.findByText("Apply these changes"));
    expect(await screen.findByText("Add 2 players")).toBeInTheDocument();
    expect(screen.getByText("Apply these changes")).toBeInTheDocument();
  });

  it("asks for a list first, and previews again after an edit", async () => {
    const found = response({
      ...linked,
      lists: [
        { url: "nwl", label: "Main Event NWL", selected: true, entrants: 2 },
        { url: "early", label: "Early Bird NWL", entrants: 1 },
      ],
      divisions: [{ key: "nwl#1", label: "Main Event NWL 1", name: "NWL 1" }],
      divisionsCreated: ["NWL 1"],
    });
    client.syncEntrants
      .mockResolvedValueOnce(response({}))
      .mockResolvedValue(found);
    render(<SyncEntrants tournamentID="t1" />);
    await userEvent.type(await screen.findByPlaceholderText(/entrants/), "10");
    await userEvent.click(screen.getByText("Look up"));

    const name = await screen.findByDisplayValue("NWL 1");
    await userEvent.type(name, "a");
    expect(screen.queryByText("Apply these changes")).toBeNull();
    await userEvent.click(screen.getByText("Update the list of changes"));
    expect(client.syncEntrants).toHaveBeenLastCalledWith({
      id: "t1",
      source: "10",
      listUrls: ["nwl"],
      divisionNames: { "nwl#1": "NWL 1a" },
    });
  });

  it("syncs from a CSV file, whose format it shows", async () => {
    const csv = "name,rating,division\nAnn,1500,1\n";
    client.syncEntrants
      .mockResolvedValueOnce(
        response({
          source: "csv",
          lastSynced: { seconds: BigInt(1_800_000_000) },
        }),
      )
      .mockResolvedValueOnce(
        response({
          source: "csv",
          fingerprint: "f1",
          divisions: [{ key: "csv#1", label: "Entrants 1", name: "Open" }],
          playersAdded: [{ name: "Ann", rating: 1500, division: "Open" }],
        }),
      )
      .mockResolvedValueOnce(response({ source: "csv", applied: true }));
    const { container } = render(<SyncEntrants tournamentID="t1" />);
    expect(
      await screen.findByText(/Last synced from a CSV file on/),
    ).toBeInTheDocument();
    expect(screen.getByText(/^name,rating,division/)).toBeInTheDocument();

    const file = new File([csv], "entrants.csv", { type: "text/csv" });
    file.text = async () => csv; // jsdom has none
    await userEvent.upload(
      container.querySelector<HTMLInputElement>("input[type=file]")!,
      file,
    );
    expect(await screen.findByText("Ann (1500) → Open")).toBeInTheDocument();
    expect(client.syncEntrants).toHaveBeenLastCalledWith({ id: "t1", csv });

    await userEvent.click(screen.getByText("Apply these changes"));
    expect(client.syncEntrants).toHaveBeenLastCalledWith({
      id: "t1",
      csv,
      fingerprint: "f1",
    });
    expect(
      await screen.findByText(/Synced from\s+a CSV file/),
    ).toBeInTheDocument();
  });
});
