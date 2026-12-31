import React from "react";
import { App } from "antd";
import { fireEvent, render, screen } from "@testing-library/react";
import { OBSPanel } from "./OBSPanel";

const pick = (label: string) => {
  fireEvent.mouseDown(screen.getAllByRole("combobox")[0]);
  fireEvent.click(screen.getByTitle(label));
};

const open = (props: React.ComponentProps<typeof OBSPanel>) => {
  render(
    <App>
      <OBSPanel {...props} />
    </App>,
  );
  fireEvent.click(screen.getByText("OBS Builder"));
};

const url = () => new URL(screen.getByText(/^https?:\/\//).textContent ?? "");

it.each([
  [{ gameID: "abc" }, "game/abc"],
  [{ broadcastSlug: "albany", slotName: "main" }, "slot/albany/main"],
  [{ username: "cesar", streamSlotName: "stream1" }, "user/cesar/stream1"],
])("points the live analysis at %j", (props, source) => {
  open(props);
  pick("Live Analysis (Macondo)");
  expect(url().pathname).toBe("/analysis-board/obs.html");
  expect(url().searchParams.get("source")).toBe(source);
  // Defaults are the page's own, left out.
  expect([...url().searchParams.keys()].sort()).toEqual(["bg", "source"]);
});

it("points the win % at the same page", () => {
  open({ gameID: "abc" });
  pick("Live Win % (Macondo)");
  expect(url().pathname).toBe("/analysis-board/obs.html");
  expect(url().searchParams.get("view")).toBe("live_win_pct");
  expect(url().searchParams.get("source")).toBe("game/abc");
  expect([...url().searchParams.keys()].sort()).toEqual([
    "bg",
    "source",
    "view",
  ]);
});

it("still points a field at the API", () => {
  open({ gameID: "abc" });
  expect(url().pathname).toBe("/api/annotations/obs/game/abc/score");
});
