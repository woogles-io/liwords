import { useState } from "react";
import { App, Button, Modal } from "antd";
import { useNavigate } from "react-router";
import { useMutation, useQuery } from "@connectrpc/connect-query";
import {
  deleteBroadcast,
  getBroadcastAllGames,
} from "../gen/api/proto/broadcast_service/broadcast_service-BroadcastService_connectquery";
import { getEventOf } from "../gen/api/proto/irl_event_service/irl_event_service-IRLEventService_connectquery";
import { flashError } from "../utils/hooks/connect";

const plural = (n: number, noun: string) => `${n} ${noun}${n === 1 ? "" : "s"}`;

// Deletes a broadcast, once its director has seen what goes and what stays.
export const DeleteBroadcast = (props: {
  slug: string;
  name: string;
  slotNames: string[];
}) => {
  const { slug, slotNames } = props;
  const [open, setOpen] = useState(false);
  const navigate = useNavigate();
  const { notification } = App.useApp();
  const { data: event } = useQuery(
    getEventOf,
    { broadcastSlug: slug },
    { enabled: open },
  );
  const { data: games } = useQuery(
    getBroadcastAllGames,
    { slug },
    { enabled: open },
  );
  const annotated = games?.stats.filter((g) => g.gameUuid).length;
  const remove = useMutation(deleteBroadcast, {
    onSuccess: () => {
      notification.success({ message: "Broadcast deleted" });
      navigate(event?.slug ? `/events/${event.slug}` : "/broadcasts", {
        replace: true,
      });
    },
    onError: (e) => flashError(e),
  });
  return (
    <>
      <Button danger size="small" onClick={() => setOpen(true)}>
        Delete
      </Button>
      <Modal
        open={open}
        title={`Delete ${props.name}?`}
        okText="Delete broadcast"
        okButtonProps={{ danger: true, disabled: annotated === undefined }}
        confirmLoading={remove.isPending}
        onOk={() => remove.mutate({ slug })}
        onCancel={() => setOpen(false)}
      >
        <p>
          Its pairings, standings, directors and annotators go with it. This
          can&apos;t be undone.
        </p>
        {!!annotated && (
          <p>
            {plural(annotated, "annotated game")} won&apos;t be deleted
            {event?.name && `, and will still be in ${event.name}`}.
          </p>
        )}
        {slotNames.length > 0 && (
          <p>
            Stream overlays on{" "}
            {slotNames.length === 1 ? "this slot" : "these slots"} will go
            blank: <strong>{slotNames.join(", ")}</strong>.
          </p>
        )}
      </Modal>
    </>
  );
};
