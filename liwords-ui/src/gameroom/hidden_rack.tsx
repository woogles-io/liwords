import React from "react";

type Props = {
  count: number;
};

// HiddenRack is a rack a spectator may not see (a correspondence game's): as
// many tiles as it holds, face down.
export const HiddenRack = (props: Props) => (
  <div className="rack-container hidden-rack-container">
    <div
      className="rack hidden-rack"
      aria-label={`${props.count} hidden ${props.count === 1 ? "tile" : "tiles"}`}
    >
      {Array.from({ length: props.count }, (_, i) => (
        <div key={i} className="tile hidden-tile" />
      ))}
    </div>
  </div>
);
