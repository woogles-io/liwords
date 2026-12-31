import React, { useState } from "react";
import {
  Alert,
  Button,
  DatePicker,
  Form,
  Input,
  message,
  Modal,
  Space,
  Spin,
  Tag,
} from "antd";
import type { Dayjs } from "dayjs";
import { flashError, useClient } from "../utils/hooks/connect";
import {
  Candidate,
  IRLEventService,
} from "../gen/api/proto/irl_event_service/irl_event_service_pb";
import {
  EventDetails,
  EventDetailsFields,
  eventDetailsRequest,
} from "./EventDetailsFields";
import { eventDates, PickedEvent, sourceHref, sourceName } from "./events";
import "./events.scss";

type Props = {
  open: boolean;
  title?: string;
  onClose: () => void;
  // Given what was picked. It isn't made into an event here if onKey is set:
  // that is for saying what another event is.
  onPick?: (event: PickedEvent) => void;
  onKey?: (candidate: Candidate) => void;
  // The event this is about, which isn't one to pick.
  notUuid?: string;
};

const CandidateRow = (props: {
  candidate: Candidate;
  disabled: boolean;
  onPick: () => void;
}) => {
  const c = props.candidate;
  const facts = [
    eventDates(c),
    c.location,
    c.numDivisions > 0 &&
      `${c.numDivisions} division${c.numDivisions === 1 ? "" : "s"}`,
    c.numPlayers > 0 && `${c.numPlayers} players`,
  ].filter(Boolean);
  const href = sourceHref(c.url);
  return (
    <li className="event-row">
      <div>
        <strong>{c.name}</strong> {c.lexicon && <Tag>{c.lexicon}</Tag>}
        <div className="event-facts">
          {facts.join(" · ")}
          {" · "}
          {href ? (
            <a href={href} target="_blank" rel="noopener noreferrer">
              {sourceName(c.source)}
            </a>
          ) : (
            sourceName(c.source)
          )}
          {c.eventSlug && " · already on Woogles"}
        </div>
      </div>
      <Button
        size="small"
        type="primary"
        disabled={props.disabled}
        onClick={props.onPick}
        aria-label={`Pick ${c.name}`}
      >
        Pick
      </Button>
    </li>
  );
};

