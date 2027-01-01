/**
 * @fileoverview A mapping between lexicon codes and user-visible lexicon names.
 */

// The rating pool each lexicon family is rated in, by the prefix every
// edition's code starts with. A copy of RatingPools in pkg/entity/ratings.go,
// which a Go test compares with this one: keep the two the same. Saved
// ratings (profiles.ratings) are keyed by these pool names.
const ratingPools: Array<[string, string]> = [
  ["NWL", "NWL18"],
  ["CSW", "CSW19"],
  ["NSWL", "NSWL20"],
  ["ECWL", "ECWL"],
  ["NSF", "NSF21"],
  ["RD", "RD28"],
  ["FRA", "FRA20"],
  ["DISC", "DISC"],
  ["OSPS", "OSPS"],
  ["FILE", "FILE"],
  ["SLV", "SLV"],
  ["OMGNums", "OMGNums"],
];

// lexiconRatingPool is the rating pool a lexicon's games are rated in. A
// lexicon that matches no family is its own pool.
export const lexiconRatingPool = (code: string) =>
  ratingPools.find(([prefix]) => code.startsWith(prefix))?.[1] ?? code;

// profile rating name is the name that shows up in your profile ratings.
const InternalRatingNameToProfileRatingName: {
  [code: string]: string;
} = {
  // Internal rating names are old versions of the lexica. Not ideal,
  // but we can redo this later, maybe.
  NWL18: "NWL",
  NSWL20: "NSWL",
  CSW19: "CSW",
  ECWL: "CEL",
  RD28: "Deutsch",
  NSF21: "Norsk",
  FRA20: "Français",
  DISC: "Català",
  OSPS: "Polski",
  FILE: "Español",
  SLV: "Slovenščina",
};

export const lexiconCodeToProfileRatingName = (code: string) => {
  const internalRatingName = lexiconRatingPool(code);
  return (
    InternalRatingNameToProfileRatingName[internalRatingName] ??
    internalRatingName
  );
};

type Lexicon = {
  code: string;
  shortDescription: string;
  matchName: string; // the name that shows up in a match/seek/watch
  longDescription?: string;
  flagCode?: string;
};

// What an OMGNums game names as its lexicon. It has no word list: its plays are
// equations.
export const OMGNUMS_LEXICON = "OMGNums";

export const AllLexica: { [code: string]: Lexicon } = {
  NWL23: {
    code: "NWL23",
    shortDescription: "NWL 23 (North American English)",
    matchName: "NWL23",
    longDescription:
      "NASPA Word List, 2023 Edition (NWL23), © 2023 North American Word Game Players Association. All rights reserved.",
    // us canada
    // flag: 'https://woogles-flags.s3.us-east-2.amazonaws.com/us.png',
  },
  NSWL23: {
    code: "NSWL23",
    shortDescription: "NSWL 23 (NASPA School Word List)",
    matchName: "NSWL23",
    longDescription:
      "NASPA School Word List 2023 Edition (NSWL23), © 2023 North American Word Game Players Association. All rights reserved.",
  },
  CSW24: {
    code: "CSW24",
    shortDescription: "CSW 24 (World English)",
    matchName: "CSW24",
    longDescription:
      "Published under license with Collins, an imprint of HarperCollins Publishers Limited",
  },
  ECWL: {
    code: "ECWL",
    shortDescription: "CEL (Common English Lexicon)",
    matchName: "CEL",
    longDescription:
      "Common English Lexicon, Copyright (c) 2021-2022 Fj00. Used with permission",
  },
  RD29: {
    code: "RD29",
    shortDescription: "Deutsch (German)",
    matchName: "Deutsch",
    longDescription:
      "The “Scrabble®-Turnierliste” used as the German Lexicon is subject to copyright and related rights of Scrabble® Deutschland e.V. With the friendly assistance of Gero Illings SuperDic.",
    flagCode: "de",
  },
  NSF26: {
    code: "NSF26",
    shortDescription: "Norsk (Norwegian)",
    matchName: "Norsk",
    longDescription:
      "The NSF word list is provided by the language committee of the Norwegian Scrabble Player Association. Used with permission.",
    flagCode: "no",
  },
  FRA24: {
    code: "FRA24",
    shortDescription: "Français (French)",
    matchName: "Français",
    flagCode: "fr",
  },
  FILE2017: {
    code: "FILE2017",
    shortDescription: "Español (Spanish)",
    matchName: "Español",
    longDescription:
      "Copyright 2017 Federación Internacional de Léxico en Español",
    flagCode: "es",
  },
  OSPS52: {
    code: "OSPS52",
    shortDescription: "Polski (Polish)",
    matchName: "Polski",
    longDescription:
      "Copyright 2026 Polska Federacja Scrabble. Used with permission.",
    flagCode: "pl",
  },
  CSW24X: {
    code: "CSW24X",
    shortDescription: "CSW24X (School Expurgated)",
    matchName: "CSW24X",
  },
  DISC2: {
    code: "DISC2",
    shortDescription: "Català (Catalan)",
    matchName: "Català",
    longDescription:
      "«Diccionari Informatitzat de l'Scrabble en Català» (DISC) is GPLv3-licensed. Copyright 2012 - 2022 Joan Montané.",
  },
  SLV26: {
    code: "SLV26",
    shortDescription: "Slovenščina (Slovene)",
    matchName: "Slovenščina",
    longDescription:
      "Inštitut za slovenski jezik Frana Ramovša, ZRC SAZU (fran.si)",
    flagCode: "si",
  },
  [OMGNUMS_LEXICON]: {
    code: OMGNUMS_LEXICON,
    shortDescription: "Equations",
    matchName: "OMGNums",
    longDescription:
      "This game is dedicated to the memory of Amnuay Ploysangngam, a true giant of our community.",
  },
};
