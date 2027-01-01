import {
  EphemeralTile,
  Direction,
  Blank,
  EmptySpace,
  isBlank,
  MachineLetter,
} from "./common";
import { contiguousTilesFromTileSet } from "./scoring";
import { Board } from "./board";
import {
  GameEvent,
  GameEvent_Direction,
  GameEvent_Type,
} from "../../gen/api/proto/vendored/macondo/macondo_pb";
import {
  ClientGameplayEvent_EventType,
  ClientGameplayEventSchema,
  PlayerInfo,
} from "../../gen/api/proto/ipc/omgwords_pb";
import {
  Alphabet,
  isUndecided,
  machineLetterToRune,
  runesToMachineWord,
} from "../../constants/alphabets";
import { create } from "@bufbuild/protobuf";

export const ThroughTileMarker = ".";
// convert a set of ephemeral tiles to a protobuf game event.
export const tilesetToMoveEvent = (
  tiles: Set<EphemeralTile>,
  board: Board,
  gameID: string,
  alphabet: Alphabet,
) => {
  const ret = contiguousTilesFromTileSet(tiles, board);
  if (ret === null) {
    // the play is not rules-valid. Deal with it in the caller.
    return null;
  }

  const [wordTiles, wordDir] = ret;
  const letArr = new Array<MachineLetter>();
  let wordPos = "";
  let undesignatedBlank = false;
  wordTiles.forEach((t) => {
    letArr.push(t.fresh ? t.letter : 0);
    if (t.fresh && isUndecided(t.letter, alphabet)) {
      undesignatedBlank = true;
    }
  });
  if (undesignatedBlank) {
    // Play has an undesignated blank. Not valid.
    console.log("Undesignated blank");
    return null;
  }
  const row = String(wordTiles[0].row + 1);
  const col = String.fromCharCode(wordTiles[0].col + "A".charCodeAt(0));

  if (wordDir === Direction.Horizontal) {
    wordPos = row + col;
  } else {
    wordPos = col + row;
  }

  const evt = create(ClientGameplayEventSchema, {
    positionCoords: wordPos,
    machineLetters: Uint8Array.from(letArr),
    type: ClientGameplayEvent_EventType.TILE_PLACEMENT,
    gameId: gameID,
  });

  return evt;
};

// A tile play as the confirm before playing it shows it: its position, then
// its word with the letters already on the board in parentheses, as in
// "A1 OX(Y)P(HEN)B(UT)AZ(ON)E". Null when the tiles placed make no play.
export const tilesetToMoveDisplay = (
  tiles: Set<EphemeralTile>,
  board: Board,
  alphabet: Alphabet,
): string | null => {
  const ret = contiguousTilesFromTileSet(tiles, board);
  if (ret === null) {
    return null;
  }
  const [wordTiles, wordDir] = ret;
  if (wordTiles.some((t) => t.fresh && isUndecided(t.letter, alphabet))) {
    return null;
  }
  const row = String(wordTiles[0].row + 1);
  const col = String.fromCharCode(wordTiles[0].col + "A".charCodeAt(0));
  let word = "";
  let openParen = false;
  for (const t of wordTiles) {
    if (!t.fresh && !openParen) {
      word += "(";
      openParen = true;
    } else if (t.fresh && openParen) {
      word += ")";
      openParen = false;
    }
    word += machineLetterToRune(t.letter, alphabet, false, true);
  }
  if (openParen) {
    word += ")";
  }
  return `${wordDir === Direction.Horizontal ? row + col : col + row} ${word}`;
};

export const exchangeMoveEvent = (
  rack: Array<MachineLetter>,
  gameID: string,
  alphabet: Alphabet,
) => {
  const evt = create(ClientGameplayEventSchema, {
    machineLetters: Uint8Array.from(rack),
    type: ClientGameplayEvent_EventType.EXCHANGE,
    gameId: gameID,
  });

  return evt;
};

export const passMoveEvent = (gameID: string) => {
  const evt = create(ClientGameplayEventSchema, {
    type: ClientGameplayEvent_EventType.PASS,
    gameId: gameID,
  });
  return evt;
};

