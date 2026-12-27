import React, { useState } from "react";
import { Link } from "react-router";
import { LeftOutlined, RightOutlined } from "@ant-design/icons";
import { ActionIcon, Loader, Switch } from "@mantine/core";
import { useInfiniteQuery, useQuery } from "@connectrpc/connect-query";
import moment from "moment";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import {
  StatsList,
  Window,
  type GameRef,
  type OpponentRecord,
  type PlayerStatsResponse,
  type PlayRef,
  type TrendPoint,
} from "../../gen/api/proto/stats_service/stats_service_pb";
import {
  getOpponents,
  getPlayerStats,
  getPlayerStatsList,
  getPlayerTrends,
  getRatingHistory,
} from "../../gen/api/proto/stats_service/stats_service-StatsService_connectquery";
import { connectErrorMessage } from "../../utils/hooks/connect";
import { percent, recordText, scoreText, signed, winPercent } from "./format";
import { PoolName } from "./pool_name";
import { statsQueryOptions } from "./queries";
import { RatingChart } from "./rating_chart";

export const gamePath = (id: string, turn?: number) =>
  `/game/${encodeURIComponent(id)}${turn ? `?turn=${turn}` : ""}`;

export const day = (at: GameRef["endedAt"]) =>
  at ? moment(timestampDate(at)).format("MMM D, YYYY") : "";

type Row = [label: string, value: React.ReactNode];

const Group = ({
  title,
  rows,
  stacked,
}: {
  title: string;
  rows: Row[];
  // The value goes under its label, for long ones.
  stacked?: boolean;
}) => (
  <div className={`stat-group${stacked ? " stacked" : ""}`}>
    <h4>{title}</h4>
    <dl>
      {rows.map(([label, value]) => (
        <div key={label}>
          <dt>{label}</dt>
          <dd>{value}</dd>
        </div>
      ))}
    </dl>
  </div>
);

const GameLink = ({ game }: { game: GameRef }) => (
  <>
    <Link to={gamePath(game.gameId)}>{scoreText(game)}</Link> vs.{" "}
    {game.opponent?.username} <span className="when">{day(game.endedAt)}</span>
  </>
);

const PlayLink = ({ play }: { play: PlayRef }) => (
  <>
    <Link to={gamePath(play.gameId, play.turnNumber)}>
      {play.word} {play.score}
    </Link>{" "}
    <span className="when">{day(play.endedAt)}</span>
  </>
);

const TopList = ({
  title,
  items,
  start = 1,
  children,
}: {
  title: string;
  items: React.ReactNode[];
  start?: number; // the first item's number
  children?: React.ReactNode;
}) =>
  items.length ? (
    <div className={`stat-group${children ? " paged" : ""}`}>
      <h4>{title}</h4>
      <ol start={start}>
        {items.map((item, i) => (
          <li key={i}>{item}</li>
        ))}
      </ol>
      {children}
    </div>
  ) : null;

// The games a card's details are about.
type Games = {
  username: string;
  pool: string;
  window: Window;
  humansOnly: boolean;
};

const pageSize = 5;

// A list whose first page came with the stats, and that can go on. Several
// pages are fetched at a time, so most clicks need no request.
const LongList = ({
  title,
  games,
  list,
  first,
  total,
}: {
  title: string;
  games: Games;
  list: StatsList;
  first: (GameRef | PlayRef)[];
  total: number;
}) => {
  const [wanted, setPage] = useState(0);
  const { data, error, isFetching, hasNextPage, fetchNextPage } =
    useInfiniteQuery(
      getPlayerStatsList,
      { ...games, list, offset: first.length },
      {
        ...statsQueryOptions,
        enabled: false, // only when it is asked for
        pageParamKey: "offset",
        getNextPageParam: (last) => last.nextOffset || undefined,
      },
    );
  const items = new Map<string, React.ReactNode>();
  for (const item of [
    ...first,
    ...(data?.pages.flatMap((p) => [...p.games, ...p.plays]) ?? []),
  ]) {
    if ("word" in item) {
      items.set(`${item.gameId}-${item.turnNumber}`, <PlayLink play={item} />);
    } else {
      items.set(item.gameId, <GameLink game={item} />);
    }
  }
  const unfetched = data ? hasNextPage : total > first.length;
  // What was fetched can turn out to be nothing new.
  const page = Math.min(
    wanted,
    Math.max(0, Math.ceil(items.size / pageSize) - 1),
  );
  const start = page * pageSize;
  const shown = [...items.values()].slice(start, start + pageSize);
  const next = async () => {
    // The page after this one has to be whole, unless it is the last.
    if (unfetched && items.size < start + 2 * pageSize) {
      const { isError } = await fetchNextPage();
      if (isError) return;
    }
    setPage(page + 1);
  };
  const hasNext = unfetched || items.size > start + pageSize;
  return (
    <TopList title={title} items={shown} start={start + 1}>
      {(page > 0 || hasNext) && (
        <div className="stat-pager">
          <ActionIcon
            variant="default"
            aria-label={`Previous: ${title}`}
            disabled={page === 0 || isFetching}
            onClick={() => setPage(page - 1)}
          >
            <LeftOutlined />
          </ActionIcon>
          <span>
            {start + 1}–{start + shown.length}
          </span>
          <ActionIcon
            variant="default"
            aria-label={`Next: ${title}`}
            disabled={!hasNext}
            loading={isFetching}
            onClick={next}
          >
            <RightOutlined />
          </ActionIcon>
        </div>
      )}
      {error && <p className="stats-note">{connectErrorMessage(error)}</p>}
    </TopList>
  );
};

