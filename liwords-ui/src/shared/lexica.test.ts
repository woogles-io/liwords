import { describe, expect, it } from "vitest";
import { lexiconCodeToProfileRatingName, lexiconRatingPool } from "./lexica";
import { ratingKey } from "../store/constants";

describe("lexiconRatingPool", () => {
  it("puts every edition of a family in one pool", () => {
    expect(lexiconRatingPool("NWL23")).toBe("NWL18");
    expect(lexiconRatingPool("CSW24X")).toBe("CSW19");
    expect(lexiconRatingPool("NSWL23")).toBe("NSWL20");
    expect(lexiconRatingPool("RD29")).toBe("RD28");
    expect(lexiconRatingPool("NSF26")).toBe("NSF21");
    expect(lexiconRatingPool("FRA24")).toBe("FRA20");
    expect(lexiconRatingPool("OSPS52")).toBe("OSPS");
    expect(lexiconRatingPool("DISC2")).toBe("DISC");
    expect(lexiconRatingPool("FILE2017")).toBe("FILE");
    expect(lexiconRatingPool("SLV26")).toBe("SLV");
    expect(lexiconRatingPool("ECWL")).toBe("ECWL");
  });

  it("leaves a lexicon of no family as its own pool", () => {
    expect(lexiconRatingPool("OSPD6")).toBe("OSPD6");
  });
});

describe("ratingKey", () => {
  it("names the pool the backend saves the rating under", () => {
    // 25 minutes, regular; correspondence by game mode.
    expect(ratingKey(1500, 0, 1, "classic", "RD29")).toBe(
      "RD28.classic.regular",
    );
    expect(ratingKey(1500, 0, 1, "classic", "NSWL23")).toBe(
      "NSWL20.classic.regular",
    );
    expect(ratingKey(86400, 0, 0, "classic", "OSPS52", 1)).toBe(
      "OSPS.classic.corres",
    );
  });
});

describe("lexiconCodeToProfileRatingName", () => {
  it("shows the family's name", () => {
    expect(lexiconCodeToProfileRatingName("NSWL23")).toBe("NSWL");
    expect(lexiconCodeToProfileRatingName("RD29")).toBe("Deutsch");
  });
});
