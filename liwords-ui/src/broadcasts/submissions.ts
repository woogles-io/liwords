import type { BroadcastRoundGame } from "../gen/api/proto/broadcast_service/broadcast_service_pb";

// Where in a broadcast a table is. feed is its feed's label, if there are several.
export const tablePlace = (
  t: {
    division: string;
    round: number;
    tableNumber: number;
  },
  feed = "",
) =>
  `${feed ? `${feed}, ` : ""}${t.division ? `Division ${t.division}, ` : ""}Round ${t.round}, Table ${t.tableNumber}`;

// Who played at a table, and the result if the feed has it.
export const tableResult = (
  t: Pick<
    BroadcastRoundGame,
    | "player1Name"
    | "player2Name"
    | "player1Score"
    | "player2Score"
    | "scoresFinalized"
  >,
) =>
  t.scoresFinalized
    ? `${t.player1Name} ${t.player1Score}–${t.player2Score} ${t.player2Name}`
    : `${t.player1Name} vs. ${t.player2Name}`;