const withRecord = (r: PlayerStatsResponse["goingFirst"]) =>
  r?.games ? `${winPercent(r)} (${recordText(r)})` : "–";

const Numbers = ({
  stats,
  games: which,
}: {
  stats: PlayerStatsResponse;
  games: Games;
}) => {
  const s = stats.summary;
  const games = s?.record?.games ?? 0;
  const { plays, time } = stats;
  const highlights: Row[] = [];
  if (stats.bestWin) {
    highlights.push([
      `Highest-rated win (over ${Math.round(stats.bestWinOpponentRating)})`,
      <GameLink game={stats.bestWin} key="g" />,
    ]);
  }
  if (stats.biggestWin) {
    highlights.push([
      `Biggest win (by ${stats.biggestWin.score - stats.biggestWin.opponentScore})`,
      <GameLink game={stats.biggestWin} key="g" />,
    ]);
  }
  if (stats.biggestComeback) {
    highlights.push([
      `Biggest comeback (down ${stats.biggestComebackDeficit})`,
      <GameLink game={stats.biggestComeback} key="g" />,
    ]);
  }
  if (stats.mostBingos) {
    highlights.push([
      `Most bingos in a game (${stats.mostBingosCount})`,
      <GameLink game={stats.mostBingos} key="g" />,
    ]);
  }
  if (plays?.bingoStreakStart) {
    const { gameId, turnNumber, endedAt } = plays.bingoStreakStart;
    highlights.push([
      `Most bingos in a row (${plays.bingoStreak.length})`,
      <React.Fragment key="p">
        <Link to={gamePath(gameId, turnNumber)}>
          {plays.bingoStreak.join(", ")}
        </Link>{" "}
        <span className="when">{day(endedAt)}</span>
      </React.Fragment>,
    ]);
  }
  if (plays?.bestNonBingo) {
    highlights.push([
      "Best non-bingo",
      <PlayLink play={plays.bestNonBingo} key="p" />,
    ]);
  }
  if (plays?.rarest7) {
    highlights.push([
      "Least likely 7",
      <PlayLink play={plays.rarest7} key="p" />,
    ]);
  }
  if (plays?.rarest8) {
    highlights.push([
      "Least likely 8",
      <PlayLink play={plays.rarest8} key="p" />,
    ]);
  }
  return (
    <div className="stat-groups">
      <LongList
        title="Top games"
        games={which}
        list={StatsList.TOP_GAMES}
        first={stats.topGames}
        total={games}
      />
      {plays && (
        <div className="stat-group-stack">
          <LongList
            title="Top plays"
            games={which}
            list={StatsList.TOP_PLAYS}
            first={plays.topPlays}
            total={plays.plays}
          />
          <LongList
            title="Latest bingos of 9 letters or more"
            games={which}
            list={StatsList.LATEST_LONG_BINGOS}
            first={plays.latestLongBingos}
            total={plays.bingosOf9Plus}
          />
        </div>
      )}
      {highlights.length > 0 && (
        <Group title="Highlights" rows={highlights} stacked />
      )}
      <Group
        title="Results"
        rows={[
          ["Record", `${recordText(s?.record)} (${winPercent(s?.record)})`],
          ["Going first", withRecord(stats.goingFirst)],
          ["Going second", withRecord(stats.goingSecond)],
          ["Against humans", withRecord(stats.againstHumans)],
          ["Against bots", withRecord(stats.againstBots)],
          ["Decided by 10 or less", withRecord(stats.closeGames)],
          ...(plays
            ? ([
                ["Longest win streak", stats.longestWinStreak],
                ["Current win streak", stats.currentWinStreak],
              ] as Row[])
            : []),
          // Correspondence games overlap, so hardly any follows another.
          ...(plays && !which.pool.endsWith(".corres")
            ? ([
                ["Within 15 min of a win", withRecord(stats.afterWin)],
                ["Within 15 min of a loss", withRecord(stats.afterLoss)],
              ] as Row[])
            : []),
          ["Wins from 100 behind", stats.comebacks.toLocaleString()],
          ["Losses from 100 ahead", stats.blownLeads.toLocaleString()],
        ]}
      />
      <Group
        title="Scoring"
        rows={[
          ["Average game", s?.averageScore.toFixed(1)],
          ["Average against", s?.averageOpponentScore.toFixed(1)],
          [
            "Average spread",
            signed((s?.averageScore ?? 0) - (s?.averageOpponentScore ?? 0), 1),
          ],
          ["Average turn", s?.averageTurn.toFixed(1)],
          ...(plays
            ? ([["Opening play", plays.averageOpening.toFixed(1)]] as Row[])
            : []),
          ["Tiles per game", stats.tilesPerGame.toFixed(1)],
          ["Blanks per game", stats.blanksPerGame.toFixed(2)],
        ]}
      />
      <Group
        title="Bingos and words"
        rows={[
          ["Bingos per game", s?.bingosPerGame.toFixed(2)],
          ...(plays
            ? ([
                ["Average bingo", plays.averageBingo.toFixed(1)],
                ["Points from bingos", percent(plays.bingoPointsShare)],
                [
                  "7s / 8s / 9s and up",
                  `${plays.bingosOf7} / ${plays.bingosOf8} / ${plays.bingosOf9Plus}`,
                ],
                ["Opened with a bingo", percent(plays.openingBingoRate)],
                ["Different words", plays.distinctWords.toLocaleString()],
                ...(plays.favoriteBingos.length
                  ? [
                      [
                        "Most played",
                        plays.favoriteBingos
                          .map((b) => `${b.word} ×${b.count}`)
                          .join(", "),
                      ],
                    ]
                  : []),
              ] as Row[])
            : []),
        ]}
      />
      <Group
        title="Challenges and endgame"
        rows={[
          ["Phonies played", (s?.phoniesPlayed ?? 0).toLocaleString()],
          [
            "Phonies challenged off",
            stats.phoniesChallengedOff.toLocaleString(),
          ],
          [
            "Challenges won",
            `${(s?.challengesWon ?? 0).toLocaleString()} of ${stats.challengesMade.toLocaleString()}`,
          ],
          ["Exchanges", stats.exchanges.toLocaleString()],
          ["Passes", stats.passes.toLocaleString()],
          ["Went out", games ? percent(stats.wentOut / games) : "–"],
          ["Resigned", stats.resignations.toLocaleString()],
        ]}
      />
      {time && (
        <Group
          title="Time"
          rows={[
            ["Seconds per turn", time.secondsPerTurn.toFixed(1)],
            ...(plays
              ? ([
                  ["Plays in under 5 seconds", percent(plays.fastPlayShare)],
                ] as Row[])
              : []),
            [
              "Under 30 seconds left",
              games ? percent(time.timeTrouble / games) : "–",
            ],
            ["Went into overtime", time.overtime],
            ["Lost on time", stats.lossesOnTime],
          ]}
        />
      )}
      {!plays && (
        <p className="stats-note">
          Too many games to go through play by play. Last 500 has more.
        </p>
      )}
    </div>
  );
};

