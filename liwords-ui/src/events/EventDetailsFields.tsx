import { DatePicker, Form, Input, Select, Space } from "antd";
import type { Dayjs } from "dayjs";

// What is typed of an event that isn't listed anywhere.
export type EventDetails = {
  name: string;
  kind: string;
  start: Dayjs;
  end?: Dayjs | null;
  location?: string;
  lexicon?: string;
};

export const eventDetailsRequest = (d: EventDetails) => ({
  name: d.name,
  kind: d.kind,
  startDate: d.start.format("YYYY-MM-DD"),
  endDate: (d.end ?? d.start).format("YYYY-MM-DD"),
  location: d.location ?? "",
  lexicon: d.lexicon ?? "",
});

export const eventKinds = [
  { value: "tournament", label: "Tournament" },
  { value: "club", label: "Club night" },
  { value: "casual", label: "Casual games" },
];

export const EventDetailsFields = () => (
  <>
    <Form.Item
      label="Name"
      name="name"
      rules={[{ required: true, whitespace: true, message: "Name it" }]}
    >
      <Input maxLength={100} />
    </Form.Item>
    <Form.Item label="Kind" name="kind">
      <Select options={eventKinds} />
    </Form.Item>
    <Space wrap>
      <Form.Item
        label="First day"
        name="start"
        rules={[{ required: true, message: "Give its date" }]}
      >
        <DatePicker format="MMM D, YYYY" />
      </Form.Item>
      <Form.Item label="Last day, if later" name="end">
        <DatePicker format="MMM D, YYYY" />
      </Form.Item>
    </Space>
    <Form.Item label="Location" name="location">
      <Input maxLength={100} />
    </Form.Item>
    <Form.Item label="Word list" name="lexicon">
      <Input maxLength={20} placeholder="NWL, WOW, CSW…" />
    </Form.Item>
  </>
);
