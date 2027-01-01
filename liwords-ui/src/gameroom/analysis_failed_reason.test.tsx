import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { AnalysisFailedReason } from "./analysis_failed_reason";

afterEach(cleanup);

describe("AnalysisFailedReason", () => {
  it("shows what went wrong, and the details folded away", () => {
    const why =
      "Turn 26 (Chris): the game gives Chris the rack CEIT, 4 tiles, but with tiles left in the bag Chris had 7. Edit the game to give Chris's whole rack on this turn, then request the analysis again.";
    const details =
      "turn 26 (CRED2DAN4P1/... CEIT/ 342/480 0 lex CSW24;): PEG solve failed: siuengine: the engine refused: bad-go rack-not-full";
    const { container } = render(
      <AnalysisFailedReason reason={`${why}\n\nDetails: ${details}`} />,
    );
    expect(screen.getByText(why)).toBeTruthy();
    expect(screen.getByText("Details")).toBeTruthy();
    expect(screen.getByText(details)).toBeTruthy();
    expect(container.querySelector("details")?.open).toBe(false);
  });

  it("shows a reason without details whole", () => {
    const reason = "analysis failed on 1 turn(s); the first, turn 25";
    const { container } = render(<AnalysisFailedReason reason={reason} />);
    expect(screen.getByText(reason)).toBeTruthy();
    expect(container.querySelector("details")).toBeNull();
  });
});
