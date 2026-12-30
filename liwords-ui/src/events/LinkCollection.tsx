import { useState } from "react";
import {
  Alert,
  Button,
  Checkbox,
  Input,
  InputNumber,
  message,
  Modal,
  Space,
  Spin,
  Table,
} from "antd";
import { Link } from "react-router";
import { useMutation, useQuery } from "@connectrpc/connect-query";
import {
  attachGames,
  getEventOf,
  getOwnCollectionGames,
  linkCollection,
} from "../gen/api/proto/irl_event_service/irl_event_service-IRLEventService_connectquery";
import type { OwnCollectionGame } from "../gen/api/proto/irl_event_service/irl_event_service_pb";
import { flashError } from "../utils/hooks/connect";
import { EventPicker } from "./EventPicker";
import { PickedEvent } from "./events";

// The most games one request can put in an event.
const batchSize = 200;

type Row = { checked: boolean; round: number };

// Checks the user's own games of a collection before they are put in an event.
const LinkForm = (props: {
  collectionUuid: string;
  event: PickedEvent;
  onDone: () => void;
}) => {
  const { data, error } = useQuery(getOwnCollectionGames, {
    collectionUuid: props.collectionUuid,
  });
  const attach = useMutation(attachGames);
  const link = useMutation(linkCollection);
  const [division, setDivision] = useState("");
  const [edits, setEdits] = useState<{ [game: string]: Partial<Row> }>({});

  if (error) return <Alert type="error" message={error.message} />;
  if (!data) return <Spin />;

  const elsewhere = (g: OwnCollectionGame) =>
    g.eventUuid !== "" && g.eventUuid !== props.event.uuid;
  // A game that is in another event is moved only if asked for.
  const rowOf = (g: OwnCollectionGame): Row => ({
    checked: !g.inBroadcast && !elsewhere(g),
    round: g.eventUuid === props.event.uuid ? g.round : 0,
    ...edits[g.gameUuid],
  });
  const edit = (g: OwnCollectionGame, e: Partial<Row>) =>
    setEdits((es) => ({ ...es, [g.gameUuid]: { ...es[g.gameUuid], ...e } }));
  const free = data.games.filter((g) => !g.inBroadcast);

  const save = async () => {
    const games = free
      .filter((g) => rowOf(g).checked)
      .map((g) => ({
        gameUuid: g.gameUuid,
        division: division.trim() || (elsewhere(g) ? "" : g.division),
        round: rowOf(g).round,
      }));
    try {
      for (let i = 0; i < games.length; i += batchSize) {
        await attach.mutateAsync({
          eventUuid: props.event.uuid,
          games: games.slice(i, i + batchSize),
        });
      }
      await link.mutateAsync({
        collectionUuid: props.collectionUuid,
        eventUuid: props.event.uuid,
      });
      message.success(`Linked to ${props.event.name}`);
      props.onDone();
    } catch (e) {
      flashError(e);
    }
  };

  return (
    <Space direction="vertical" style={{ width: "100%" }}>
      <p>
        Your own annotated games below will be listed on the event's page. Games
        that others annotated stay only in the collection.
      </p>
      {data.games.length > 0 && (
        <Space wrap>
          <Input
            value={division}
            onChange={(e) => setDivision(e.target.value)}
            placeholder="Division, for all"
            aria-label="Division, for all"
            maxLength={50}
            style={{ width: 160 }}
          />
          <Button
            onClick={() =>
              free.forEach((g) => edit(g, { round: g.chapterNumber }))
            }
          >
            Use chapter numbers as rounds
          </Button>
        </Space>
      )}
      <Table<OwnCollectionGame>
        size="small"
        rowKey="gameUuid"
        dataSource={data.games}
        pagination={false}
        scroll={{ y: 360 }}
        locale={{ emptyText: "You annotated none of its games." }}
        columns={[
          {
            title: "",
            width: 40,
            render: (_, g) => (
              <Checkbox
                aria-label={`Include ${g.player1Name} vs. ${g.player2Name}`}
                checked={rowOf(g).checked}
                disabled={g.inBroadcast}
                onChange={(e) => edit(g, { checked: e.target.checked })}
              />
            ),
          },
          {
            title: "Game",
            render: (_, g) => (
              <>
                {g.player1Name} vs. {g.player2Name}
                <div className="event-facts">
                  {[
                    g.chapterTitle || `Chapter ${g.chapterNumber}`,
                    g.inBroadcast
                      ? "stays with its broadcast"
                      : elsewhere(g) && `now in ${g.eventName}`,
                  ]
                    .filter(Boolean)
                    .join(" · ")}
                </div>
              </>
            ),
          },
          {
            title: "Round",
            width: 90,
            render: (_, g) => (
              <InputNumber
                size="small"
                aria-label={`Round of ${g.player1Name} vs. ${g.player2Name}`}
                min={1}
                max={200}
                precision={0}
                style={{ width: 64 }}
                disabled={g.inBroadcast}
                value={rowOf(g).round || null}
                onChange={(n) => edit(g, { round: n ?? 0 })}
              />
            ),
          },
        ]}
      />
      <Button
        type="primary"
        onClick={save}
        loading={attach.isPending || link.isPending}
      >
        Link to {props.event.name}
      </Button>
    </Space>
  );
};

// The event of a collection, and for its owner, the way to set it.
export const CollectionEvent = (props: {
  collectionUuid: string;
  isOwner: boolean;
}) => {
  const { data, refetch } = useQuery(getEventOf, {
    collectionUuid: props.collectionUuid,
  });
  const [picking, setPicking] = useState(false);
  const [event, setEvent] = useState<PickedEvent>();
  const unlink = useMutation(linkCollection, {
    onSuccess: () => refetch(),
    onError: (e) => flashError(e),
  });

  if (!data || (!data.slug && !props.isOwner)) return null;
  return (
    <div className="collection-event">
      {data.slug && (
        <>
          Event: <Link to={`/events/${data.slug}`}>{data.name}</Link>{" "}
        </>
      )}
      {props.isOwner && (
        <Space>
          <Button size="small" onClick={() => setPicking(true)}>
            {data.slug ? "Change" : "Link to event"}
          </Button>
          {data.slug && (
            <Button
              size="small"
              loading={unlink.isPending}
              onClick={() =>
                unlink.mutate({ collectionUuid: props.collectionUuid })
              }
            >
              Unlink
            </Button>
          )}
        </Space>
      )}
      <EventPicker
        open={picking}
        onClose={() => setPicking(false)}
        onPick={(e) => {
          setPicking(false);
          setEvent(e);
        }}
      />
      <Modal
        open={!!event}
        title="Link to event"
        onCancel={() => setEvent(undefined)}
        footer={null}
        destroyOnHidden
      >
        {event && (
          <LinkForm
            collectionUuid={props.collectionUuid}
            event={event}
            onDone={() => {
              setEvent(undefined);
              refetch();
            }}
          />
        )}
      </Modal>
    </div>
  );
};
