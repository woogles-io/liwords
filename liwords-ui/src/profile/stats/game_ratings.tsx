import React, { useMemo, useState } from "react";
import { Card, Carousel } from "antd";
import { Button, SegmentedControl } from "@mantine/core";
import moment from "moment";
import {
  Window,
  type PoolSummary,
} from "../../gen/api/proto/stats_service/stats_service_pb";
import { signed, winPercent } from "./format";
import { PoolDetail } from "./pool_detail";
import { PoolName } from "./pool_name";
import { type ProfileRatings, type Rating } from "./queries";

type PoolCardProps = {
  pool: string;
  rating?: Rating;
  stats?: PoolSummary;
  open: boolean;
  onToggle: (pool: string) => void;
};

const PoolCard = React.memo((props: PoolCardProps) => {
  const { pool, rating, stats, open, onToggle } = props;
  const spread = stats ? stats.averageScore - stats.averageOpponentScore : 0;
  const items: Array<[string, string]> = stats
    ? [
        [(stats.record?.games ?? 0).toLocaleString(), "games"],
        [winPercent(stats.record), "won"],
        [stats.averageScore.toFixed(0), "average game"],
        [signed(spread), "average spread"],
        [stats.averageTurn.toFixed(0), "average turn"],
        [stats.bingosPerGame.toFixed(1), "bingos per game"],
        [String(stats.highGame), "high game"],
        [String(stats.highTurn), "best play"],
      ]
    : [];
  return (
    <Card className="variant-stats" title={<PoolName pool={pool} />}>
      {rating && (
        <>
          <h3 className="rating">{rating.r.toFixed(0)}</h3>
          <p className="rating-date">
            on {moment(new Date(rating.ts * 1000)).format("MMM DD, YYYY")}
          </p>
        </>
      )}
      {items.map(([value, label]) => (
        <h4 className="stat-item" key={label}>
          {value}
          <span className="label">{label}</span>
        </h4>
      ))}
      <Button
        className="pool-details-toggle"
        variant="default"
        fullWidth
        aria-expanded={open}
        onClick={() => onToggle(pool)}
      >
        {open ? "Hide details" : "Details"}
      </Button>
    </Card>
  );
});

type Props = {
  username: string;
  pools: PoolSummary[] | undefined;
  failed: boolean;
  loading: boolean;
  ratings: ProfileRatings | null;
  statsWindow: Window;
  onWindowChange: (w: Window) => void;
  loggedIn: boolean;
  eltsPerRow: number;
};

export const GameRatings = React.memo((props: Props) => {
  const { pools, failed, ratings, statsWindow, eltsPerRow } = props;
  const [openPool, setOpenPool] = useState<string | null>(null);

  const cards = useMemo(() => {
    if (pools) {
      return pools.map((stats) => ({
        pool: stats.pool,
        stats,
        rating: ratings?.[stats.pool],
      }));
    }
    if (failed && ratings) {
      // The stats are down; the ratings come from elsewhere.
      return Object.keys(ratings)
        .filter((pool) => !pool.includes(".puzzle."))
        .map((pool) => ({ pool, rating: ratings[pool], stats: undefined }));
    }
    return [];
  }, [pools, failed, ratings]);

  if (!cards.length) {
    return null;
  }
  const empty = [];
  for (
    let n = cards.length;
    n % (n <= eltsPerRow ? eltsPerRow : n) !== 0;
    ++n
  ) {
    empty.push(<div key={`empty-${n}`} />);
  }
  return (
    <section className="game-ratings">
      <div className="game-ratings-head">
        <h2>Game Ratings</h2>
        <SegmentedControl
          size="xs"
          aria-label="Which games the stats are of"
          disabled={props.loading}
          value={String(statsWindow)}
          onChange={(v) => props.onWindowChange(Number(v))}
          data={[
            { value: String(Window.LAST_100), label: "Last 100 games" },
            { value: String(Window.LAST_500), label: "Last 500" },
            {
              value: String(Window.ALL_TIME),
              label: props.loggedIn ? "All time" : "All time (log in)",
              disabled: !props.loggedIn,
            },
          ]}
        />
      </div>
      {failed && (
        <p className="stats-note">
          Stats aren&apos;t available right now. Try again in a minute.
        </p>
      )}
      <Carousel
        arrows
        className="variant-items"
        slidesToScroll={eltsPerRow}
        slidesToShow={eltsPerRow}
        swipeToSlide
        swipe
        infinite={false}
      >
        {cards.map((c) => (
          <PoolCard
            key={c.pool}
            {...c}
            open={openPool === c.pool}
            onToggle={(pool) =>
              setOpenPool((was) => (was === pool ? null : pool))
            }
          />
        ))}
        {empty}
      </Carousel>
      {openPool && (
        <PoolDetail
          key={openPool}
          username={props.username}
          pool={openPool}
          statsWindow={statsWindow}
          loggedIn={props.loggedIn}
        />
      )}
    </section>
  );
});
