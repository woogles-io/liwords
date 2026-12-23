import React, { useState } from "react";
import { Link } from "react-router";
import { Button, Loader, TextInput } from "@mantine/core";
import { Card } from "antd";
import { useInfiniteQuery } from "@connectrpc/connect-query";
import { type WordPlay } from "../../gen/api/proto/stats_service/stats_service_pb";
import { searchWord } from "../../gen/api/proto/stats_service/stats_service-StatsService_connectquery";
import { connectErrorMessage } from "../../utils/hooks/connect";
import { day, gamePath } from "./pool_detail";
import { statsQueryOptions } from "./queries";

// Tiles of more than one letter are in brackets.
const letters = (word: string) => word.replace(/[[\]]/g, "").toUpperCase();

const Play = ({ found, word }: { found: WordPlay; word: string }) => {
  const { play, lexicon, phony } = found;
  if (!play) return null;
  return (
    <li>
      <Link to={gamePath(play.gameId, play.turnNumber)}>
        {play.word} {play.score}
      </Link>{" "}
      <span className="when">
        {lexicon}, {day(play.endedAt)}
        {letters(play.word) !== letters(word) && `, also made ${word}`}
        {phony && ", phony"}
      </span>
    </li>
  );
};

// The games a player played a word in.
export const WordSearchCard = React.memo(
  ({ viewer, username }: { viewer: string; username: string }) => {
    const own = viewer.toLowerCase() === username.toLowerCase();
    const [typed, setTyped] = useState("");
    const [word, setWord] = useState("");
    const { data, error, isFetching, hasNextPage, fetchNextPage } =
      useInfiniteQuery(
        searchWord,
        { word, username, cursor: "" },
        {
          ...statsQueryOptions,
          enabled: !!word,
          pageParamKey: "cursor",
          getNextPageParam: (last) => last.nextCursor || undefined,
        },
      );
    const plays = data?.pages.flatMap((p) => p.plays) ?? [];
    return (
      <Card
        className="word-search"
        title={own ? "Words you've played" : `Words ${username} has played`}
      >
        {plays.length > 0 && (
          <ul>
            {plays.map((p) => (
              <Play
                found={p}
                word={word}
                key={`${p.play?.gameId}-${p.play?.turnNumber}`}
              />
            ))}
          </ul>
        )}
        {data && !plays.length && !hasNextPage && (
          <p className="stats-note">
            {own ? "You haven't" : `${username} hasn't`} played {word} in a
            rated game.
          </p>
        )}
        {isFetching && <Loader size="sm" />}
        {error && <p className="stats-note">{connectErrorMessage(error)}</p>}
        {hasNextPage && !isFetching && (
          <Button variant="default" size="xs" onClick={() => fetchNextPage()}>
            {plays.length ? "Show more" : "None yet. Look further back"}
          </Button>
        )}
        <form
          onSubmit={(e) => {
            e.preventDefault();
            setWord(typed.trim().toUpperCase());
          }}
        >
          <TextInput
            aria-label="Word"
            placeholder="A word, any length"
            value={typed}
            onChange={(e) => setTyped(e.currentTarget.value)}
          />
          <Button type="submit" variant="default" disabled={!typed.trim()}>
            Search
          </Button>
        </form>
      </Card>
    );
  },
);
