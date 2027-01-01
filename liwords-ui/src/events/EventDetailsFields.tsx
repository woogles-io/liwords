import { DatePicker, Form, Input, Select, Space } from "antd";
import type { Dayjs } from "dayjs";

// What is typed of an event that isn't listed anywhere.
export type EventDetails = {
  name: string;
  kind: string;
  start: Dayjs;
  end: Dayjs;
  location: string;
  lexicon?: string;
  description: string;
};

export const eventDetailsRequest = (d: EventDetails) => ({
  name: d.name,
  kind: d.kind,
  startDate: d.start.format("YYYY-MM-DD"),
  endDate: d.end.format("YYYY-MM-DD"),
  location: d.location,
  lexicon: d.lexicon ?? "",
  description: d.description,
});

// As the server asks (pkg/irlevents).
const minDescription = 20;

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
      <Form.Item
        label="Last day"
        name="end"
        dependencies={["start"]}
        rules={[
          { required: true, message: "Give its last day" },
          ({ getFieldValue }) => ({
            validator: async (_, end?: Dayjs) => {
              const start: Dayjs | undefined = getFieldValue("start");
              if (start && end?.isBefore(start, "day")) {
                throw new Error("This is before its first day");
              }
            },
          }),
        ]}
      >
        <DatePicker format="MMM D, YYYY" />
      </Form.Item>
    </Space>
    <Form.Item
      label="Location"
      name="location"
      rules={[
        { required: true, whitespace: true, message: "Say where it was" },
      ]}
    >
      <Input maxLength={100} placeholder="City and country" />
    </Form.Item>
    <Form.Item label="Word list" name="lexicon">
      <Input maxLength={20} placeholder="NWL, WOW, CSW…" />
    </Form.Item>
    <Form.Item
      label="Description"
      name="description"
      extra="Such as who organized it, its divisions and rounds, or its website."
      rules={[
        {
          required: true,
          transform: (v?: string) => v?.trim(),
          min: minDescription,
          message: `Describe it in a sentence or more (at least ${minDescription} characters)`,
        },
      ]}
    >
      <Input.TextArea rows={3} maxLength={2000} />
    </Form.Item>
  </>
);
