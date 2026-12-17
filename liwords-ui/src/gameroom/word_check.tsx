import React, { useRef, useState } from "react";
import { Button, Input, InputRef, Popover, Typography } from "antd";
import { ConnectError } from "@connectrpc/connect";
import { GameMetadataService } from "../gen/api/proto/game_service/game_service_pb";
import { useClient } from "../utils/hooks/connect";
import { LocalWordCheck } from "./word_check_local";

const { Text } = Typography;

type Checked = {
  id: number;
  word: string;
  valid?: boolean;
  // why the server would not check it
  error?: string;
  // answered by nobody yet
  pending?: boolean;
  // answered by the server, whose answer stands
  settled?: boolean;
};

type Answer = Omit<Checked, "id">;

type WordCheckProps = {
  gameID: string;
  disabled?: boolean;
  // the player's rack, as its tiles show (a blank as ?, or as the letter
  // it shows) in the player's order, to read while the box covers the rack
  rack?: string;
  // the page's own check, answering before the server does
  local?: LocalWordCheck;
};

// In a VOID game, where Challenge would be: a word typed here is checked
// against the game's lexicon, which the terms allow while playing. The server
// answers only the game's players while it is in play, and logs each check.
// Several words may be typed at once, apart by spaces or commas: each is
// checked, and answered, on its own, shown as the server read it, each tile by
// its own label (naiad as NAIAD); one it would not check, as typed. With the
// page's own check (word_check_local.ts), each word is answered at once from
// the game's lexicon; the server is still asked, and logs, every word, and
// its answer replaces the page's, a refusal too. The answers are the
// game's: they stay listed, newest first, in a list that scrolls, while the
// game's controls show Check (opening and closing the popover keeps them),
// and go when Check does (the game ends, or is examined, or the page is
// left) or another game's page opens.
export const WordCheck = (props: WordCheckProps) => (
  // another game starts afresh: no answers, the popover shut
  <GameWordCheck key={props.gameID} {...props} />
);

const GameWordCheck = (props: WordCheckProps) => {
  const client = useClient(GameMetadataService);
  const [word, setWord] = useState("");
  const [checked, setChecked] = useState<Array<Checked>>([]);
  const nextID = useRef(0);
  const [open, setOpen] = useState(false);
  const inputRef = useRef<InputRef>(null);
  // the entries being asked, one after another
  const asking = useRef(Promise.resolve());

  const answer = async (asked: string): Promise<Answer> => {
    try {
      const resp = await client.checkWord({
        gameId: props.gameID,
        word: asked,
      });
      return { word: resp.word, valid: resp.valid };
    } catch (e) {
      return {
        word: asked,
        error: e instanceof ConnectError ? e.rawMessage : "could not check",
      };
    }
  };

  // The words are read from the field itself when Enter is pressed, so the
  // answers are for exactly what it shows. Each word goes up at once, the
  // entry's in the order typed, above those before, and is answered where it
  // stands: by the page as soon as it can, then by the server. The server is
  // asked one word at a time, and one entry after another, however many words
  // come at once.
  const check = (typed: string) => {
    const words = typed.split(/[\s,]+/).filter((w) => w !== "");
    if (words.length === 0) return;
    setWord("");
    const entry = words.map((asked) => ({
      id: nextID.current++,
      word: asked,
      pending: true,
    }));
    setChecked((c) => [...entry, ...c]);
    const update = (id: number, a: Answer) =>
      setChecked((c) =>
        c.map((x) => (x.id === id && !x.settled ? { ...a, id } : x)),
      );
    const { local } = props;
    if (local) {
      for (const { id, word: asked } of entry) {
        local
          .check(asked)
          .then((a) => a && update(id, a))
          .catch((e) => console.error("word check", e));
      }
    }
    asking.current = asking.current.then(async () => {
      for (const { id, word: asked } of entry) {
        update(id, { ...(await answer(asked)), settled: true });
      }
    });
  };

  // The keys typed here stay here. The popover's events still pass up to the
  // board around the game's controls, which would take a letter to place a
  // tile, Enter to play, and keep each key's character out of the field.
  // Esc closes it (on a Mac, Cmd+. comes as Esc).
  const keepKeys = (e: React.KeyboardEvent) => {
    e.stopPropagation();
    if (e.type === "keydown" && e.key === "Escape") {
      setOpen(false);
    }
  };

  const content = (
    <div className="word-check" onKeyDown={keepKeys} onKeyPress={keepKeys}>
      {props.rack ? (
        <div className="word-check-rack">
          Rack: <Text strong>{props.rack}</Text>
        </div>
      ) : null}
      {/* Enter asks, and so does the Check beside the box, for a phone's
          keyboard that may have no Enter */}
      <Input.Search
        ref={inputRef}
        autoFocus
        placeholder="Word"
        enterButton="Check"
        value={word}
        onChange={(e) => setWord(e.target.value)}
        onSearch={check}
      />
      <div className="word-check-results">
        {checked.map((c) => (
          <div className="word-check-result" key={c.id}>
            <Text strong>{c.word}</Text>{" "}
            {c.pending ? (
              <Text type="secondary">checking…</Text>
            ) : c.error ? (
              <Text type="secondary">{c.error}</Text>
            ) : c.valid ? (
              <Text type="success">valid</Text>
            ) : (
              <Text type="danger">not valid</Text>
            )}
          </div>
        ))}
      </div>
    </div>
  );

  return (
    <Popover
      content={content}
      trigger="click"
      placement="top"
      open={open}
      // the box takes the keys as soon as it shows
      afterOpenChange={(shown) => {
        if (shown) inputRef.current?.focus();
      }}
      // the lexicon starts loading as the box opens, for the first word
      onOpenChange={(shown) => {
        setOpen(shown);
        if (shown) props.local?.warm();
      }}
    >
      <Button disabled={props.disabled}>Check</Button>
    </Popover>
  );
};
