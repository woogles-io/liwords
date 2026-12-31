import React, { useState } from "react";
import "./broadcasts.scss";
import { Card, Button, Grid, Select, Space, Tabs, App } from "antd";
import { ReloadOutlined } from "@ant-design/icons";
import { useMutation, useQuery } from "@connectrpc/connect-query";
import { useQueryClient } from "@tanstack/react-query";
import {
  addBroadcastAnnotators,
  removeBroadcastAnnotators,
  addBroadcastDirectors,
  removeBroadcastDirectors,
  triggerPoll,
  listSlots,
  listSubmissions,
} from "../gen/api/proto/broadcast_service/broadcast_service-BroadcastService_connectquery";
import type { Broadcast } from "../gen/api/proto/broadcast_service/broadcast_service_pb";
import type { Timestamp } from "@bufbuild/protobuf/wkt";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import moment from "moment";
import { flashError } from "../utils/hooks/connect";
import { StreamSlotsPanel } from "./StreamSlotsPanel";
import { BroadcastSlotsSection } from "./BroadcastSlotsSection";
import { SubmissionsSection } from "./SubmissionsSection";
import { DeleteBroadcast } from "./DeleteBroadcast";
import { UserListSection } from "./UserListSection";
import { useLoginStateStoreContext } from "../store/store";

type Props = {
  broadcast: Broadcast;
  annotatorUsernames: string[];
  directorUsernames: string[];
  // Those of them who direct its tournament here, so always direct it.
  tournamentDirectorUsernames: string[];
  divisions?: string[];
  activeDivision?: string;
  activeRound?: number;
  feedFetchedAt?: Timestamp;
  feedError?: string;
  feedErrorAt?: Timestamp;
};

// FeedStatus says how current the stored feed is. Pages keep showing the last
// feed fetched, so a broken feed URL is easy to miss without it.
const FeedStatus: React.FC<{
  fetchedAt?: Timestamp;
  error?: string;
  errorAt?: Timestamp;
}> = ({ fetchedAt, error, errorAt }) => {
  const fetched = fetchedAt
    ? moment(timestampDate(fetchedAt)).fromNow()
    : undefined;
  if (error && errorAt) {
    return (
      <p className="feed-status" role="status">
        Feed fetch failing since {moment(timestampDate(errorAt)).fromNow()}:{" "}
        {error}.{" "}
        {fetched
          ? `Showing the feed fetched ${fetched}.`
          : "No feed has been fetched yet."}
      </p>
    );
  }
  return (
    <p className="feed-status">
      {fetched ? `Feed last fetched ${fetched}.` : "Feed not fetched yet."}
    </p>
  );
};

