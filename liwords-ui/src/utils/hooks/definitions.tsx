import React, {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { Typography } from "antd";
import { GameState } from "../../store/reducers/game_reducer";
import { ChatEntityType, ChatEntityObj } from "../../store/constants";
import { Blank } from "../../utils/cwgame/common";
import { Unrace } from "../../utils/unrace";
import {
  ChallengeRule,
  GameEvent_Type,
} from "../../gen/api/proto/vendored/macondo/macondo_pb";
import { useClient } from "./connect";
import { WordService } from "../../gen/api/proto/word_service/word_service_pb";

// The button at the end of a definition's line copies the word that starts
// it, as shown (a phony without its *), to look it up or study it elsewhere.
// antd's button keeps its click from the popup, which a click inside closes.
const copyWord = (word: string) => (
  <Typography.Text className="definition-copy" copyable={{ text: word }} />
);

export const useDefinitionAndPhonyChecker = ({
  addChat,
  challengeRule,
  chatGeneration,
  enableHoverDefine,
  inGameChat = true,
  gameContext,
  gameDone,
  gameID,
  lexicon,
  variant,
}: {
  addChat: (chat: ChatEntityObj) => void;
  challengeRule?: ChallengeRule;
  chatGeneration?: number;
  enableHoverDefine: boolean;
  inGameChat?: boolean;
  gameContext: GameState;
  gameDone: boolean;
  gameID?: string;
  lexicon: string;
  variant: string | undefined;
}) => {
  // undefined = not known
  const [wordInfo, setWordInfo] = useState<{
    [key: string]: undefined | { v: boolean; d: string };
  }>({});
  const wordInfoRef = useRef(wordInfo);
  wordInfoRef.current = wordInfo;
  const [unrace, setUnrace] = useState(new Unrace());
  // undefined = not ready to report
  // null = game may have ended, check if ready to report
  const [phonies, setPhonies] = useState<undefined | null | Array<string>>(
    undefined,
  );

  const [showDefinitionHover, setShowDefinitionHover] = useState<
    { x: number; y: number; words: Array<string> } | undefined
  >(undefined);
  const [willHideDefinitionHover, setWillHideDefinitionHover] = useState(false);

  const anagrams = variant === "wordsmog";
  // OMGNums' equations have no definitions, and no word list to look them
  // up in.
  const definable = variant !== "omgnums";
  const [definedAnagram, setDefinedAnagram] = useState(0);
  const definedAnagramRef = useRef(definedAnagram);
  definedAnagramRef.current = definedAnagram;

  const definitionPopover = useMemo(() => {
    if (!showDefinitionHover) return undefined;
    const entries = [];
    const numAnagramsEach = [];
    for (const word of showDefinitionHover.words) {
      const uppercasedWord = word.toUpperCase();
      const definition = wordInfo[uppercasedWord];
      // if phony-checker returned {v:true,d:""}, wait for definition to load
      if (definition && !(definition.v && !definition.d)) {
        if (anagrams && definition.v) {
          const shortList = []; // list of words and invalid entries
          const anagramDefinitions = []; // defined words
          for (const singleEntry of definition.d.split("\n")) {
            const m = singleEntry.match(/^([^-]*) - (.*)$/m);
            if (m) {
              const [, actualWord, actualDefinition] = m;
              anagramDefinitions.push({
                word: actualWord,
                definition: (
                  <React.Fragment>
                    <span className="defined-word">{actualWord}</span> -{" "}
                    {actualDefinition}
                  </React.Fragment>
                ),
              });
              shortList.push(actualWord);
            } else {
              shortList.push(singleEntry);
            }
          }
          const defineWhich =
            anagramDefinitions.length > 0
              ? definedAnagramRef.current % anagramDefinitions.length
              : 0;
          const anagramDefinition = anagramDefinitions[defineWhich];
          entries.push(
            <li key={entries.length} className="definition-entry">
              {uppercasedWord} -{" "}
              {shortList.map((word, idx) => (
                <React.Fragment key={idx}>
                  {idx > 0 && ", "}
                  {word === anagramDefinition?.word ? (
                    <span className="defined-word">{word}</span>
                  ) : (
                    word
                  )}
                </React.Fragment>
              ))}
            </li>,
          );
          if (anagramDefinitions.length > 0) {
            numAnagramsEach.push(anagramDefinitions.length);
            entries.push(
              <li key={entries.length} className="definition-entry">
                {anagramDefinition.definition}{" "}
                {copyWord(anagramDefinition.word)}
              </li>,
            );
          }
        } else {
          entries.push(
            <li key={entries.length} className="definition-entry">
              <span className="defined-word">
                {uppercasedWord}
                {definition.v ? "" : "*"}
              </span>{" "}
              -{" "}
              {definition.v ? (
                <span className="definition">{String(definition.d)}</span>
              ) : (
                <span className="invalid-word">
                  {anagrams ? "no valid words" : "not a word"}
                </span>
              )}{" "}
              {copyWord(uppercasedWord)}
            </li>,
          );
        }
      }
    }
    if (numAnagramsEach.length > 0) {
      const numAnagramsLCM = numAnagramsEach.reduce((a, b) => {
        const ab = a * b;
        while (b !== 0) {
          const t = b;
          b = a % b;
          a = t;
        }
        return ab / a; // a = gcd, so ab/a = lcm
      });
      setDefinedAnagram((definedAnagramRef.current + 1) % numAnagramsLCM);
    } else {
      setDefinedAnagram(0);
    }
    if (!entries.length) return undefined;
    return {
      x: showDefinitionHover.x,
      y: showDefinitionHover.y,
      content: (
        <ul
          className="definitions"
          // the pointer on the definitions keeps them up, as on their tile,
          // so a list taller than the popup's cap can be scrolled. leaving
          // the board does not hide them at once: on the way here, the
          // pointer may cross the coordinates or the board's edge.
          onMouseEnter={() => setWillHideDefinitionHover(false)}
          onMouseLeave={() => setWillHideDefinitionHover(true)}
        >
          {entries}
        </ul>
      ),
    };
  }, [anagrams, showDefinitionHover, wordInfo]);

  const hideDefinitionHover = useCallback(() => {
    setShowDefinitionHover(undefined);
  }, []);

  useEffect(() => {
    if (willHideDefinitionHover) {
      // if the pointer is moved out of a tile, the definition is not hidden
      // immediately. this is an intentional design decision to improve
      // usability and responsiveness, and it enables smoother transition if
      // the pointer is moved to a nearby tile.
      const t = setTimeout(() => {
        hideDefinitionHover();
      }, 1000);
      return () => clearTimeout(t);
    }
  }, [willHideDefinitionHover, hideDefinitionHover]);

  const handleSetHover = useCallback(
    (x: number, y: number, words: Array<string> | undefined) => {
      if (enableHoverDefine && definable && words) {
        console.log("words", words);
        setWillHideDefinitionHover(false);
        setShowDefinitionHover((oldValue) => {
          const newValue = {
            x,
            y,
            words,
            definedAnagram,
          };
          // if the pointer is moved out of a tile and back in, and the words
          // formed have not changed, reuse the object to avoid rerendering.
          if (JSON.stringify(oldValue) === JSON.stringify(newValue)) {
            return oldValue;
          }
          return newValue;
        });
      } else {
        setWillHideDefinitionHover(true);
      }
    },
    [enableHoverDefine, definable, definedAnagram],
  );

  // The current game's played words, derived straight from gameContext.turns.
  // The reducer builds that list synchronously (stateFromHistory) per dispatch,
  // so no render sees a partial list. A pure derivation -- not useState+effect
  // that RESET could clear -- so it can never be stranded empty, which is what
  // stopped the phony report from ever computing.
  const playedWordsRef = useRef<Set<string>>(new Set());
  const playedWords = useMemo(() => {
    console.log(
      "[phony-debug] playedWords memo, turns:",
      gameContext.turns.length,
    );
    const words = new Set<string>();
    for (const turn of definable ? gameContext.turns : []) {
      for (const word of turn.wordsFormed) {
        words.add(word);
      }
    }
    // Reuse the previous Set instance when the word set is unchanged (a pass,
    // or replaying a word already on the board) so effects keyed on
    // playedWords don't re-run just because gameContext got a new reference.
    const prev = playedWordsRef.current;
    if (words.size === prev.size) {
      let same = true;
      for (const word of words) {
        if (!prev.has(word)) {
          same = false;
          break;
        }
      }
      if (same) return prev;
    }
    playedWordsRef.current = words;
    return words;
  }, [definable, gameContext]);

  // What everything below is about: the game being looked at, and the lexicon
  // its words are judged against.
  const resetKey = JSON.stringify({ gameID, lexicon });
  const resetKeyRef = useRef(resetKey);

  // Forgetting the old game and listing the current one's words to define are
  // one effect on purpose. They used to be two, and the listing one re-ran only
  // when playedWords, gameDone or showDefinitionHover changed. So a reset
  // landing after it -- an annotated game whose metadata, and with it the
  // lexicon, arrives after the game document -- cleared the list with nothing
  // left to rebuild it, and the phony report never computed. Opening a
  // definition was the way out, since that moved showDefinitionHover.
  useEffect(() => {
    const isReset = resetKeyRef.current !== resetKey;
    if (isReset) {
      // forget everything if it goes to a new game
      console.log(
        "[phony-debug] RESET effect fire, gameID:",
        gameID,
        "lexicon:",
        lexicon,
      );
      resetKeyRef.current = resetKey;
      setWordInfo({});
      // playedWords is derived from gameContext via the useMemo above -- there
      // is nothing to clear here. The old setPlayedWords(new Set()) raced with
      // that derivation and could leave playedWords stale-empty in production,
      // which is why the phony report never computed.
      setUnrace(new Unrace());
      setPhonies(undefined);
      setShowDefinitionHover(undefined);
    }
    // A reset clears the hover too, so this render's one is on its way out --
    // its words belong to the game being left behind.
    const hover = isReset ? undefined : showDefinitionHover;
    console.log(
      "[phony-debug] compute-wordInfo effect, gameDone:",
      gameDone,
      "playedWords.size:",
      playedWords.size,
    );
    if (gameDone || hover) {
      // when definition is requested, get definitions for all words (up to
      // that point) that have not yet been defined. this is an intentional
      // design decision to improve usability and responsiveness.
      setWordInfo((oldWordInfo) => {
        let wordInfo = oldWordInfo;
        playedWords.forEach((word) => {
          if (!(word in wordInfo)) {
            if (wordInfo === oldWordInfo) wordInfo = { ...oldWordInfo };
            wordInfo[word] = undefined;
          }
        });
        if (hover) {
          // also define tentative words (mostly from examiner) if no undesignated blanks.
          for (const word of hover.words) {
            if (!word.includes(Blank)) {
              const uppercasedWord = word.toUpperCase();
              if (!(uppercasedWord in wordInfo)) {
                if (wordInfo === oldWordInfo) wordInfo = { ...oldWordInfo };
                wordInfo[uppercasedWord] = undefined;
              }
            }
          }
        }
        setPhonies((oldValue) => oldValue ?? null);
        return wordInfo;
      });
    }
  }, [resetKey, gameID, lexicon, playedWords, gameDone, showDefinitionHover]);

  const wordClient = useClient(WordService);

  useEffect(() => {
    unrace.run(async () => {
      const wordInfo = wordInfoRef.current; // take the latest version after unrace
      const wordsToDefine: Array<string> = [];
      for (const word in wordInfo) {
        const definition = wordInfo[word];
        if (
          definition === undefined ||
          (showDefinitionHover && definition.v && !definition.d)
        ) {
          wordsToDefine.push(word);
        }
      }
      if (!wordsToDefine.length) return;
      wordsToDefine.sort(); // mitigate OCD
      try {
        const defineResp = await wordClient.defineWords({
          lexicon,
          words: wordsToDefine,
          definitions: !!showDefinitionHover,
          anagrams,
        });

        if (showDefinitionHover) {
          // for certain lexicons, try getting definitions from other sources
          for (const otherLexicon of lexicon === "ECWL"
            ? ["CSW24", "NWL23"]
            : lexicon === "CSW19X" || lexicon === "CSW24X"
              ? ["CSW24"]
              : []) {
            const wordsToRedefine = [];
            for (const word of wordsToDefine) {
              if (
                defineResp.results[word]?.v &&
                defineResp.results[word].d === word
              ) {
                wordsToRedefine.push(word);
              }
            }
            if (!wordsToRedefine.length) break;
            const otherDefineResp = await wordClient.defineWords({
              lexicon: otherLexicon,
              words: wordsToRedefine,
              definitions: !!showDefinitionHover,
              anagrams,
            });
            for (const word of wordsToRedefine) {
              const newDefinition = otherDefineResp.results[word].d;
              if (newDefinition && newDefinition !== word) {
                defineResp.results[word].d = newDefinition;
              }
            }
          }
        }
        setWordInfo((oldWordInfo) => {
          const wordInfo = { ...oldWordInfo };
          for (const word of wordsToDefine) {
            wordInfo[word] = defineResp.results[word];
          }
          return wordInfo;
        });
      } catch (e) {
        // no definitions then... sadpepe.
        console.log("cannot check words", e);
      }
    });
  }, [anagrams, showDefinitionHover, lexicon, wordClient, wordInfo, unrace]);

  useEffect(() => {
    console.log(
      "[phony-debug] phonies-compute effect, phonies:",
      phonies,
      "gameDone:",
      gameDone,
      "playedWords.size:",
      playedWords.size,
      "wordInfo keys:",
      Object.keys(wordInfo).length,
    );
    if (phonies === null) {
      if (gameDone) {
        const phonies: Array<string> = [];
        let hasWords = false; // avoid running this before the first GameHistoryRefresher event
        for (const word of Array.from(playedWords)) {
          hasWords = true;
          const definition = wordInfo[word];
          if (definition === undefined) {
            // not ready (this should not happen though)
            return;
          } else if (!definition.v) {
            phonies.push(word);
          }
        }
        if (hasWords) {
          phonies.sort();
          setPhonies(phonies);
          return;
        }
      }
      setPhonies(undefined); // not ready to display
    }
  }, [gameDone, phonies, playedWords, wordInfo]);

  const lastPhonyReport = useRef("");
  // Counts new reports. It is part of a report's entry ids, so posting the
  // same report again reuses them.
  const phonyReportSerial = useRef(0);
  const reportedChatGeneration = useRef(chatGeneration);
  useEffect(() => {
    console.log("[phony-debug] post effect, phonies:", phonies);
    if (!phonies) return;
    // Only while the chat shows the game's own channel. While another channel
    // is shown, nothing is posted and nothing is marked as reported, so coming
    // back to the game chat posts the report again.
    if (!inGameChat) return;
    // A channel load replaces the whole chat list, and the history request can
    // land either side of the definitions one, so a report posted before it is
    // gone. Post it again then, under the same ids: addChat skips an entry that
    // made it into the new list after all.
    const chatReloaded = reportedChatGeneration.current !== chatGeneration;
    reportedChatGeneration.current = chatGeneration;
    const shouldPost = (thisPhonyReport: string) => {
      if (lastPhonyReport.current !== thisPhonyReport) {
        lastPhonyReport.current = thisPhonyReport;
        phonyReportSerial.current++;
        return true;
      }
      return chatReloaded;
    };
    const reportID = (part: string) =>
      `phony-report-${gameID ?? ""}-${phonyReportSerial.current}-${part}`;
    // Under VOID an invalid word cannot be played at all, so "all valid" is a
    // given, and a word that fails now was valid when it was played: the word
    // list has changed since. No one could have challenged it.
    const isVoid = challengeRule === ChallengeRule.VOID;
    if (phonies.length && isVoid) {
      if (shouldPost(JSON.stringify({ notInWordList: phonies }))) {
        addChat({
          entityType: ChatEntityType.ServerMsg,
          sender: "",
          message: `Not in the current word list: ${phonies
            .map((x) => `${x}*`)
            .join(", ")}`,
          id: reportID("current"),
          channel: "server",
        });
      }
    } else if (phonies.length) {
      // since +false === 0 and +true === 1, this is [unchallenged, challenged]
      const groupedWords = [new Set(), new Set()];
      let returningTiles = false;
      for (let i = gameContext.turns.length; --i >= 0; ) {
        const turn = gameContext.turns[i];
        if (turn.type === GameEvent_Type.PHONY_TILES_RETURNED) {
          returningTiles = true;
        } else {
          for (const word of turn.wordsFormed) {
            groupedWords[+returningTiles].add(word);
          }
          returningTiles = false;
        }
      }
      // note that a phony can appear in both lists
      const unchallengedPhonies = phonies.filter((word) =>
        groupedWords[0].has(word),
      );
      const challengedPhonies = phonies.filter((word) =>
        groupedWords[1].has(word),
      );
      const thisPhonyReport = JSON.stringify({
        challengedPhonies,
        unchallengedPhonies,
      });
      if (shouldPost(thisPhonyReport)) {
        if (challengedPhonies.length) {
          addChat({
            entityType: ChatEntityType.ErrorMsg,
            sender: "",
            message: `Invalid words challenged off: ${challengedPhonies
              .map((x) => `${x}*`)
              .join(", ")}`,
            id: reportID("challenged"),
            channel: "server",
          });
        }
        if (unchallengedPhonies.length) {
          addChat({
            entityType: ChatEntityType.ErrorMsg,
            sender: "",
            message: `Invalid words played and not challenged: ${unchallengedPhonies
              .map((x) => `${x}*`)
              .join(", ")}`,
            id: reportID("unchallenged"),
            channel: "server",
          });
        }
      }
    } else if (!isVoid) {
      const thisPhonyReport = "all valid";
      if (shouldPost(thisPhonyReport)) {
        addChat({
          entityType: ChatEntityType.ServerMsg,
          sender: "",
          message: "All words played are valid",
          id: reportID("valid"),
          channel: "server",
        });
      }
    }
  }, [
    gameContext,
    phonies,
    addChat,
    challengeRule,
    chatGeneration,
    gameID,
    inGameChat,
  ]);

  return {
    handleSetHover,
    hideDefinitionHover,
    definitionPopover,
  };
};
