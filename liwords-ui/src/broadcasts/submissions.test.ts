import { tablePlace, tableResult } from "./submissions";

it("says where a table is", () => {
  expect(tablePlace({ division: "A", round: 3, tableNumber: 2 })).toBe(
    "Division A, Round 3, Table 2",
  );
  expect(tablePlace({ division: "", round: 3, tableNumber: 2 })).toBe(
    "Round 3, Table 2",
  );
  expect(tablePlace({ division: "A", round: 3, tableNumber: 2 }, "Two")).toBe(
    "Two, Division A, Round 3, Table 2",
  );
});

it("gives a result only once the feed has it", () => {
  const t = {
    player1Name: "Ash, Alice",
    player2Name: "Bell, Bob",
    player1Score: 400,
    player2Score: 380,
  };
  expect(tableResult({ ...t, scoresFinalized: true })).toBe(
    "Ash, Alice 400–380 Bell, Bob",
  );
  expect(tableResult({ ...t, scoresFinalized: false })).toBe(
    "Ash, Alice vs. Bell, Bob",
  );
});
