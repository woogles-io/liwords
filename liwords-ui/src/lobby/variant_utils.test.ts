import { lexiconForVariant } from "./variant_utils";

it("gives OMGNums its own lexicon, and the other variants theirs back", () => {
  expect(lexiconForVariant("omgnums", "NWL23", "NWL23")).toBe("OMGNums");
  expect(lexiconForVariant("classic", "OMGNums", "NWL23")).toBe("NWL23");
  expect(lexiconForVariant("wordsmog", "FRA24", "NWL23")).toBe("FRA24");
});
