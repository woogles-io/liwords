import { defaultLetterDistribution } from "../lobby/sought_game_interactions";

// The wasm's name for a game's rules, and the key its lexicon and leave are
// loaded under (loader.ts), for a game in lexicon under variant.
export const wasmRulesFor = (lexicon: string, variant?: string) => {
  const letterDistribution = defaultLetterDistribution(lexicon);
  let loadableKey = lexicon;
  let rules = "CrosswordGame";
  if (variant === "wordsmog" || variant === "wordsmog_super") {
    rules = "WordSmog";
    loadableKey += ".WordSmog";
  }
  if (variant === "classic_super" || variant === "wordsmog_super") {
    // only english, catalan, and german supported.
    rules += "Super";
    loadableKey = `super-${loadableKey}`;
  }
  if (letterDistribution !== "english") {
    rules += `/${letterDistribution}`;
  }
  return { loadableKey, rules };
};
