import React from "react";
import { lexiconCodeToProfileRatingName } from "../../shared/lexica";
import { VariantIcon } from "../../shared/variant_icons";

const timeControls: { [tc: string]: string } = {
  ultrablitz: "Ultra-Blitz!",
  blitz: "Blitz",
  rapid: "Rapid",
  regular: "Regular",
  corres: "Correspondence",
};

// A rating key, such as "CSW19.classic.rapid", in words.
const poolText = (pool: string) => {
  const [lexicon, variant, timeControl] = pool.split(".");
  const tc = variant === "puzzle" ? "Puzzle" : timeControls[timeControl];
  return `${lexiconCodeToProfileRatingName(lexicon)} (${tc ?? timeControl})`;
};

export const PoolName = ({ pool }: { pool: string }) => (
  <>
    <VariantIcon vcode={pool.split(".")[1]} /> {poolText(pool)}
  </>
);
