import { useEffect } from "react";
import { Button, DatePicker, Form, Input, InputNumber } from "antd";
import type { Dayjs } from "dayjs";
import { ChallengeRule } from "../gen/api/proto/vendored/macondo/macondo_pb";
import type { FeedSettings } from "../gen/api/proto/broadcast_service/broadcast_service_pb";
import { ChallengeRulesFormItem } from "../lobby/challenge_rules_form_item";
import { defaultLetterDistribution } from "../lobby/sought_game_interactions";
import { LexiconFormItem } from "../shared/lexicon_display";
import {
  dayjsToProtobufTimestampIgnoringNanos,
  protobufTimestampToDayjsIgnoringNanos,
} from "../utils/datetime";

type Values = {
  firstLabel?: string;
  label?: string;
  url?: string;
  pollIntervalSeconds?: number | null; // if emptied
  pollStartTime?: Dayjs | null;
  pollEndTime?: Dayjs | null;
  lexicon: string;
  challengerule: ChallengeRule;
};

export type FeedFormResult = {
  settings: Omit<FeedSettings, "$typeName" | "$unknown">;
  firstLabel: string;
};

const timestamp = (t?: Dayjs | null) =>
  t ? dayjsToProtobufTimestampIgnoringNanos(t) : undefined;

// As the server asks (checkFeedURL).
const urlRules = [
  { required: true, whitespace: true, message: "Give its address" },
  {
    pattern: /^\s*https?:\/\/[^\s/]+/i,
    message: "This must be a web address, starting with https://",
  },
];

const nameRules = [
  { required: true, whitespace: true, message: "Name it, to tell them apart" },
];

// Sets where a broadcast's pairings come from, and what its games start with.
export const FeedForm = (props: {
  // What it starts from: the feed's own settings if there is one to change.
  initial?: Partial<FeedSettings>;
  // Whether to ask for its name, which only one of several feeds needs.
  named?: boolean;
  // Asks for the name of the feed there is already, starting from this one.
  firstLabel?: string;
  // The feed is made from a tournament here, so it has no address to set.
  fromTournament?: boolean;
  urlDisabled?: boolean;
  urlHelp?: string;
  submitText: string;
  pending: boolean;
  onSubmit: (r: FeedFormResult) => void;
}) => {
  const [form] = Form.useForm<Values>();
  const { initial } = props;
  useEffect(() => {
    form.setFieldsValue({
      firstLabel: props.firstLabel,
      label: initial?.label,
      url: initial?.url,
      pollIntervalSeconds: initial?.pollIntervalSeconds ?? 300,
      pollStartTime:
        initial?.pollStartTime &&
        protobufTimestampToDayjsIgnoringNanos(initial.pollStartTime),
      pollEndTime:
        initial?.pollEndTime &&
        protobufTimestampToDayjsIgnoringNanos(initial.pollEndTime),
      lexicon: initial?.lexicon ?? "CSW24",
      challengerule: initial?.challengeRule || undefined, // not Void
    });
    // Only as it opens: a refetch mustn't undo what was typed.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [form]);

  const onFinish = (v: Values) =>
    props.onSubmit({
      firstLabel: v.firstLabel?.trim() ?? "",
      settings: {
        label: (props.named ? v.label : initial?.label)?.trim() ?? "",
        url: (props.fromTournament ? initial?.url : v.url)?.trim() ?? "",
        urlFormat: initial?.urlFormat || "tsh_newt_json",
        pollIntervalSeconds: v.pollIntervalSeconds ?? 300,
        pollStartTime: timestamp(v.pollStartTime),
        pollEndTime: timestamp(v.pollEndTime),
        lexicon: v.lexicon,
        letterDistribution: defaultLetterDistribution(v.lexicon),
        challengeRule: v.challengerule,
      },
    });

  return (
    <Form<Values> form={form} name="feed" layout="vertical" onFinish={onFinish}>
      {props.named && (
        <Form.Item label="Name" name="label" rules={nameRules}>
          <Input maxLength={100} />
        </Form.Item>
      )}
      {!props.fromTournament && (
        <Form.Item
          label="Feed URL"
          name="url"
          rules={props.urlDisabled ? [] : urlRules}
          extra={props.urlHelp ?? "URL of the TSH tourney.js file"}
        >
          <Input disabled={props.urlDisabled} />
        </Form.Item>
      )}
      <LexiconFormItem />
      <ChallengeRulesFormItem disabled={false} inPerson />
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
              const start: Dayjs | undefined = getFieldValue("pollStartTime");
              if (start && end && !end.isAfter(start)) {
                throw new Error("End time must be after start time");
              }
            },
          }),
        ]}
      >
        <DatePicker showTime />
      </Form.Item>
      {!props.fromTournament && (
        <Form.Item label="Poll interval (seconds)" name="pollIntervalSeconds">
          <InputNumber min={30} max={3600} />
        </Form.Item>
      )}
      {props.firstLabel !== undefined && (
        <Form.Item
          label="Name for your current feed"
          name="firstLabel"
          rules={nameRules}
          extra="With two feeds, each needs a name so people can tell them apart."
        >
          <Input maxLength={100} />
        </Form.Item>
      )}
      <Button type="primary" htmlType="submit" loading={props.pending}>
        {props.submitText}
      </Button>
    </Form>
  );
};