export const resignMoveEvent = (gameID: string) => {
  const evt = create(ClientGameplayEventSchema, {
    type: ClientGameplayEvent_EventType.RESIGN,
    gameId: gameID,
  });
  return evt;
};

export const challengeMoveEvent = (
  gameID: string,
  challengedWordIndices?: number[],
) => {
  const evt = create(ClientGameplayEventSchema, {
    type: ClientGameplayEvent_EventType.CHALLENGE_PLAY,
    gameId: gameID,
    challengedWordIndices: challengedWordIndices ?? [],
  });
  return evt;
};

export const tilePlacementEventDisplay = (
  evt: GameEvent,
  board: Board,
  alphabet: Alphabet,
) => {
  // modify a tile placement move for display purposes.
  const row = evt.row;
  const col = evt.column;
  const ri = evt.direction === GameEvent_Direction.HORIZONTAL ? 0 : 1;
  const ci = 1 - ri;

  let m = "";
  let openParen = false;
  const mls = runesToMachineWord(evt.playedTiles, alphabet);
  for (let i = 0, r = row, c = col; i < mls.length; i += 1, r += ri, c += ci) {
    const t = mls[i];
    if (t === 0) {
      if (!openParen) {
        m += "(";
        openParen = true;
      }
      m += machineLetterToRune(
        board.letterAt(r, c) ?? 0,
        alphabet,
        false,
        true,
      );
    } else {
      if (openParen) {
        m += ")";
        openParen = false;
      }
      m += machineLetterToRune(t, alphabet, false, true);
    }
  }
  if (openParen) {
    m += ")";
  }
  return m;
};

// nicknameFromEvt gets the nickname of the user who performed an
// event.
export const nicknameFromEvt = (
  evt: GameEvent,
  players: Array<PlayerInfo>,
): string => {
  return players[evt.playerIndex]?.nickname;
};

export const computeLeaveWithGaps = (tilesPlayed: string, rack: string) => {
  // tilesPlayed is either from evt.getPlayedTiles(), which is like "TRUNCa.E",
  // or from evt.getExchanged(), which is like "AE?".
  // rack is a pre-sorted rack; spaces will be returned where gaps should be.

  const leave: Array<string | null> = Array.from(rack);
  for (const letter of tilesPlayed) {
    if (letter !== ThroughTileMarker) {
      const t = isBlank(letter) ? Blank : letter;
      const usedTileIndex = leave.lastIndexOf(t);
      if (usedTileIndex >= 0) {
        // make it a non-string to disqualify multiple matches in this loop.
        leave[usedTileIndex] = null;
      }
    }
  }
  for (let i = 0; i < leave.length; ++i) {
    if (leave[i] === null) {
      // this is intentionally done in a separate pass.
      leave[i] = EmptySpace;
    }
  }
  return leave.join("");
};

export const computeLeave = (tilesPlayed: string, rack: string): string => {
  const lwg = computeLeaveWithGaps(tilesPlayed, rack);
  return Array.from(lwg.replaceAll(" ", "")).sort().join("");
};

// The tiles a player kept after their most recent turn in `turns`, or "" if
// they have not moved yet.
export const retainedLeave = (
  turns: Array<GameEvent>,
  playerIndex: number,
): string => {
  let phonyReturned = false;
  for (let i = turns.length - 1; i >= 0; i--) {
    const evt = turns[i];
    if (evt.playerIndex !== playerIndex) continue;
    switch (evt.type) {
      case GameEvent_Type.PHONY_TILES_RETURNED:
        phonyReturned = true;
        break;
      case GameEvent_Type.TILE_PLACEMENT_MOVE:
        return phonyReturned
          ? computeLeave("", evt.rack)
          : computeLeave(evt.playedTiles, evt.rack);
      case GameEvent_Type.EXCHANGE:
        return computeLeave(evt.exchanged, evt.rack);
      case GameEvent_Type.PASS:
      case GameEvent_Type.UNSUCCESSFUL_CHALLENGE_TURN_LOSS:
        return computeLeave("", evt.rack);
    }
  }
  return "";
};
