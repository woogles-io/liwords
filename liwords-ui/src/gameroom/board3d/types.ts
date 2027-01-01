// A tile as drawn. Whether it's a blank can't be told from its face: a blank
// played as an OMGNums 5 shows a 5, which has no lowercase.
export type Tile3D = {
  face: string;
  score: number;
  isBlank: boolean; // a blank played as this face
};

export type Board3DData = {
  // 2D grid of tiles, null where a square is empty.
  boardArray: (Tile3D | null)[][];
  // Bonus square layout — one string per row, each char is a bonus code.
  // Codes: '=' triple word, '-' double word, '"' triple letter, "'" double letter,
  //        '~' quad word, '^' quad letter, '*' starting square, ' ' no bonus.
  gridLayout: string[];
  boardDimension: number;
  // Current player's rack
  rack: Tile3D[];
  // Unseen tiles (bag + opponent rack)
  remainingTiles: { tile: Tile3D; count: number }[];
  player0Name: string;
  player1Name: string;
  player0Score: number;
  player1Score: number;
  // 0 = player0's turn, 1 = player1's turn
  playerOnTurn: number;
  // Human-readable description of the last move
  lastPlay: string;
  tileColor: string;
  boardColor: string;
};
