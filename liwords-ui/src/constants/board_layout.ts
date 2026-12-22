export enum BonusType {
  DoubleWord = "-",
  TripleWord = "=",
  QuadrupleWord = "~",
  DoubleLetter = "'",
  TripleLetter = '"',
  QuadrupleLetter = "^",
  StartingSquare = "*",
  NoBonus = " ",
}

// XXX: This should come from the backend.
export const CrosswordGameGridLayout = [
  "=  '   =   '  =",
  ' -   "   "   - ',
  "  -   ' '   -  ",
  "'  -   '   -  '",
  "    -     -    ",
  ' "   "   "   " ',
  "  '   ' '   '  ",
  "=  '   -   '  =",
  "  '   ' '   '  ",
  ' "   "   "   " ',
  "    -     -    ",
  "'  -   '   -  '",
  "  -   ' '   -  ",
  ' -   "   "   - ',
  "=  '   =   '  =",
];

// OMGNums' board: the standard one, with triple letters in place of four
// double words and on the centre square.
export const OMGNumsGridLayout = [
  "=  '   =   '  =",
  ' -   "   "   - ',
  "  -   ' '   -  ",
  "'  -   '   -  '",
  '    "     "    ',
  ' "   "   "   " ',
  "  '   ' '   '  ",
  "=  '   \"   '  =",
  "  '   ' '   '  ",
  ' "   "   "   " ',
  '    "     "    ',
  "'  -   '   -  '",
  "  -   ' '   -  ",
  ' -   "   "   - ',
  "=  '   =   '  =",
];

export const WorldWildlifeFundGridLayout = [
  `   =  " "  =   `,
  `  '  -   -  '  `,
  ` '  '     '  ' `,
  `=  "   -   "  =`,
  `  '   ' '   '  `,
  ` -   "   "   - `,
  `"   '     '   "`,
  `   -       -   `,
  `"   '     '   "`,
  ` -   "   "   - `,
  `  '   ' '   '  `,
  `=  "   -   "  =`,
  ` '  '     '  ' `,
  `  '  -   -  '  `,
  `   =  " "  =   `,
];

export const SuperCrosswordGameGridLayout = [
  `~  '   =  '  =   '  ~`,
  ` -  "   -   -   "  - `,
  `  -  ^   - -   ^  -  `,
  `'  =  '   =   '  =  '`,
  ` "  -   "   "   -  " `,
  `  ^  -   ' '   -  ^  `,
  `   '  -   '   -  '   `,
  `=      -     -      =`,
  ` -  "   "   "   "  - `,
  `  -  '   ' '   '  -  `,
  `'  =  '   -   '  =  '`,
  `  -  '   ' '   '  -  `,
  ` -  "   "   "   "  - `,
  `=      -     -      =`,
  `   '  -   '   -  '   `,
  `  ^  -   ' '   -  ^  `,
  ` "  -   "   "   -  " `,
  `'  =  '   =   '  =  '`,
  `  -  ^   - -   ^  -  `,
  ` -  "   -   -   "  - `,
  `~  '   =  '  =   '  ~`,
];

// The squares of a board by the name the server gives it.
export const gridLayoutFromName = (name: string): Array<string> => {
  switch (name) {
    case "SuperCrosswordGame":
      return SuperCrosswordGameGridLayout;
    case "OMGNums":
      return OMGNumsGridLayout;
    default:
      return CrosswordGameGridLayout;
  }
};
