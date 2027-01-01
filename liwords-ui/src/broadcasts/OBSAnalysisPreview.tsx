import React from "react";
import { FONT_FAMILY_MAP } from "./OBSFieldPreview";
import { WinBar } from "./OBSWinPreview";

/**
 * Sample of the live analysis source (Macondo's /analysis-board/obs.html),
 * laid out as that page lays it out. Sample data: the real page runs an
 * engine, which a preview shouldn't.
 */
const SAMPLE = [
  ["8D", "WINDY", "32", "52.0", "-16.7"],
  ["8H", "WINDY", "32", "49.7", "-22.1"],
  ["8G", "WYND", "22", "48.8", "-24.5"],
  ["8G", "WYNN", "20", "48.7", "-25.0"],
  ["8F", "WYND", "22", "48.6", "-25.1"],
];

type Props = {
  transparent?: boolean;
  bg?: string;
  color?: string;
  size?: number;
  font?: string;
  bold?: boolean;
  padding?: number;
  rows?: number;
  showRack?: boolean;
  /** Mark the move made, as the source does once it has been. */
  played?: boolean;
  /** The players' colors, to have the win bar over the plays. */
  winColors?: string[];
};

export const OBSAnalysisPreview: React.FC<Props> = ({
  transparent = true,
  bg = "#ffffff",
  color = "#000000",
  size = 24,
  font = "mono",
  bold = true,
  padding = 8,
  rows = 5,
  showRack = true,
  played = false,
  winColors,
}) => {
  const small: React.CSSProperties = { fontSize: "0.75em", opacity: 0.75 };
  const right: React.CSSProperties = {
    textAlign: "right",
    paddingLeft: "0.6em",
  };
  return (
    <div
      style={{
        background: transparent
          ? "repeating-conic-gradient(#e0e0e0 0% 25%, #ffffff 0% 50%) 0 0 / 16px 16px"
          : bg,
        color,
        fontFamily: FONT_FAMILY_MAP[font],
        fontSize: size,
        fontWeight: bold ? "bold" : "normal",
        lineHeight: 1.3,
        padding,
        border: "1px solid #ccc",
        borderRadius: 4,
        overflow: "hidden",
        whiteSpace: "nowrap",
      }}
    >
      {winColors && (
        <div style={{ marginBottom: "0.4em" }}>
          <WinBar vertical={false} colors={winColors} />
        </div>
      )}
      <div style={{ display: "flex", justifyContent: "space-between" }}>
        <span>Alice Smith{showRack ? " DINNVWY" : ""}</span>
        <span style={small}>Sim · 20,048 rollouts</span>
      </div>
      <table style={{ width: "100%", borderCollapse: "collapse" }}>
        <thead>
          <tr style={small}>
            <th colSpan={2} />
            {["Score", "Win %", "Equity"].map((h) => (
              <th key={h} style={{ ...right, fontWeight: "inherit" }}>
                {h}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {SAMPLE.slice(0, rows).map(([coords, word, ...values], i) => (
            <tr
              key={`${coords} ${word}`}
              style={
                played && i === 0
                  ? {
                      background:
                        "color-mix(in srgb, currentColor 18%, transparent)",
                    }
                  : undefined
              }
            >
              <td style={{ paddingRight: "0.6em" }}>{coords}</td>
              <td style={{ width: "100%" }}>
                {word}
                {played && i === 0 && <span style={small}> played</span>}
              </td>
              {values.map((v, j) => (
                <td key={j} style={right}>
                  {v}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
};
