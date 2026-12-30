import { useState } from "react";
import { Button, Space } from "antd";
import { Link } from "react-router";
import { useMutation, useQuery } from "@connectrpc/connect-query";
import {
  getEventOf,
  linkBroadcast,
} from "../gen/api/proto/irl_event_service/irl_event_service-IRLEventService_connectquery";
import { flashError } from "../utils/hooks/connect";
import { EventPicker } from "./EventPicker";

// The event of a broadcast, and for its directors, the way to set it.
export const BroadcastEvent = (props: { slug: string; canLink: boolean }) => {
  const { data, refetch } = useQuery(getEventOf, { broadcastSlug: props.slug });
  const [picking, setPicking] = useState(false);
  const link = useMutation(linkBroadcast, {
    onSuccess: () => refetch(),
    onError: (e) => flashError(e),
  });
  if (!data || (!data.slug && !props.canLink)) return null;
  return (
    <Space wrap>
      {data.slug && (
        <span>
          Event: <Link to={`/events/${data.slug}`}>{data.name}</Link>
        </span>
      )}
      {props.canLink && (
        <Button
          size="small"
          loading={link.isPending}
          onClick={() => setPicking(true)}
        >
          {data.slug ? "Change event" : "Link to event"}
        </Button>
      )}
      <EventPicker
        open={picking}
        onClose={() => setPicking(false)}
        onPick={(e) => {
          setPicking(false);
          link.mutate({ broadcastSlug: props.slug, eventUuid: e.uuid });
        }}
      />
    </Space>
  );
};
