import { Button, DatePicker, Form, Input, InputNumber, Modal } from "antd";
import type { Dayjs } from "dayjs";
import { useNavigate } from "react-router";
import { useMutation } from "@connectrpc/connect-query";
import { createBroadcast } from "../gen/api/proto/broadcast_service/broadcast_service-BroadcastService_connectquery";
import { ChallengeRule } from "../gen/api/proto/vendored/macondo/macondo_pb";
import { ChallengeRulesFormItem } from "../lobby/challenge_rules_form_item";
import { defaultLetterDistribution } from "../lobby/sought_game_interactions";
import { LexiconFormItem } from "../shared/lexicon_display";
import { dayjsToProtobufTimestampIgnoringNanos } from "../utils/datetime";
import { flashError } from "../utils/hooks/connect";
import type { PickedEvent } from "../events/events";
import { BroadcastTournamentForm } from "./BroadcastTournamentForm";

type Settings = {
  broadcastUrl: string;
  pollIntervalSeconds?: number | null; // if emptied
  pollStartTime?: Dayjs | null;
  pollEndTime?: Dayjs | null;
  lexicon: string;
  challengerule: ChallengeRule;
};

const timestamp = (t?: Dayjs | null) =>
  t ? dayjsToProtobufTimestampIgnoringNanos(t) : undefined;

// As the server asks (checkFeedURL).
export const feedUrlRules = [
  { required: true, whitespace: true, message: "Give its address" },
  {
    pattern: /^\s*https?:\/\/[^\s/]+/i,
    message: "This must be a web address, starting with https://",
  },
];

// Adds the broadcast of an event, which is named after it.
export const AddBroadcast = (props: {
  event: PickedEvent;
  // Its tournament run on Woogles, if any, which the broadcast then follows.
  tournamentId: string;
  open: boolean;
  onClose: () => void;
}) => {
  const navigate = useNavigate();
  const create = useMutation(createBroadcast, {
    onSuccess: ({ slug }) => navigate(`/broadcasts/${slug}`),
    onError: (e) => flashError(e),
  });
  const onFinish = (vals: Settings) =>
    create.mutate({
      eventUuid: props.event.uuid,
      broadcastUrl: vals.broadcastUrl.trim(),
      broadcastUrlFormat: "tsh_newt_json",
      pollIntervalSeconds: vals.pollIntervalSeconds ?? 300,
      pollStartTime: timestamp(vals.pollStartTime),
      pollEndTime: timestamp(vals.pollEndTime),
      lexicon: vals.lexicon,
      boardLayout: "CrosswordGame",
      letterDistribution: defaultLetterDistribution(vals.lexicon),
      challengeRule: vals.challengerule,
    });

  return (
    <Modal
      open={props.open}
      title={`Broadcast ${props.event.name}`}
      onCancel={props.onClose}
      footer={null}
      destroyOnHidden
    >
      {props.tournamentId ? (
        <BroadcastTournamentForm tournamentId={props.tournamentId} />
      ) : (
        <Form<Settings>
          name="broadcast"
          layout="vertical"
          onFinish={onFinish}
          initialValues={{
            pollIntervalSeconds: 300,
            lexicon: "CSW24",
            challengerule: ChallengeRule.VOID,
          }}
        >
          <Form.Item
            label="Feed URL"
            name="broadcastUrl"
            rules={feedUrlRules}
            extra="URL of the TSH tourney.js file"
          >
            <Input />
          </Form.Item>
          <LexiconFormItem />
          <ChallengeRulesFormItem disabled={false} />
          <Form.Item label="Poll start time" name="pollStartTime">
            <DatePicker showTime />
          </Form.Item>
          <Form.Item
            label="Poll end time"
            name="pollEndTime"
            dependencies={["pollStartTime"]}
            rules={[
              ({ getFieldValue }) => ({
                validator: async (_, end?: Dayjs | null) => {
                  const start: Dayjs | undefined =
                    getFieldValue("pollStartTime");
                  if (start && end && !end.isAfter(start)) {
                    throw new Error("End time must be after start time");
                  }
                },
              }),
            ]}
          >
            <DatePicker showTime />
          </Form.Item>
          <Form.Item label="Poll interval (seconds)" name="pollIntervalSeconds">
            <InputNumber min={30} max={3600} />
          </Form.Item>
          <Button type="primary" htmlType="submit" loading={create.isPending}>
            Add broadcast
          </Button>
        </Form>
      )}
    </Modal>
  );
};
