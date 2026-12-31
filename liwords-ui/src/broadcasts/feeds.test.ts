import { suggestedLabel } from "./feeds";

it("names a feed after its divisions", () => {
  expect(suggestedLabel(["A"])).toBe("Division A");
  expect(suggestedLabel(["A", "B"])).toBe("Divisions A and B");
  expect(suggestedLabel(["A", "B", "C"])).toBe("Divisions A, B and C");
  expect(suggestedLabel([""])).toBe("");
  expect(suggestedLabel([])).toBe("");
});
