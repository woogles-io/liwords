import React, { useEffect, useMemo, useRef } from "react";
import BoardSpace from "./board_space";
import { hookLines, useLabHooks } from "./lab_hooks";
import { PlacementArrow } from "../utils/cwgame/tile_placement";
import { BonusType } from "../constants/board_layout";
import { useDrop, XYCoord } from "react-dnd";
import { TILE_TYPE } from "./tile";

type Props = {
  gridDim: number;
  // whether the board is for equations (OMGNums)
  equations?: boolean;
  handleTileDrop?: (
    row: number,
    col: number,
    rackIndex: number | undefined,
    tileIndex: number | undefined,
  ) => void;
  gridLayout: Array<string>;
  placementArrow: PlacementArrow;
  squareClicked: (row: number, col: number) => void;
};
const calculatePosition = (
  position: XYCoord,
  boardElement: HTMLElement,
  gridSize: number,
) => {
  const boardTop = boardElement.getBoundingClientRect().top;
  const boardLeft = boardElement.getBoundingClientRect().left;
  const tileSize = boardElement.clientHeight / gridSize;
  return {
    col: Math.floor((position.x - boardLeft) / tileSize),
    row: Math.floor((position.y - boardTop) / tileSize),
  };
};

const BoardSpaces = React.memo((props: Props) => {
  const {
    gridDim,
    gridLayout,
    equations,
    placementArrow,
    squareClicked,
    handleTileDrop,
  } = props;

  const boardRef = useRef(null);

  const [, drop] = useDrop({
    accept: TILE_TYPE,
    drop: (item: { rackIndex: string; tileIndex: string }, monitor) => {
      // A square under the pointer has already taken the tile.
      if (monitor.didDrop()) return;
      const clientOffset = monitor.getClientOffset();
      const boardElement = document.getElementById("board");
      if (clientOffset && handleTileDrop && boardElement) {
        let { row, col } = calculatePosition(
          clientOffset,
          boardElement,
          gridDim,
        );
        // Upside down, the square on screen is the one diagonally opposite.
        if (boardElement.closest(".board-flipped")) {
          row = gridDim - 1 - row;
          col = gridDim - 1 - col;
        }
        handleTileDrop(
          row,
          col,
          parseInt(item.rackIndex, 10),
          parseInt(item.tileIndex, 10),
        );
      }
    },
    collect: (monitor) => ({
      isOver: !!monitor.isOver(),
      canDrop: !!monitor.canDrop(),
    }),
  });

  // Always apply drop zone, multi-backend will handle device detection
  useEffect(() => {
    drop(boardRef);
  }, [drop]);
  // y row, x col
  const midway = Math.trunc(gridDim / 2);

  // The analyzer lab's hooks, listed in full on a square's hover.
  const hooks = useLabHooks();
  const spaces = useMemo(() => {
    const spaces = [];
    for (let y = 0; y < gridDim; y += 1) {
      for (let x = 0; x < gridDim; x += 1) {
        const sq = gridLayout[y][x];
        const startingSquare = x === midway && y === midway;
        const showArrow =
          placementArrow.show &&
          placementArrow.row === y &&
          placementArrow.col === x;
        const hookSquare =
          hooks?.dim === gridDim ? hooks.squares[y * gridDim + x] : undefined;
        spaces.push(
          <BoardSpace
            equations={equations}
            bonusType={sq as BonusType}
            key={`sq_${x}_${y}`}
            arrow={showArrow}
            arrowHoriz={placementArrow.horizontal}
            startingSquare={startingSquare}
            hookLines={hookSquare && hookLines(hookSquare)}
            clicked={() => squareClicked(y, x)}
            handleTileDrop={(rackIndex, tileIndex) => {
              if (handleTileDrop) {
                handleTileDrop(y, x, rackIndex, tileIndex);
              }
            }}
          />,
        );
      }
    }
    return spaces;
  }, [
    midway,
    gridDim,
    gridLayout,
    equations,
    placementArrow,
    squareClicked,
    handleTileDrop,
    hooks,
  ]);

  return (
    <div className="board-spaces" ref={boardRef} id="board-spaces">
      {spaces}
    </div>
  );
});

export default BoardSpaces;
