import { useEffect, useState } from "react";
import { Button, message, Space, Typography } from "antd";
import { Link } from "react-router";
import { useMutation, useQuery } from "@connectrpc/connect-query";
import {
  detachGame,
  getEventOf,
} from "../gen/api/proto/irl_event_service/irl_event_service-IRLEventService_connectquery";
import { flashError } from "../utils/hooks/connect";
import { SubmitToBroadcast } from "../broadcasts/SubmitToBroadcast";
import { GamePlace } from "./events";
import { PlaceFields } from "./PlaceFields";
import { useAttachGame } from "./useAttachGame";

// Shows and sets the real-life event of a game being annotated.
export const GameEventPanel = (props: {
  gameID: string;
  isBroadcastGame: boolean;
}) => {
  const { data, refetch } = useQuery(getEventOf, { gameUuid: props.gameID });
  const [place, setPlace] = useState<GamePlace>();
  const [saving, setSaving] = useState(false);
  const attach = useAttachGame();
  const detach = useMutation(detachGame, {
    onSuccess: () => refetch(),
    onError: (e) => flashError(e),
  });

  useEffect(() => {
    setPlace(
      data?.eventUuid
        ? {
            event: { uuid: data.eventUuid, slug: data.slug, name: data.name },
            division: data.division,
            round: data.round,
          }
        : undefined,
    );
  }, [data]);

  if (props.isBroadcastGame) {
    return (
      <Space direction="vertical" style={{ width: "100%" }}>
        <Typography.Text type="secondary">
          {data?.slug ? (
            <>
              In <Link to={`/events/${data.slug}`}>{data.name}</Link>, set by
              its broadcast.
            </>
          ) : (
            "This game's event is set by its broadcast, which has none yet."
          )}
        </Typography.Text>
        <SubmitToBroadcast gameUuid={props.gameID} />
      </Space>
    );
  }

  const save = async () => {
    setSaving(true);
    if (place) {
      if (await attach(props.gameID, place)) {
        message.success(`Saved in ${place.event.name}`);
        await refetch();
      }
    } else if (data?.eventUuid) {
      await detach.mutateAsync({ gameUuid: props.gameID }).catch(() => {});
    }
    setSaving(false);
  };
  const changed =
    (place?.event.uuid ?? "") !== (data?.eventUuid ?? "") ||
    (place?.division ?? "") !== (data?.division ?? "") ||
    (place?.round ?? 0) !== (data?.round ?? 0);

  return (
    <Space direction="vertical" style={{ width: "100%" }}>
      <PlaceFields value={place} onChange={setPlace} />
      <Space>
        <Button
          type="primary"
          onClick={save}
          loading={saving}
          disabled={!data || !changed}
        >
          Save event
        </Button>
        {data?.slug && <Link to={`/events/${data.slug}`}>Event page</Link>}
      </Space>
      {/* Which broadcasts there are depends on the event saved. */}
      {data?.eventUuid && !changed && (
        <SubmitToBroadcast key={data.eventUuid} gameUuid={props.gameID} />
      )}
    </Space>
  );
};