export const BroadcastDirectorPanel: React.FC<Props> = ({
  broadcast,
  annotatorUsernames,
  directorUsernames,
  tournamentDirectorUsernames,
  divisions = [],
  activeDivision = "",
  activeRound = 1,
  feedFetchedAt,
  feedError,
  feedErrorAt,
}) => {
  const { notification } = App.useApp();
  const queryClient = useQueryClient();
  const { loginState } = useLoginStateStoreContext();
  const screens = Grid.useBreakpoint();
  const [activeTab, setActiveTab] = useState("slots");

  const invalidateBroadcast = () =>
    queryClient.invalidateQueries({
      queryKey: ["connect-query", { methodName: "GetBroadcast" }],
    });

  const { data: slotsData } = useQuery(
    listSlots,
    { slug: broadcast.slug },
    { refetchInterval: 10_000 },
  );
  const slots = slotsData?.slots ?? [];

  const { data: submissionsData } = useQuery(
    listSubmissions,
    { slug: broadcast.slug },
    { refetchInterval: 30_000 },
  );
  const submissions = submissionsData?.submissions ?? [];

  const addAnnotatorMutation = useMutation(addBroadcastAnnotators, {
    onSuccess: invalidateBroadcast,
    onError: (e) => flashError(e),
  });

  const removeAnnotatorMutation = useMutation(removeBroadcastAnnotators, {
    onSuccess: invalidateBroadcast,
    onError: (e) => flashError(e),
  });

  const addDirectorMutation = useMutation(addBroadcastDirectors, {
    onSuccess: invalidateBroadcast,
    onError: (e) => flashError(e),
  });

  const removeDirectorMutation = useMutation(removeBroadcastDirectors, {
    onSuccess: invalidateBroadcast,
    onError: (e) => flashError(e),
  });

  const pollMutation = useMutation(triggerPoll, {
    onSuccess: (resp) => {
      notification.success({
        message: resp.dataChanged ? "Feed updated" : "Feed unchanged",
      });
      invalidateBroadcast();
    },
    onError: (e) => {
      flashError(e);
      invalidateBroadcast();
    },
  });

  const peopleCount = annotatorUsernames.length + directorUsernames.length;

  const tabItems = [
    {
      key: "slots",
      label: `Broadcast slots (${slots.length})`,
      children: (
        <BroadcastSlotsSection
          slug={broadcast.slug}
          slots={slots}
          divisions={divisions}
          activeDivision={activeDivision}
          activeRound={activeRound}
        />
      ),
    },
    {
      key: "submissions",
      label: `Submissions (${submissions.length})`,
      children: (
        <SubmissionsSection slug={broadcast.slug} submissions={submissions} />
      ),
    },
    // Stream slots belong to the viewer, not the broadcast, so this tab is only
    // meaningful for a signed-in user.
    ...(loginState.loggedIn
      ? [
          {
            key: "stream",
            label: "My stream",
            children: (
              <StreamSlotsPanel
                broadcastSlug={broadcast.slug}
                broadcastName={broadcast.name}
                slots={slots}
                username={loginState.username}
              />
            ),
          },
        ]
      : []),
    {
      key: "people",
      label: `People (${peopleCount})`,
      children: (
        <div className="panel-people">
          <UserListSection
            title="Annotators"
            hint="Annotators can claim tables and enter moves for this broadcast."
            usernames={annotatorUsernames}
            adding={addAnnotatorMutation.isPending}
            emptyText="No annotators yet."
            onAdd={(username) =>
              addAnnotatorMutation.mutate({
                slug: broadcast.slug,
                usernames: [username],
              })
            }
            onRemove={(username) =>
              removeAnnotatorMutation.mutate({
                slug: broadcast.slug,
                usernames: [username],
              })
            }
          />
          <UserListSection
            title="Directors"
            hint={
              "Directors manage slots, annotators and this panel." +
              (tournamentDirectorUsernames.length > 0
                ? " Those of its tournament are always included."
                : "")
            }
            usernames={directorUsernames}
            fixed={tournamentDirectorUsernames}
            adding={addDirectorMutation.isPending}
            emptyText="No directors yet."
            confirmRemove={(u) => `Remove ${u} as director?`}
            onAdd={(username) =>
              addDirectorMutation.mutate({
                slug: broadcast.slug,
                usernames: [username],
              })
            }
            onRemove={(username) =>
              removeDirectorMutation.mutate({
                slug: broadcast.slug,
                usernames: [username],
              })
            }
          />
        </div>
      ),
    },
  ];

  return (
    <Card
      title="Director Panel"
      size="small"
      className="director-panel"
      style={{ marginTop: 24 }}
      styles={{ header: { paddingBlock: 10 } }}
      extra={
        <Space>
          <Button
            icon={<ReloadOutlined />}
            size="small"
            loading={pollMutation.isPending}
            onClick={() => pollMutation.mutate({ slug: broadcast.slug })}
          >
            Force poll
          </Button>
          <DeleteBroadcast
            slug={broadcast.slug}
            name={broadcast.name}
            slotNames={slots.map((s) => s.slotName)}
          />
        </Space>
      }
    >
      <FeedStatus
        fetchedAt={feedFetchedAt}
        error={feedError}
        errorAt={feedErrorAt}
      />
      {/* The global tabs mixin hides antd's overflow arrows, so tabs that don't
          fit would be unreachable. Below sm, swap the bar for a select — the
          same fallback BroadcastRoom uses for its own tabs. */}
      {screens.sm ? (
        <Tabs activeKey={activeTab} onChange={setActiveTab} items={tabItems} />
      ) : (
        <Space direction="vertical" size="middle" style={{ width: "100%" }}>
          <Select
            value={activeTab}
            onChange={setActiveTab}
            style={{ width: "100%", marginTop: 12 }}
            options={tabItems.map((t) => ({ value: t.key, label: t.label }))}
          />
          {tabItems.find((t) => t.key === activeTab)?.children}
        </Space>
      )}
    </Card>
  );
};