const Opponents = ({
  title,
  list,
}: {
  title: string;
  list: OpponentRecord[];
}) => (
  <TopList
    title={title}
    items={list.map((o) => (
      <React.Fragment key={o.opponent?.userId}>
        <Link to={`/profile/${encodeURIComponent(o.opponent?.username ?? "")}`}>
          {o.opponent?.username}
        </Link>{" "}
        {recordText(o.record)}
      </React.Fragment>
    ))}
  />
);

const Trends = ({ points }: { points: TrendPoint[] }) => (
  <div className="stat-table-scroll">
    <table className="stat-table">
      <thead>
        <tr>
          <th>Month</th>
          <th>Games</th>
          <th>Won</th>
          <th>Average game</th>
          <th>Spread</th>
          <th>Bingos per game</th>
        </tr>
      </thead>
      <tbody>
        {[...points].reverse().map((p) => (
          <tr key={p.month}>
            <td>{moment(p.month, "YYYY-MM").format("MMM YYYY")}</td>
            <td>{p.record?.games}</td>
            <td>{winPercent(p.record)}</td>
            <td>{p.averageScore.toFixed(0)}</td>
            <td>{signed(p.averageScore - p.averageOpponentScore)}</td>
            <td>{p.bingosPerGame.toFixed(1)}</td>
          </tr>
        ))}
      </tbody>
    </table>
  </div>
);

