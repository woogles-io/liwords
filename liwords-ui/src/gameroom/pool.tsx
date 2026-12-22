import React from "react";
import { Card, Dropdown } from "antd";
import { PoolFormatType, PoolFormats } from "../constants/pool_formats";
import { singularCount } from "../utils/plural";
import { Alphabet, machineLetterToRune } from "../constants/alphabets";
import { Blank, MachineLetter, MachineWord } from "../utils/cwgame/common";
import { useLocalStorageBool } from "../utils/use_local_storage";

type poolType = { [ml: MachineLetter]: number };

function poolMinusRack(pool: poolType, rack: MachineWord) {
  const poolCopy = { ...pool };
  for (let i = 0; i < rack.length; i += 1) {
    poolCopy[rack[i]] -= 1;
  }
  return poolCopy;
}

function renderLetters(
  pool: poolType,
  alphabet: Alphabet,
  possibleLetters: Array<MachineLetter>,
  sectionIndex: number,
  maxConsecutive = 6,
) {
  const output = [];
  for (
    let possibility = 0;
    possibility < possibleLetters.length;
    possibility += 1
  ) {
    const letter = possibleLetters[possibility];
    let letterGroup = "";
    if (pool[letter]) {
      const rune = machineLetterToRune(letter, alphabet, false, true);
      for (let i = 0; i < pool[letter]; i++) {
        if (i % maxConsecutive) {
          letterGroup += rune;
        } else {
          letterGroup += ` ${rune}`;
        }
      }
      output.push(
        <React.Fragment key={`lg-${letter}-${possibility}`}>
          <span className="letter-group" data-multichar={rune.length > 1}>
            {letterGroup.trim()}
          </span>{" "}
        </React.Fragment>,
      );
    }
  }
  return (
    <section className="pool-section" key={sectionIndex}>
      {output}
    </section>
  );
}

function getPoolCount(
  pool: poolType,
  alphabet: Alphabet,
  filterfn: (a: Alphabet) => Array<MachineLetter>,
) {
  const letters = filterfn(alphabet);
  return letters.reduce((acc, cur) => {
    return acc + pool[cur];
  }, 0);
}

type Props = {
  omitCard?: boolean;
  tilesHidden?: boolean;
  // With tiles hidden, how many tiles both racks hold together, when the
  // server says (GameHistoryRefresher.hiddenRackSizes).
  hiddenRackTotal?: number;
  pool: poolType;
  poolFormat: PoolFormatType;
  setPoolFormat: (format: PoolFormatType) => void;
  currentRack: MachineWord;
  alphabet: Alphabet;
};

const Pool = React.memo((props: Props) => {
  const [hidePool] = useLocalStorageBool("hidePool");

  return (
    <React.Fragment>
      <ActualPool {...props} hidePool={hidePool} />
    </React.Fragment>
  );
});

const ActualPool = React.memo((props: Props & { hidePool: boolean }) => {
  const letterOrder = PoolFormats.find(
    (f) => f.poolFormatType === props.poolFormat,
  )?.format(props.alphabet) || [props.alphabet.letters.map((_, idx) => idx)];
  const pool = poolMinusRack(props.pool, props.currentRack);
  const letterSections = letterOrder.map((section, idx) => {
    return renderLetters(pool, props.alphabet, section, idx);
  });
  const poolMenuItems = PoolFormats.map((pf) => ({
    label: pf.displayName,
    key: pf.poolFormatType.toString(),
  }));

  const currentFormatLabel =
    PoolFormats.find((f) => f.poolFormatType === props.poolFormat)
      ?.displayName ?? "Alphabetical";

  const dropDown = !props.hidePool && (
    <Dropdown
      menu={{
        items: poolMenuItems,
        onClick: ({ key }) => {
          localStorage?.setItem("poolFormat", key);
          props.setPoolFormat(
            PoolFormats.find((p) => p.poolFormatType.toString() === key)
              ?.poolFormatType || PoolFormatType.Alphabet,
          );
        },
      }}
      trigger={["click"]}
      placement="bottomRight"
      overlayClassName="format-dropdown"
    >
      <button className="view-mode-btn">
        <span className="view-mode-caret">▾</span> {currentFormatLabel}
      </button>
    </Dropdown>
  );

  const vowels = (a: Alphabet): Array<MachineLetter> => {
    return a.letters.reduce((a, letter, idx) => {
      if (letter.vowel) {
        a.push(idx);
      }
      return a;
    }, new Array<MachineLetter>());
  };

  const consonants = (a: Alphabet): Array<MachineLetter> => {
    return a.letters.reduce((a, letter, idx) => {
      if (!letter.vowel && letter.rune !== Blank) {
        a.push(idx);
      }
      return a;
    }, new Array<MachineLetter>());
  };

  const renderContents = (title?: string) =>
    (!props.hidePool || title) && (
      <div className="pool">
        {title ? <p className="label">{title}</p> : null}
        {!props.hidePool && (
          <React.Fragment>
            <div className="tiles-remaining">{letterSections}</div>
            <div className="vc-distribution">
              <div>
                {singularCount(
                  getPoolCount(pool, props.alphabet, vowels),
                  "vowel",
                  "vowels",
                )}
              </div>
              <div>
                {singularCount(
                  getPoolCount(pool, props.alphabet, consonants),
                  "consonant",
                  "consonants",
                )}
              </div>
            </div>
          </React.Fragment>
        )}
      </div>
    );

  const unseen = getPoolCount(pool, props.alphabet, (a: Alphabet) =>
    a.letters.map((l, idx) => idx),
  );
  // Both racks hold 7 while the bag has tiles. An annotated rack can be
  // shorter; its unknown tiles are in the unseen pool, not the bag.
  const inbag = Math.max(unseen + props.currentRack.length - 14, 0);

  let title: string;
  if (props.tilesHidden) {
    // When tiles are hidden -- a spectator of a censored game (correspondence,
    // league, or a private-analysis tournament; see pkg/bus/event_sanitizer.go)
    // receives blanked racks -- the pool is every unseen tile, both players'
    // racks plus the bag, so it can't be split into "in bag": subtracting one
    // 7-tile rack is meaningless when the viewer holds no rack of their own.
    // Report the unseen total, which matches the tiles listed below -- or,
    // when the server says how many tiles the racks hold, the bag. A player
    // always has their own rack, so this branch never applies to them.
    title =
      props.hiddenRackTotal === undefined
        ? `${singularCount(unseen, "tile", "tiles")} unseen`
        : `${singularCount(Math.max(unseen - props.hiddenRackTotal, 0), "tile", "tiles")} in bag`;
  } else if (inbag === 0) {
    title = `Opponent has ${singularCount(unseen, "tile", "tiles")}`;
  } else {
    title = `${singularCount(inbag, "tile", "tiles")} in bag`;
  }

  if (props.omitCard) {
    return <>{renderContents(title)}</>;
  }
  return (
    <Card className="pool" id="pool" title={title} extra={dropDown}>
      {renderContents()}
    </Card>
  );
});

export default Pool;
