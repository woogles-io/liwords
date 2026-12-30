import { useEffect, useState } from "react";
import { App, Button, Form, Modal, Space, Spin, Tag, Typography } from "antd";
import { dayjs } from "../utils/datetime";
import { Link, useNavigate, useParams } from "react-router";
import { useMutation, useQuery } from "@connectrpc/connect-query";
import {
  getEvent,
  matchEvent,
  mergeEvents,
  updateEvent,
} from "../gen/api/proto/irl_event_service/irl_event_service-IRLEventService_connectquery";
import type {
  EventGame,
  IRLEvent,
} from "../gen/api/proto/irl_event_service/irl_event_service_pb";
import { TopBar } from "../navigation/topbar";
import { flashError } from "../utils/hooks/connect";
import {
  EventDetails,
  EventDetailsFields,
  eventDetailsRequest,
  eventKinds,
} from "./EventDetailsFields";
import { EventPicker } from "./EventPicker";
import {
  eventDates,
  groupVersions,
  matchEffect,
  sourceHref,
  sourceName,
} from "./events";
import { LinkYourCollection } from "./LinkCollection";
import { useLoginStateStoreContext } from "../store/store";
import "./events.scss";

const EditModal = (props: {
  event: IRLEvent;
  open: boolean;
  onClose: () => void;
  onSaved: () => void;
}) => {
  const e = props.event;
  const update = useMutation(updateEvent, {
    onSuccess: props.onSaved,
    onError: (e) => flashError(e),
  });
  return (
    <Modal
      open={props.open}
      title="Edit event"
      onCancel={props.onClose}
      footer={null}
      destroyOnHidden
    >
      <Form<EventDetails>
        name="event"
        layout="vertical"
        initialValues={{
          name: e.name,
          kind: e.kind,
          start: dayjs(e.startDate),
          end: dayjs(e.endDate),
          location: e.location,
          lexicon: e.lexicon,
        }}
        onFinish={(vals) =>
          update.mutate({ eventUuid: e.uuid, ...eventDetailsRequest(vals) })
        }
      >
        <EventDetailsFields />
        <Button type="primary" htmlType="submit" loading={update.isPending}>
          Save
        </Button>
      </Form>
    </Modal>
  );
};

const Annotation = ({ game, label }: { game: EventGame; label: string }) => (
  <>
    <Link to={`/anno/${game.gameUuid}`}>{label}</Link>
    <span className="event-facts">
      {" "}
      by {game.annotatorUsername}
      {game.inBroadcast && " · broadcast"}
      {!game.done && " · in progress"}
    </span>
  </>
);

// One real game: its first annotation, then others' of the same game.
const GameRow = ({ versions }: { versions: EventGame[] }) => {
  const [g, ...others] = versions;
  const score = g.done ? ` ${g.player1Score}–${g.player2Score} ` : " vs. ";
  return (
    <li className="event-row">
      <div>
        <Annotation
          game={g}
          label={`${g.player1Name}${score}${g.player2Name}`}
        />
        {others.map((o, i) => (
          <div key={o.gameUuid} className="event-facts">
            <Annotation game={o} label={`Another annotation (${i + 2})`} />
          </div>
        ))}
      </div>
      {g.tableNumber > 0 && (
        <span className="event-facts">Table {g.tableNumber}</span>
      )}
    </li>
  );
};

const Games = ({ games }: { games: EventGame[] }) => {
  // They come sorted by division and round.
  const sections = new Map<string, EventGame[][]>();
  groupVersions(games).forEach((versions) => {
    const { division, round } = versions[0];
    const title =
      [
        division &&
          (/^\S{1,2}$/.test(division) ? `Division ${division}` : division),
        round > 0 && `Round ${round}`,
      ]
        .filter(Boolean)
        .join(", ") || "Other games";
    sections.set(title, [...(sections.get(title) ?? []), versions]);
  });
  return (
    <>
      {[...sections].map(([title, rows]) => (
        <section key={title}>
          <Typography.Title level={5}>{title}</Typography.Title>
          <ul className="event-rows">
            {rows.map((versions) => (
              <GameRow key={versions[0].gameUuid} versions={versions} />
            ))}
          </ul>
        </section>
      ))}
    </>
  );
};

