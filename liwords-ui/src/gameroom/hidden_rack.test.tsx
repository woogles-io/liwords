import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { HiddenRack } from "./hidden_rack";

describe("HiddenRack", () => {
  it("shows as many tiles as the rack holds, with nothing on them", () => {
    const { container } = render(<HiddenRack count={5} />);
    const tiles = container.querySelectorAll(".tile.hidden-tile");
    expect(tiles).toHaveLength(5);
    tiles.forEach((t) => expect(t.textContent).toBe(""));
    expect(screen.getByLabelText("5 hidden tiles")).toBeTruthy();
  });
});
