import React, { useState } from "react";
import { App, Button, Form, Input, Modal, Popconfirm, Space, Tag } from "antd";
import { PlusOutlined, ReloadOutlined } from "@ant-design/icons";
import { useMutation, useQuery } from "@connectrpc/connect-query";
import { useQueryClient } from "@tanstack/react-query";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import moment from "moment";
import {
  addFeed,
  getDivisionSettings,
  removeFeed,
  setDivisionSettings,
  triggerPoll,
  updateFeed,
} from "../gen/api/proto/broadcast_service/broadcast_service-BroadcastService_connectquery";
import {
  DivisionSettings_Source,
  type BroadcastFeed,
  type DivisionSettings,
} from "../gen/api/proto/broadcast_service/broadcast_service_pb";
import type { ChallengeRule } from "../gen/api/proto/vendored/macondo/macondo_pb";
import { ChallengeRulesFormItem } from "../lobby/challenge_rules_form_item";
import { defaultLetterDistribution } from "../lobby/sought_game_interactions";
import { hasPermission, Perm } from "../mod/perms";
import { LexiconFormItem } from "../shared/lexicon_display";
import { useLoginStateStoreContext } from "../store/store";
import { flashError } from "../utils/hooks/connect";
import { FeedForm } from "./FeedForm";
import { gameSettings, isTournamentFeed, suggestedLabel } from "./feeds";

// How current the stored feed is. Pages keep showing the last one fetched, so a
// broken address is easy to miss without it.
export const FeedStatus: React.FC<{ feed: BroadcastFeed; name?: string }> = ({
  feed,
  name,
}) => {
  const fetched = feed.fetchedAt
    ? moment(timestampDate(feed.fetchedAt)).fromNow()
    : undefined;
  const prefix = name ? `${name}: ` : "";
  if (feed.error && feed.errorAt) {
    return (
      <p className="feed-status" role="status">
        {prefix}Feed fetch failing since{" "}
        {moment(timestampDate(feed.errorAt)).fromNow()}: {feed.error}.{" "}
        {fetched
          ? `Showing the feed fetched ${fetched}.`
          : "No feed has been fetched yet."}
      </p>
    );
  }
  return (
    <p className="feed-status">
      {prefix}
      {fetched ? `Feed last fetched ${fetched}.` : "Feed not fetched yet."}
    </p>
  );
};

const sourceText = (d: DivisionSettings) => {
  switch (d.source) {
    case DivisionSettings_Source.DIVISION:
      return "set for this division";
    case DivisionSettings_Source.TOURNAMENT:
      return "from the tournament";
    default:
      return "same as the feed";
  }
};

type DivisionValues = {
  division: string;
  lexicon: string;
  challengerule: ChallengeRule;
};

// Sets what a division's games start with, if that isn't what the feed says.
const DivisionDialog = (props: {
  // The division to set, or none to ask which.
  division?: DivisionSettings;
  feed: BroadcastFeed;
  pending: boolean;
  onSubmit: (v: DivisionValues) => void;
  onClose: () => void;
}) => {
  const { division } = props;
  const start = division ?? props.feed.settings;
  return (
    <Modal
      open
      title={division ? `Division ${division.division}` : "Another division"}
      footer={null}
      onCancel={props.onClose}
    >
      <Form<DivisionValues>
        name="division"
        layout="vertical"
        initialValues={{
          division: division?.division,
          lexicon: start?.lexicon,
          challengerule: start?.challengeRule || undefined,
        }}
        onFinish={props.onSubmit}
      >
        {!division && (
          <Form.Item
            label="Division"
            name="division"
            rules={[{ required: true, whitespace: true }]}
            extra="Its name exactly as the feed will have it"
          >
            <Input maxLength={100} />
          </Form.Item>
        )}
        <LexiconFormItem />
        <ChallengeRulesFormItem disabled={false} inPerson />
        <p className="panel-hint">
          Games already claimed keep what they started with.
        </p>
        <Button type="primary" htmlType="submit" loading={props.pending}>
          Save
        </Button>
      </Form>
    </Modal>
  );
};