export const EventPage = () => {
  const { slug = "" } = useParams();
  const navigate = useNavigate();
  const { modal } = App.useApp();
  const { loginState } = useLoginStateStoreContext();
  const { data, error, refetch } = useQuery(getEvent, { slug });
  const [dialog, setDialog] = useState<"edit" | "match" | "merge">();

  const goTo = (event?: IRLEvent) => {
    setDialog(undefined);
    if (event && event.slug !== slug) navigate(`/events/${event.slug}`);
    else refetch();
  };
  const match = useMutation(matchEvent, {
    onSuccess: (r) => goTo(r.event),
    onError: (e) => flashError(e),
  });
  const merge = useMutation(mergeEvents, {
    onSuccess: (r) => goTo(r.event),
    onError: (e) => flashError(e),
  });

  // An event merged into another is answered with that one.
  const event = data?.event;
  useEffect(() => {
    if (event && event.slug.toLowerCase() !== slug.toLowerCase()) {
      navigate(`/events/${event.slug}`, { replace: true });
    }
  }, [event, slug, navigate]);

  if (!event) {
    return (
      <div>
        <TopBar />
        <div className="events-page">
          {error ? (
            <p>
              {error.rawMessage}. <Link to="/events">See all events</Link>
            </p>
          ) : (
            <Spin />
          )}
        </div>
      </div>
    );
  }

  const kind = eventKinds.find((k) => k.value === event.kind)?.label;
  return (
    <div>
      <TopBar />
      <div className="events-page">
        <Typography.Title level={2}>{event.name}</Typography.Title>
        <p>
          {[kind, eventDates(event), event.location]
            .filter(Boolean)
            .join(" · ")}{" "}
          {event.lexicon && <Tag>{event.lexicon}</Tag>}
        </p>
        <p className="event-facts">
          {data.sources.length > 0 ? "From " : "Added by "}
          {data.sources.length > 0
            ? data.sources.map((s, i) => {
                const href = sourceHref(s.url);
                return (
                  <span key={s.source + s.url}>
                    {i > 0 && ", "}
                    {href ? (
                      <a href={href} target="_blank" rel="noopener noreferrer">
                        {sourceName(s.source)}
                      </a>
                    ) : s.url.startsWith("/") ? (
                      <Link to={s.url}>{sourceName(s.source)}</Link>
                    ) : (
                      sourceName(s.source)
                    )}
                  </span>
                );
              })
            : event.creatorUsername || "Woogles"}
        </p>
        {(data.canEdit || data.canMatch || data.canMerge) && (
          <Space wrap style={{ marginBottom: 16 }}>
            {data.canEdit && (
              <Button onClick={() => setDialog("edit")}>Edit</Button>
            )}
            {data.canMatch && (
              <Button onClick={() => setDialog("match")}>
                Match to a listed tournament
              </Button>
            )}
            {data.canMerge && (
              <Button onClick={() => setDialog("merge")}>
                Merge into another event
              </Button>
            )}
          </Space>
        )}

        {data.broadcasts.length > 0 && (
          <section className="event-links">
            <Typography.Title level={4}>Broadcasts</Typography.Title>
            <ul>
              {data.broadcasts.map((b) => (
                <li key={b.slug}>
                  <Link to={`/broadcasts/${b.slug}`}>{b.name}</Link>
                </li>
              ))}
            </ul>
          </section>
        )}
        <Typography.Title level={4}>Annotated games</Typography.Title>
        {data.games.length === 0 && (
          <p>
            None yet. To add yours, open it in the{" "}
            <Link to="/editor">editor</Link> and set its event.
          </p>
        )}
        <Games games={data.games} />
        {data.collections.length > 0 && (
          <section className="event-links">
            <Typography.Title level={4}>Collections</Typography.Title>
            <ul>
              {data.collections.map((c) => (
                <li key={c.uuid}>
                  <Link to={`/collections/${c.uuid}`}>{c.title}</Link>
                  <span className="event-facts"> by {c.creatorUsername}</span>
                </li>
              ))}
            </ul>
          </section>
        )}
        {loginState.loggedIn && (
          <LinkYourCollection event={event} onDone={() => refetch()} />
        )}
      </div>

      <EditModal
        event={event}
        open={dialog === "edit"}
        onClose={() => setDialog(undefined)}
        onSaved={() => goTo()}
      />
      <EventPicker
        open={dialog === "match"}
        title="Which listed tournament is it?"
        onClose={() => setDialog(undefined)}
        notUuid={event.uuid}
        onKey={(listing) =>
          modal.confirm({
            title: `Match to ${listing.name}?`,
            content: matchEffect(event.primarySource, listing),
            okText: "Match",
            onOk: () =>
              match.mutateAsync({ eventUuid: event.uuid, key: listing.key }),
          })
        }
      />
      <EventPicker
        open={dialog === "merge"}
        title="Merge into which event?"
        notUuid={event.uuid}
        onClose={() => setDialog(undefined)}
        onPick={(into) =>
          modal.confirm({
            title: `Merge into ${into.name}?`,
            content:
              "Its games, broadcasts and collections move there. This can't be undone.",
            okText: "Merge",
            onOk: () =>
              merge.mutateAsync({ fromUuid: event.uuid, intoUuid: into.uuid }),
          })
        }
      />
    </div>
  );
};
