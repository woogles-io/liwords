import React, { useMemo, useState } from "react";
import { Switch } from "@mantine/core";
import {
  CartesianGrid,
  Line,
  LineChart,
  ReferenceLine,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";
import moment from "moment";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { type RatingLine } from "../../gen/api/proto/stats_service/stats_service_pb";

type Point = {
  at: number;
  current?: number;
  // The rating until it was established; the first established one is in both,
  // so that the lines meet.
  early?: number;
  old?: number;
};

// The lines' days merged into one list, for a chart that has one tooltip.
export const mergeLines = (current: RatingLine, old?: RatingLine): Point[] => {
  const days = new Map<number, Point>();
  const add = (date: string, ratings: Omit<Point, "at">) => {
    const at = Date.parse(date);
    days.set(at, { ...days.get(at), at, ...ratings });
  };
  old?.points.forEach((p) => add(p.date, { old: Math.round(p.rating) }));
  current.points.forEach((p, i) => {
    const rating = Math.round(p.rating);
    if (p.provisional) add(p.date, { early: rating });
    else if (current.points[i - 1]?.provisional)
      add(p.date, { early: rating, current: rating });
    else add(p.date, { current: rating });
  });
  return [...days.values()].sort((a, b) => a.at - b.at);
};

const ChartTooltip = (props: {
  active?: boolean;
  payload?: Array<{ payload: Point }>;
}) => {
  const point = props.active ? props.payload?.[0]?.payload : undefined;
  if (!point) return null;
  const rating = point.current ?? point.early;
  return (
    <div className="rating-tooltip">
      <div>{moment.utc(point.at).format("MMM D, YYYY")}</div>
      {rating !== undefined && (
        <div>
          <strong>{rating}</strong> rating
          {point.current === undefined && ", not established yet"}
        </div>
      )}
      {point.old !== undefined && (
        <div>
          <strong>{point.old}</strong> old system
        </div>
      )}
    </div>
  );
};

// The rating over time under the newest system, with what players saw under
// the one before it faded behind, if asked for.
export const RatingChart = React.memo(({ lines }: { lines: RatingLine[] }) => {
  const [showOld, setShowOld] = useState(false);
  const current = lines[0];
  // A player who stopped before the switch may only have the old line, and
  // then it is the one to show.
  const old = lines[1];
  const data = useMemo(
    () => mergeLines(current, showOld ? old : undefined),
    [current, old, showOld],
  );
  const hasEarly = current.points.some((p) => p.provisional);
  const switched = current.liveFrom
    ? timestampDate(current.liveFrom).getTime()
    : undefined;
  const showSwitch =
    switched !== undefined &&
    current.systemVersion > 1 &&
    data.length > 1 &&
    switched > data[0].at &&
    switched < data[data.length - 1].at;
  return (
    <div className="rating-chart">
      <div className="rating-chart-head">
        <span>
          {current.peak > 0 && (
            <>
              Peak <strong>{Math.round(current.peak)}</strong> on{" "}
              {moment(current.peakDate).format("MMM D, YYYY")} (once
              established)
            </>
          )}
        </span>
        {old && (
          <Switch
            size="xs"
            label="Show old rating system"
            checked={showOld}
            onChange={(e) => setShowOld(e.currentTarget.checked)}
          />
        )}
      </div>
      <ResponsiveContainer width="100%" height={260}>
        <LineChart
          data={data}
          margin={{ top: 24, right: 48, bottom: 0, left: 0 }}
        >
          <CartesianGrid
            vertical={false}
            stroke="var(--woogles-color-gray-subtle)"
            strokeOpacity={0.4}
          />
          <XAxis
            dataKey="at"
            type="number"
            scale="time"
            domain={["dataMin", "dataMax"]}
            tickFormatter={(at) => moment.utc(at).format("MMM YYYY")}
            minTickGap={48}
            tick={{ fill: "var(--woogles-color-gray-medium)", fontSize: 12 }}
            stroke="var(--woogles-color-gray-subtle)"
          />
          <YAxis
            domain={[
              (min: number) => Math.floor((min - 10) / 50) * 50,
              (max: number) => Math.ceil((max + 10) / 50) * 50,
            ]}
            allowDecimals={false}
            width={48}
            tick={{ fill: "var(--woogles-color-gray-medium)", fontSize: 12 }}
            axisLine={false}
            tickLine={false}
          />
          <Tooltip
            content={<ChartTooltip />}
            wrapperStyle={{ outline: "none" }}
          />
          {showSwitch && (
            <ReferenceLine
              x={switched}
              stroke="var(--woogles-color-gray-medium)"
              strokeDasharray="4 4"
              label={{
                value: "New rating system",
                position: "top",
                fill: "var(--woogles-color-gray-medium)",
                fontSize: 12,
              }}
            />
          )}
          {showOld && old && (
            <Line
              dataKey="old"
              name="Old system"
              stroke="var(--woogles-color-gray-medium)"
              strokeOpacity={0.55}
              strokeWidth={2}
              dot={false}
              connectNulls
              isAnimationActive={false}
            />
          )}
          {hasEarly && (
            <Line
              dataKey="early"
              name="Not established yet"
              stroke="var(--woogles-color-primary-dark)"
              strokeOpacity={0.5}
              strokeWidth={2}
              strokeDasharray="4 3"
              dot={current.points.length === 1}
              activeDot={{ r: 4 }}
              connectNulls
              isAnimationActive={false}
            />
          )}
          <Line
            dataKey="current"
            name="Rating"
            stroke="var(--woogles-color-primary-dark)"
            strokeWidth={2}
            dot={current.points.length === 1}
            activeDot={{ r: 4 }}
            connectNulls
            isAnimationActive={false}
          />
        </LineChart>
      </ResponsiveContainer>
      {(hasEarly || (showOld && old)) && (
        <div className="rating-legend">
          <span className="key current" /> Rating
          {hasEarly && (
            <>
              <span className="key early" /> Not established yet
            </>
          )}
          {showOld && old && (
            <>
              <span className="key old" /> Old system
            </>
          )}
        </div>
      )}
      {showSwitch && (
        <p className="stats-note">
          Before {moment.utc(switched).format("MMM D, YYYY")}, this is what the
          rating would have been under the new system.
        </p>
      )}
    </div>
  );
});
