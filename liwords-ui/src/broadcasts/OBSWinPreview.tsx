import React from "react";
import { FONT_FAMILY_MAP } from "./OBSFieldPreview";

/** The page's own colors for the players, the first to play first. */
export const WIN_COLORS = ["#2f74d0", "#e8812a"];

const SAMPLE = [
  { name: "Alice Smith", pct: 64 },
  { name: "Bob Jones", pct: 36 },
];

/** Sample of the win bar, laid out as Macondo's page lays it out. */
export const WinBar: React.FC<{ vertical: boolean; colors: string[] }> = ({
  vertical,
  colors,
}) => {
  const side = (i: number) => {
    const name = <span style={{ fontSize: "0.75em" }}>{SAMPLE[i].name}</span>;
    const pct = (
      <span style={{ opacity: i === 0 ? 1 : 0.6 }}>{SAMPLE[i].pct}%</span>
    );
    return (
      <div
        style={{
          display: "flex",
          flexDirection: vertical ? "column" : "row",
          alignItems: vertical ? "center" : "baseline",
          gap: vertical ? 0 : "0.5em",
          lineHeight: vertical ? 1.15 : undefined,
        }}
      >
        {i === 0 ? name : pct}
        {i === 0 ? pct : name}
      </div>
    );
  };
  const at = `${SAMPLE[0].pct}%`;
  const bar = (
    <div
      style={{
        borderRadius: "0.3em",
        background: `linear-gradient(${vertical ? "to bottom" : "to right"}, ${colors[0]} ${at}, ${colors[1]} ${at})`,
        ...(vertical
          ? { width: "2em", height: 160, margin: "0.3em 0" }
          : { height: "0.9em", marginTop: "0.2em" }),
      }}
    />
  );
  return vertical ? (
    <div
      style={{ display: "flex", flexDirection: "column", alignItems: "center" }}
    >
      {side(0)}
      {bar}
      {side(1)}
    </div>
  ) : (
    <div>
      <div style={{ display: "flex", justifyContent: "space-between" }}>
        {side(0)}
        {side(1)}
      </div>
      {bar}
    </div>
  );
};

type Props = {
  transparent?: boolean;
  bg?: string;
  color?: string;
  size?: number;
  font?: string;
  bold?: boolean;
  padding?: number;
  vertical?: boolean;
  colors?: string[];
};

export const OBSWinPreview: React.FC<Props> = ({
  transparent = true,
  bg = "#ffffff",
  color = "#000000",
  size = 24,
  font = "mono",
  bold = true,
  padding = 8,
  vertical = true,
  colors = WIN_COLORS,
}) => (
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
    <WinBar vertical={vertical} colors={colors} />
  </div>
);
