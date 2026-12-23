import React, { useState } from "react";
import { Link } from "react-router";
import { Button, Loader, TextInput } from "@mantine/core";
import { Card } from "antd";
import { useQuery } from "@connectrpc/connect-query";
import moment from "moment";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { type HeadToHeadResponse } from "../../gen/api/proto/stats_service/stats_service_pb";
import { getHeadToHead } from "../../gen/api/proto/stats_service/stats_service-StatsService_connectquery";
import { connectErrorMessage } from "../../utils/hooks/connect";
import { recordText, scoreText, signed, winPercent } from "./format";
import { gamePath } from "./pool_detail";
import { PoolName } from "./pool_name";
import { statsQueryOptions } from "./queries";

const Result = ({ h2h }: { h2h: HeadToHeadResponse }) => {
  const { player, opponent, record } = h2h;
  if (!record?.games) {
    return (
      <p className="stats-note">
        {player?.username} and {opponent?.username} haven&apos;t played a rated
        game.
      </p>
    );
  }
  return (
    <div className="stat-groups">
      <div className="stat-group">
        <h4>
          {player?.username} vs. {opponent?.username}
        </h4>
        <p className="h2h-record">
          {recordText(record)} <span>({winPercent(record)})</span>
        </p>
        <p>
          Average {h2h.averageScore.toFixed(0)}–
          {h2h.averageOpponentScore.toFixed(0)} (
          {signed(h2h.averageScore - h2h.averageOpponentScore)})
        </p>
        <dl>
          {h2h.pools.map((p) => (
            <div key={p.pool}>
              <dt>
                <PoolName pool={p.pool} />
              </dt>
              <dd>{recordText(p.record)}</dd>
            </div>
          ))}
        </dl>
      </div>
      <div className="stat-group">
        <h4>Latest games</h4>
        <ul>
          {h2h.recentGames.map((g) => (
            <li key={g.gameId}>
              <span className={`result ${g.result}`}>{g.result}</span>{" "}
              <Link to={gamePath(g.gameId)}>{scoreText(g)}</Link>{" "}
              <span className="when">
                {g.endedAt &&
                  moment(timestampDate(g.endedAt)).format("MMM D, YYYY")}
              </span>
            </li>
          ))}
        </ul>
      </div>
    </div>
  );
};

// On someone else's profile, the viewer's record against them; and on any
// profile, that player's record against whoever is typed.
export const HeadToHeadCard = React.memo(
  ({ viewer, username }: { viewer: string; username: string }) => {
    const own = viewer.toLowerCase() === username.toLowerCase();
    const [typed, setTyped] = useState("");
    const [searched, setSearched] = useState("");
    const pair = searched
      ? { username, opponentUsername: searched }
      : { username: viewer, opponentUsername: username };
    const { data, error, isFetching } = useQuery(getHeadToHead, pair, {
      ...statsQueryOptions,
      enabled: !!searched || !own,
    });
    return (
      <Card
        className="head-to-head"
        title={own || searched ? "Head to head" : `You vs. ${username}`}
      >
        {isFetching && <Loader size="sm" />}
        {error && <p className="stats-note">{connectErrorMessage(error)}</p>}
        {data && <Result h2h={data} />}
        <form
          onSubmit={(e) => {
            e.preventDefault();
            setSearched(typed.trim());
          }}
        >
          <TextInput
            aria-label="Opponent's username"
            placeholder={`${own ? "Your" : `${username}'s`} record against…`}
            value={typed}
            onChange={(e) => setTyped(e.currentTarget.value)}
          />
          <Button type="submit" variant="default" disabled={!typed.trim()}>
            Look up
          </Button>
        </form>
      </Card>
    );
  },
);
