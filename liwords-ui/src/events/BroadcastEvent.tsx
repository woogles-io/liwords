import { useState } from "react";
import { Alert, Button, Space } from "antd";
import { Link } from "react-router";
import { useMutation, useQuery } from "@connectrpc/connect-query";
import {
  getEventOf,
  linkBroadcast,
} from "../gen/api/proto/irl_event_service/irl_event_service-IRLEventService_connectquery";
import { flashError } from "../utils/hooks/connect";
import { EventPicker } from "./EventPicker";

// The event of a broadcast, and for its directors, the way to set it.
export const BroadcastEvent = (props: {
  slug: string;
  canLink: boolean;
  ended: boolean;
}) => {
  const { data, refetch } = useQuery(getEventOf, { broadcastSlug: props.slug });
  const [picking, setPicking] = useState(false);
  const link = useMutation(linkBroadcast, {
    onSuccess: () => refetch(),
    onError: (e) => flashError(e),
  });
  if (!data || (!data.slug && !props.canLink)) return null;
  const button = props.canLink && (
    <Button
      size="small"
      loading={link.isPending}
      onClick={() => setPicking(true)}
    >
      {data.slug ? "Change event" : "Link to event"}
    </Button>
  );
  return (
    <>
      {props.ended && data.slug && (
        <Alert
          type="info"
          showIcon
          message={
            <>
              This broadcast has ended. All its annotated games are on the event
              page, <Link to={`/events/${data.slug}`}>{data.name}</Link>.
            </>
          }
        />
      )}
      {data.slug ? (
        // The notice names it already, for those who can't change it.
        (!props.ended || props.canLink) && (
          <Space wrap>
            <span>
              Event: <Link to={`/events/${data.slug}`}>{data.name}</Link>
            </span>
            {button}
          </Space>
        )
      ) : (
        <Alert
          type="warning"
          showIcon
          message="This broadcast has no event"
          description="Link it to its tournament, so that its games are on the tournament's page."
          action={button}
        />
      )}
      <EventPicker
        open={picking}
        onClose={() => setPicking(false)}
        onPick={(e) => {
          setPicking(false);
          link.mutate({ broadcastSlug: props.slug, eventUuid: e.uuid });
        }}
      />
    </>
  );
};
