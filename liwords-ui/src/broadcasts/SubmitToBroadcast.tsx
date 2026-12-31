import React, { useState } from "react";
import {
  App,
  Button,
  InputNumber,
  Popconfirm,
  Select,
  Space,
  Spin,
} from "antd";
import { Link } from "react-router";
import { useMutation, useQuery } from "@connectrpc/connect-query";
import { useQueryClient } from "@tanstack/react-query";
import {
  getBroadcastGames,
  getSubmissionOptions,
  submitGame,
  unclaimGame,
  withdrawSubmission,
} from "../gen/api/proto/broadcast_service/broadcast_service-BroadcastService_connectquery";
import type {
  BroadcastRoundGame,
  SubmissionBroadcast,
} from "../gen/api/proto/broadcast_service/broadcast_service_pb";
import { flashError } from "../utils/hooks/connect";
import { FeedPicker } from "./FeedPicker";
import { feedLabel } from "./feeds";
import { tablePlace, tableResult } from "./submissions";
import "./broadcasts.scss";

type Place = {
  feedId: number;
  division: string;
  round: number;
  tableNumber: number;
};

// Picks a table by hand, for when the players' names don't tell which it was.
const TablePicker = (props: {
  broadcast: SubmissionBroadcast;
  pending: boolean;
  onPick: (place: Place) => void;
}) => {
  const { slug, feeds } = props.broadcast;
  const [feedId, setFeedId] = useState(feeds[0]?.id ?? 0);
  const divisions =
    feeds.find((f) => f.id === feedId)?.divisions ?? props.broadcast.divisions;
  const [division, setDivision] = useState(divisions[0] ?? "");
  const [round, setRound] = useState(1);
  const [tableNumber, setTableNumber] = useState<number>();
  const { data, isFetching } = useQuery(getBroadcastGames, {
    slug,
    feedId,
    division,
    round,
  });
  return (
    <div className="submit-table-picker">
      <Space wrap>
        <FeedPicker
          feeds={feeds}
          value={feedId}
          onChange={(id) => {
            setFeedId(id);
            setDivision(feeds.find((f) => f.id === id)?.divisions[0] ?? "");
            setRound(1);
            setTableNumber(undefined);
          }}
        />
        {divisions.length > 1 && (
          <Select
            aria-label="Division"
            value={division}
            onChange={(d) => {
              setDivision(d);
              setTableNumber(undefined);
            }}
            options={divisions.map((d) => ({
              value: d,
              label: `Division ${d}`,
            }))}
          />
        )}
        <InputNumber
          aria-label="Round"
          prefix="Round"
          min={1}
          max={data?.totalRounds || undefined}
          precision={0}
          value={round}
          onChange={(r) => {
            setRound(r ?? 1);
            setTableNumber(undefined);
          }}
        />
      </Space>
      <Select
        aria-label="Table"
        placeholder="Which table?"
        loading={isFetching}
        value={tableNumber}
        onChange={setTableNumber}
        options={(data?.games ?? []).map((g) => ({
          value: g.tableNumber,
          label: `Table ${g.tableNumber}: ${tableResult(g)}`,
        }))}
      />
      <div>
        <Button
          type="primary"
          loading={props.pending}
          disabled={!tableNumber}
          onClick={() =>
            tableNumber &&
            props.onPick({ feedId, division, round, tableNumber })
          }
        >
          Submit
        </Button>
      </div>
    </div>
  );
};

const BroadcastChoice = (props: {
  broadcast: SubmissionBroadcast;
  pending: boolean;
  onPick: (place: Place) => void;
}) => {
  const { broadcast } = props;
  const place = (m: BroadcastRoundGame) =>
    tablePlace(m, feedLabel(broadcast.feeds, m.feedId));
  const [byHand, setByHand] = useState(broadcast.matches.length === 0);
  return (
    <div className="submit-broadcast">
      <div>
        Add it to{" "}
        <Link to={`/broadcasts/${broadcast.slug}`}>{broadcast.name}</Link>
      </div>
      {broadcast.divisions.length === 0 ? (
        <p>This broadcast has no pairings yet.</p>
      ) : (
        <>
          {broadcast.matches.map((m: BroadcastRoundGame) => (
            <div key={place(m)} className="submit-match">
              <span>
                {place(m)}
                <br />
                {tableResult(m)}
              </span>
              <Button
                size="small"
                type="primary"
                loading={props.pending}
                aria-label={`Add at ${place(m)}`}
                onClick={() => props.onPick(m)}
              >
                Add
              </Button>
            </div>
          ))}
          {byHand ? (
            <>
              {broadcast.matches.length === 0 && (
                <p>
                  No table has these two players. If their names are written
                  another way there, pick the table, and a director will check
                  it.
                </p>
              )}
              <TablePicker {...props} />
            </>
          ) : (
            <Button type="link" size="small" onClick={() => setByHand(true)}>
              It was at another table
            </Button>
          )}
        </>
      )}
    </div>
  );
};