// Finds a real-life event by its date: here, or on the sites that list
// tournaments. Only what is on none of them can be added by hand.
const Picker = (props: Omit<Props, "open" | "title">) => {
  const client = useClient(IRLEventService);
  const [date, setDate] = useState<Dayjs | null>(null);
  const [filter, setFilter] = useState("");
  const [link, setLink] = useState("");
  const [candidates, setCandidates] = useState<Candidate[]>();
  const [unavailable, setUnavailable] = useState<string[]>([]);
  // Every candidate shown, whatever date was being looked at: adding an event
  // by hand says that it is none of them.
  const [seen, setSeen] = useState<Set<string>>(new Set());
  const [busy, setBusy] = useState(false);
  const [byHand, setByHand] = useState(false);
  // How many more events the user can add by hand; undefined for no limit.
  const [byHandLeft, setByHandLeft] = useState<number>();
  const [missed, setMissed] = useState(false);
  const [form] = Form.useForm<EventDetails>();

  const show = (cs: Candidate[]) => {
    setCandidates(cs);
    setSeen((s) => new Set([...s, ...cs.map((c) => c.key)]));
  };

  const run = async (f: () => Promise<void>) => {
    setBusy(true);
    try {
      await f();
    } catch (e) {
      flashError(e);
    } finally {
      setBusy(false);
    }
  };

  const search = (d: Dayjs | null) => {
    setDate(d);
    setByHand(false);
    setMissed(false);
    setCandidates(undefined);
    if (!d) return;
    run(async () => {
      const r = await client.findEvents({ date: d.format("YYYY-MM-DD") });
      setUnavailable(r.unavailable);
      setByHandLeft(r.byHandLeft);
      show(r.candidates);
    });
  };

  const findLink = () =>
    run(async () => {
      const r = await client.findEventByLink({ link });
      setByHand(false);
      setMissed(false);
      setUnavailable([]);
      setFilter("");
      const found = r.candidate;
      if (found && props.notUuid && found.key === `event:${props.notUuid}`) {
        setCandidates(undefined);
        message.info("This event has that link already.");
      } else if (found) {
        show([found]);
      }
    });

  const pick = (candidate: Candidate) => {
    if (props.onKey) {
      props.onKey(candidate);
      return;
    }
    run(async () => {
      const { event } = await client.pickEvent({ key: candidate.key });
      if (event) props.onPick?.(event);
    });
  };

  const add = (vals: EventDetails) =>
    run(async () => {
      const r = await client.createEvent({
        ...eventDetailsRequest(vals),
        dismissedKeys: [...seen],
      });
      if (r.event) {
        props.onPick?.(r.event);
        return;
      }
      // The form stays, under these: adding it again says it is none of them.
      setMissed(true);
      setFilter("");
      show(r.undismissed);
    });

  const words = filter.toLowerCase().split(/\s+/).filter(Boolean);
  // Another event is only what this one is if a site lists it.
  const eligible = candidates?.filter(
    (c) =>
      !(props.notUuid && c.key === `event:${props.notUuid}`) &&
      !(props.onKey && !c.source),
  );
  const matching = eligible?.filter((c) =>
    words.every((w) => c.name.toLowerCase().includes(w)),
  );

  const hidden = eligible?.filter((c) => !matching?.includes(c)) ?? [];

  return (
    <div className="event-picker">
      <Space wrap align="start">
        <DatePicker
          value={date}
          onChange={search}
          disabled={busy}
          placeholder="Date it was played"
          aria-label="Date it was played"
          format="MMM D, YYYY"
        />
        <Input
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
          placeholder="Its name, or part of it"
          aria-label="Its name, or part of it"
          allowClear
        />
      </Space>
      <Space.Compact style={{ width: "100%", marginTop: 8 }}>
        <Input
          value={link}
          onChange={(e) => setLink(e.target.value)}
          onPressEnter={(e) => {
            e.preventDefault();
            if (link.trim()) findLink();
          }}
          placeholder="Or paste its cross-tables, WESPA or Woogles link"
          aria-label="Its cross-tables, WESPA or Woogles link"
        />
        <Button onClick={findLink} disabled={busy || !link.trim()}>
          Find
        </Button>
      </Space.Compact>

      {busy && (
        <div className="event-picker-busy">
          <Spin />
        </div>
      )}
      {unavailable.length > 0 && (
        <Alert
          type="warning"
          showIcon
          message={`Could not read ${unavailable.join(" or ")} just now, so some events may be missing.`}
        />
      )}
      {missed && (
        <Alert
          type="info"
          showIcon
          message="These are on the dates you gave. Pick it if it's one of them. If not, add yours again."
        />
      )}
      {matching && (!byHand || missed) && (
        <>
          {matching.length > 0 ? (
            <ul className="event-rows">
              {matching.map((c) => (
                <CandidateRow
                  key={c.key}
                  candidate={c}
                  disabled={busy}
                  onPick={() => pick(c)}
                />
              ))}
            </ul>
          ) : (
            <p>
              {eligible?.length
                ? "None of the events found have that in their name."
                : "No events found around that date."}
            </p>
          )}
          {!props.onKey && date && !byHand && (
            <Space wrap>
              Not listed?
              <Button
                disabled={busy || byHandLeft === 0}
                onClick={() => {
                  form.setFieldsValue({
                    name: filter.trim(),
                    start: date,
                    end: date,
                  });
                  setByHand(true);
                }}
              >
                {filter.trim() ? `Add "${filter.trim()}"` : "Add it yourself"}
              </Button>
              {byHandLeft === 0 && (
                <span className="event-facts">
                  You have added all the events you can this week. Contact us if
                  you need more.
                </span>
              )}
            </Space>
          )}
        </>
      )}
      {/* Kept while the user looks at what was missed, with what they typed. */}
      <Form
        form={form}
        name="event"
        layout="vertical"
        onFinish={add}
        initialValues={{ kind: "tournament" }}
        style={{ display: byHand ? undefined : "none", marginTop: 16 }}
      >
        {/* Adding it says that it is none of these either. */}
        {!missed && hidden.length > 0 && (
          <p className="event-facts">
            Also found around that date: {hidden.map((c) => c.name).join(", ")}.
          </p>
        )}
        <EventDetailsFields />
        {byHandLeft !== undefined && (
          <p className="event-facts">
            {byHandLeft === 1
              ? "This is the last event you can add yourself this week."
              : `You can add ${byHandLeft} events yourself this week.`}{" "}
            Those picked from the list don&apos;t count.
          </p>
        )}
        <Space>
          <Button onClick={() => form.submit()} type="primary" loading={busy}>
            Add event
          </Button>
          <Button
            onClick={() => {
              setByHand(false);
              setMissed(false);
            }}
          >
            Back to the list
          </Button>
        </Space>
      </Form>
    </div>
  );
};

export const EventPicker = (props: Props) => (
  <Modal
    open={props.open}
    title={props.title ?? "Find the event"}
    onCancel={props.onClose}
    footer={null}
    destroyOnHidden
  >
    <Picker {...props} />
  </Modal>
);