// More that needs a login, and is only fetched once it is opened.
const More = ({ username, pool }: { username: string; pool: string }) => {
  const [open, setOpen] = useState({ opponents: false, months: false });
  const opponents = useQuery(
    getOpponents,
    { username, pool },
    { ...statsQueryOptions, enabled: open.opponents },
  );
  const trends = useQuery(
    getPlayerTrends,
    { username, pool },
    { ...statsQueryOptions, enabled: open.months },
  );
  return (
    <>
      <details
        onToggle={(e) => {
          const { open: opponentsOpen } = e.currentTarget;
          setOpen((o) => ({ ...o, opponents: opponentsOpen }));
        }}
      >
        <summary>Opponents, all time</summary>
        {opponents.isFetching && <Loader size="sm" />}
        {opponents.error && (
          <p className="stats-note">{connectErrorMessage(opponents.error)}</p>
        )}
        {opponents.data && (
          <div className="stat-groups">
            {!opponents.data.mostPlayed.length && (
              <p className="stats-note">No games against people yet.</p>
            )}
            <Opponents title="Most played" list={opponents.data.mostPlayed} />
            <Opponents
              title="Best record (10+ games)"
              list={opponents.data.favorites}
            />
            <Opponents
              title="Nemeses (10+ games)"
              list={opponents.data.nemeses}
            />
          </div>
        )}
      </details>
      <details
        onToggle={(e) => {
          const { open: monthsOpen } = e.currentTarget;
          setOpen((o) => ({ ...o, months: monthsOpen }));
        }}
      >
        <summary>Month by month</summary>
        {trends.isFetching && <Loader size="sm" />}
        {trends.error && (
          <p className="stats-note">{connectErrorMessage(trends.error)}</p>
        )}
        {trends.data && <Trends points={trends.data.points} />}
      </details>
    </>
  );
};

const windowNames = {
  [Window.LAST_100]: "Last 100 games",
  [Window.LAST_500]: "Last 500 games",
  [Window.ALL_TIME]: "All games",
  [Window.DEFAULT]: "", // the profile passes what it came to
};

type Props = {
  username: string;
  pool: string;
  statsWindow: Window;
  loggedIn: boolean;
};

// Everything about one rating: its graph, and the stats of its games.
export const PoolDetail = ({
  username,
  pool,
  statsWindow,
  loggedIn,
}: Props) => {
  const [humansOnly, setHumansOnly] = useState(false);
  const ratings = useQuery(
    getRatingHistory,
    { username, pool },
    statsQueryOptions,
  );
  const games = { username, pool, window: statsWindow, humansOnly };
  const stats = useQuery(getPlayerStats, games, statsQueryOptions);
  return (
    <div className="pool-detail">
      <h3>
        <PoolName pool={pool} />
      </h3>
      {!!ratings.data?.lines.length && (
        <RatingChart lines={ratings.data.lines} />
      )}
      <div className="pool-detail-head">
        <strong>{windowNames[statsWindow]}</strong>
        <Switch
          size="xs"
          label="Only games against humans"
          checked={humansOnly}
          onChange={(e) => setHumansOnly(e.currentTarget.checked)}
        />
      </div>
      {stats.isFetching && <Loader size="sm" />}
      {stats.error && (
        <p className="stats-note">{connectErrorMessage(stats.error)}</p>
      )}
      {stats.data &&
        (stats.data.summary?.record?.games ? (
          <Numbers
            stats={stats.data}
            games={games}
            key={`${pool} ${statsWindow} ${humansOnly}`}
          />
        ) : (
          <p className="stats-note">No such games yet.</p>
        ))}
      {loggedIn && <More username={username} pool={pool} />}
    </div>
  );
};