// Lets the annotator of a finished game show it in a broadcast of its event.
// Shows nothing if there is no such broadcast.
export const SubmitToBroadcast: React.FC<{
  gameUuid: string;
  onChange?: () => void;
}> = ({ gameUuid, onChange }) => {
  const { message } = App.useApp();
  const queryClient = useQueryClient();
  const { data, isLoading, refetch } = useQuery(getSubmissionOptions, {
    gameUuid,
  });

  const changed = () => {
    refetch();
    ["GetBroadcastGameContext", "GetEventOf"].forEach((methodName) =>
      queryClient.invalidateQueries({
        queryKey: ["connect-query", { methodName }],
      }),
    );
    onChange?.();
  };
  const onError = (e: unknown) => {
    flashError(e);
    refetch();
  };
  const submit = useMutation(submitGame, {
    onSuccess: (r) => {
      if (r.shown) message.success("Your game is in the broadcast");
      changed();
    },
    onError,
  });
  const withdraw = useMutation(withdrawSubmission, {
    onSuccess: changed,
    onError,
  });
  const remove = useMutation(unclaimGame, { onSuccess: changed, onError });

  if (isLoading) return <Spin />;
  if (!data) return null;

  const { shownIn, submission } = data;
  if (shownIn) {
    // One claimed in the broadcast is handled there.
    if (!data.shownBySubmission) return null;
    return (
      <div className="submit-to-broadcast">
        <div>
          Shown in{" "}
          <Link to={`/broadcasts/${shownIn.broadcastSlug}`}>
            {shownIn.broadcastName}
          </Link>
          , {tablePlace(shownIn, shownIn.feedLabel)}.
        </div>
        {data.scoreDifference && (
          <div>
            {data.scoreDifference} If that&apos;s a mistake in the annotation,
            you can still correct it.
          </div>
        )}
        <Popconfirm
          title="Take this game off the broadcast?"
          description="The game itself stays yours."
          okText="Take it off"
          onConfirm={() =>
            remove.mutate({
              slug: shownIn.broadcastSlug,
              feedId: shownIn.feedId,
              division: shownIn.division,
              round: shownIn.round,
              tableNumber: shownIn.tableNumber,
            })
          }
        >
          <Button size="small" loading={remove.isPending}>
            Take it off the broadcast
          </Button>
        </Popconfirm>
      </div>
    );
  }
  if (submission && !submission.declined) {
    return (
      <div className="submit-to-broadcast">
        <div>
          Waiting for a director of{" "}
          <Link to={`/broadcasts/${submission.broadcastSlug}`}>
            {submission.broadcastName}
          </Link>
          {submission.table && `, for ${tablePlace(submission.table)}`}.{" "}
          {submission.reason}
        </div>
        <Button
          size="small"
          loading={withdraw.isPending}
          onClick={() => withdraw.mutate({ gameUuid })}
        >
          Withdraw it
        </Button>
      </div>
    );
  }
  if (data.broadcasts.length === 0) return null;
  if (!data.finished) {
    return (
      <div className="submit-to-broadcast">
        This event has a broadcast. Once the annotation is finished, you can add
        it there.
      </div>
    );
  }
  return (
    <div className="submit-to-broadcast">
      {submission && (
        <div>
          A director of {submission.broadcastName} declined this game. You can
          correct it and submit it again.
        </div>
      )}
      {data.broadcasts.map((b) => (
        <BroadcastChoice
          key={b.slug}
          broadcast={b}
          pending={submit.isPending}
          onPick={({ feedId, division, round, tableNumber }) =>
            submit.mutate({
              slug: b.slug,
              gameUuid,
              feedId,
              division,
              round,
              tableNumber,
            })
          }
        />
      ))}
    </div>
  );
};
