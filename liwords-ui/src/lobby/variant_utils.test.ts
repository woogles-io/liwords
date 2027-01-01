import { lexiconForVariant, matchVariantAndLexicon } from "./variant_utils";

it("gives OMGNums its own lexicon, and the other variants theirs back", () => {
  expect(lexiconForVariant("omgnums", "NWL23", "NWL23")).toBe("OMGNums");
  expect(lexiconForVariant("classic", "OMGNums", "NWL23")).toBe("NWL23");
  expect(lexiconForVariant("wordsmog", "FRA24", "NWL23")).toBe("FRA24");
});

it("makes a form's variant and lexicon go together", () => {
  const match = (variant: string, lexicon: string, fixed: boolean) =>
    Object.values(matchVariantAndLexicon(variant, lexicon, fixed, "CSW24"));
  // the lexicon is the club's
  expect(match("omgnums", "NWL23", true)).toEqual(["classic", "NWL23"]);
  expect(match("wordsmog", "NWL23", true)).toEqual(["wordsmog", "NWL23"]);
  expect(match("classic", "OMGNums", true)).toEqual(["omgnums", "OMGNums"]);
  // the lexicon is the player's
  expect(match("classic", "OMGNums", false)).toEqual(["classic", "CSW24"]);
  expect(match("omgnums", "NWL23", false)).toEqual(["omgnums", "OMGNums"]);
  expect(match("classic", "FRA24", false)).toEqual(["classic", "FRA24"]);
});
