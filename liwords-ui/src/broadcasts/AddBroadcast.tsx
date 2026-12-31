import { Modal } from "antd";
import { useNavigate } from "react-router";
import { useMutation } from "@connectrpc/connect-query";
import { createBroadcast } from "../gen/api/proto/broadcast_service/broadcast_service-BroadcastService_connectquery";
import { flashError } from "../utils/hooks/connect";
import type { PickedEvent } from "../events/events";
import { BroadcastTournamentForm } from "./BroadcastTournamentForm";
import { FeedForm } from "./FeedForm";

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
        <FeedForm
          submitText="Add broadcast"
          pending={create.isPending}
          onSubmit={({ settings }) =>
            create.mutate({
              eventUuid: props.event.uuid,
              broadcastUrl: settings.url,
              broadcastUrlFormat: settings.urlFormat,
              pollIntervalSeconds: settings.pollIntervalSeconds,
              pollStartTime: settings.pollStartTime,
              pollEndTime: settings.pollEndTime,
              lexicon: settings.lexicon,
              boardLayout: "CrosswordGame",
              letterDistribution: settings.letterDistribution,
              challengeRule: settings.challengeRule,
            })
          }
        />
      )}
    </Modal>
  );
};