type Dialog =
  | { kind: "add" }
  | { kind: "edit"; feed: BroadcastFeed }
  | { kind: "division"; feed: BroadcastFeed; division?: DivisionSettings };

// Where the broadcast's pairings come from, and what the games claimed from
// each of its feeds start with.
export const FeedsSection: React.FC<{
  slug: string;
  feeds: BroadcastFeed[];
}> = ({ slug, feeds }) => {
  const { notification } = App.useApp();
  const queryClient = useQueryClient();
  const { loginState } = useLoginStateStoreContext();
  const canSetUrl = hasPermission(
    loginState.permissions,
    Perm.CanCreateBroadcasts,
  );
  const [dialog, setDialog] = useState<Dialog>();
  const { data } = useQuery(getDivisionSettings, { slug });

  const changed = () =>
    [
      "GetBroadcast",
      "GetBroadcastGames",
      "GetBroadcastAllGames",
      "GetDivisionSettings",
    ].forEach((methodName) =>
      queryClient.invalidateQueries({
        queryKey: ["connect-query", { methodName }],
      }),
    );
  const done = {
    onSuccess: () => {
      setDialog(undefined);
      changed();
    },
    onError: (e: unknown) => flashError(e),
  };
  const add = useMutation(addFeed, done);
  const update = useMutation(updateFeed, done);
  const remove = useMutation(removeFeed, done);
  const setDivision = useMutation(setDivisionSettings, done);
  const poll = useMutation(triggerPoll, {
    onSuccess: (r) =>
      notification.success({
        message: r.dataChanged ? "Feed updated" : "Feed unchanged",
      }),
    onError: (e) => flashError(e),
    onSettled: changed,
  });

  const several = feeds.length > 1;
  const last = feeds[feeds.length - 1]?.settings;

  return (
    <div>
      <span className="panel-hint">
        A feed is where pairings, scores and standings come from. Add another if
        divisions are kept in separate files. Annotators, directors and slots
        are shared by all of them.
      </span>
      {feeds.map((feed) => {
        const { settings } = feed;
        if (!settings) return null;
        const divisions = (data?.divisions ?? []).filter(
          (d) => d.feedId === feed.id,
        );
        return (
          <section className="feed-block" key={feed.id}>
            <div className="slot-row">
              <div className="slot-row-main">
                <span className="slot-row-name">
                  {settings.label ||
                    (isTournamentFeed(feed)
                      ? "Tournament on Woogles"
                      : "Pairings feed")}
                </span>
                <span className="slot-row-detail">
                  {gameSettings(settings)}
                </span>
              </div>
              <Space wrap>
                <Button
                  size="small"
                  icon={<ReloadOutlined />}
                  loading={poll.isPending && poll.variables?.feedId === feed.id}
                  onClick={() => poll.mutate({ slug, feedId: feed.id })}
                >
                  Force poll
                </Button>
                <Button
                  size="small"
                  onClick={() => setDialog({ kind: "edit", feed })}
                >
                  Edit
                </Button>
                {several && (
                  <Popconfirm
                    title={`Remove ${settings.label}?`}
                    description="Only a feed with no games, slots or submissions can be removed."
                    okText="Remove"
                    onConfirm={() => remove.mutate({ slug, feedId: feed.id })}
                  >
                    <Button size="small" danger loading={remove.isPending}>
                      Remove
                    </Button>
                  </Popconfirm>
                )}
              </Space>
            </div>
            <div className="feed-details">
              {!isTournamentFeed(feed) && (
                <div className="slot-row-detail feed-url">{settings.url}</div>
              )}
              <FeedStatus feed={feed} />
              <ul className="feed-divisions">
                {divisions.map((d) => (
                  <li key={d.division}>
                    <span>
                      <strong>
                        {d.division ? `Division ${d.division}` : "All games"}
                      </strong>{" "}
                      {gameSettings(d)}{" "}
                      <span className="slot-row-detail">({sourceText(d)})</span>{" "}
                      {d.missing && <Tag color="orange">not in the feed</Tag>}
                    </span>
                    {d.division && (
                      <Space size={4}>
                        <Button
                          type="link"
                          size="small"
                          aria-label={`Change division ${d.division}`}
                          onClick={() =>
                            setDialog({ kind: "division", feed, division: d })
                          }
                        >
                          Change
                        </Button>
                        {d.source === DivisionSettings_Source.DIVISION && (
                          <Button
                            type="link"
                            size="small"
                            aria-label={`Reset division ${d.division}`}
                            onClick={() =>
                              setDivision.mutate({
                                slug,
                                feedId: feed.id,
                                division: d.division,
                              })
                            }
                          >
                            Reset
                          </Button>
                        )}
                      </Space>
                    )}
                  </li>
                ))}
              </ul>
              <Button
                type="link"
                size="small"
                onClick={() => setDialog({ kind: "division", feed })}
              >
                Set a division that isn&apos;t in the feed yet
              </Button>
            </div>
          </section>
        );
      })}
      <div className="add-form">
        <Button
          size="small"
          icon={<PlusOutlined />}
          onClick={() => setDialog({ kind: "add" })}
        >
          Add feed
        </Button>
      </div>

      {dialog?.kind === "add" && (
        <Modal
          open
          title="Add feed"
          footer={null}
          onCancel={() => setDialog(undefined)}
        >
          <FeedForm
            initial={{
              // The next one is likely to be the same.
              lexicon: last?.lexicon,
              challengeRule: last?.challengeRule,
              pollStartTime: last?.pollStartTime,
              pollEndTime: last?.pollEndTime,
            }}
            named
            firstLabel={
              feeds.length === 1 && !feeds[0].settings?.label
                ? suggestedLabel(feeds[0].divisions)
                : undefined
            }
            urlHelp={
              canSetUrl
                ? "URL of a TSH tourney.js file, or of an in-person tournament on Woogles that you direct"
                : "The page of an in-person tournament on Woogles that you direct. Contact us to add another kind."
            }
            submitText="Add feed"
            pending={add.isPending}
            onSubmit={(r) => add.mutate({ slug, ...r })}
          />
        </Modal>
      )}
      {dialog?.kind === "edit" && (
        <Modal
          open
          title={dialog.feed.settings?.label || "Edit feed"}
          footer={null}
          onCancel={() => setDialog(undefined)}
        >
          {isTournamentFeed(dialog.feed) && (
            <p>
              Its pairings, scores and standings come from its tournament on
              Woogles.
            </p>
          )}
          <FeedForm
            initial={dialog.feed.settings}
            named={several}
            fromTournament={isTournamentFeed(dialog.feed)}
            urlDisabled={!canSetUrl}
            urlHelp={
              canSetUrl
                ? undefined
                : "Only those who can create broadcasts can change this. Contact us if it's wrong."
            }
            submitText="Save"
            pending={update.isPending}
            onSubmit={({ settings }) =>
              update.mutate({ slug, feedId: dialog.feed.id, settings })
            }
          />
        </Modal>
      )}
      {dialog?.kind === "division" && (
        <DivisionDialog
          division={dialog.division}
          feed={dialog.feed}
          pending={setDivision.isPending}
          onClose={() => setDialog(undefined)}
          onSubmit={(v) =>
            setDivision.mutate({
              slug,
              feedId: dialog.feed.id,
              division: dialog.division?.division ?? v.division,
              lexicon: v.lexicon,
              letterDistribution: defaultLetterDistribution(v.lexicon),
              challengeRule: v.challengerule,
            })
          }
        />
      )}
    </div>
  );
};
