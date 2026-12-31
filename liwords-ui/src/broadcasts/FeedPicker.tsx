import { Select, Typography } from "antd";
import type { BroadcastFeed } from "../gen/api/proto/broadcast_service/broadcast_service_pb";

// Picks one of a broadcast's feeds. Shows nothing if it has only one.
export const FeedPicker = (props: {
  feeds: BroadcastFeed[];
  value: number;
  onChange: (id: number) => void;
  size?: "small";
  hideLabel?: boolean;
}) =>
  props.feeds.length > 1 ? (
    <>
      {!props.hideLabel && <Typography.Text strong>Feed:</Typography.Text>}
      <Select
        aria-label="Feed"
        size={props.size}
        value={props.value}
        onChange={props.onChange}
        options={props.feeds.map((f) => ({
          value: f.id,
          label: f.settings?.label || `Feed ${f.id}`,
        }))}
        popupMatchSelectWidth={false}
        style={{ minWidth: 120 }}
      />
    </>
  ) : null;
