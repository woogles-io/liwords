import { useState } from "react";
import { Button, DatePicker, Input, Space, Spin, Tag, Typography } from "antd";
import { Link, useNavigate } from "react-router";
import { useQuery } from "@connectrpc/connect-query";
import { keepPreviousData } from "@tanstack/react-query";
import { listEvents } from "../gen/api/proto/irl_event_service/irl_event_service-IRLEventService_connectquery";
import { hasPermission, Perm } from "../mod/perms";
import { TopBar } from "../navigation/topbar";
import { useLoginStateStoreContext } from "../store/store";
import { EventPicker } from "./EventPicker";
import { eventDates, sourceName } from "./events";
import "./events.scss";

const pageSize = 50;

export const EventsList = () => {
  const [name, setName] = useState("");
  const [fromDate, setFromDate] = useState("");
  const [untilDate, setUntilDate] = useState("");
  const [page, setPage] = useState(0);
  const [picking, setPicking] = useState(false);
  const { loginState } = useLoginStateStoreContext();
  const navigate = useNavigate();
  const canBroadcast =
    loginState.loggedIn &&
    hasPermission(loginState.permissions, Perm.CanCreateBroadcasts);
  const { data, isLoading, error } = useQuery(
    listEvents,
    { name, fromDate, untilDate, limit: pageSize, offset: page * pageSize },
    { placeholderData: keepPreviousData },
  );
  const events = data?.events ?? [];

  return (
    <div>
      <TopBar />
      <div className="events-page">
        <div className="events-heading">
          <Typography.Title level={2}>Events</Typography.Title>
          {loginState.loggedIn && (
            <Button type="primary" onClick={() => setPicking(true)}>
              New event
            </Button>
          )}
        </div>
        <p>
          Real-life tournaments, club nights and casual games, with the games
          people annotated from them.
          {canBroadcast &&
            " To broadcast one, find or add it here first, then choose “Add broadcast” on its page."}
        </p>
        <Space wrap>
          <Input.Search
            onSearch={(v) => {
              setName(v);
              setPage(0);
            }}
            placeholder="Search by name"
            aria-label="Search by name"
            allowClear
            style={{ width: 280 }}
          />
          <DatePicker.RangePicker
            allowEmpty={[true, true]}
            format="MMM D, YYYY"
            placeholder={["Played from", "until"]}
            onChange={(days) => {
              setFromDate(days?.[0]?.format("YYYY-MM-DD") ?? "");
              setUntilDate(days?.[1]?.format("YYYY-MM-DD") ?? "");
              setPage(0);
            }}
          />
        </Space>
        {isLoading && <Spin />}
        {error && <p>{error.message}</p>}
        {data && events.length === 0 && (
          <p>
            No events here match. Events appear once somebody links something to
            them, or adds them.
          </p>
        )}
        <ul className="event-rows">
          {events.map((e) => (
            <li className="event-row" key={e.uuid}>
              <div>
                <Link to={`/events/${e.slug}`}>
                  <strong>{e.name}</strong>
                </Link>{" "}
                {e.lexicon && <Tag>{e.lexicon}</Tag>}
                <div className="event-facts">
                  {[eventDates(e), e.location, sourceName(e.primarySource)]
                    .filter(Boolean)
                    .join(" · ")}
                </div>
              </div>
              <span className="event-facts">
                {e.gameCount} {e.gameCount === 1 ? "game" : "games"}
              </span>
            </li>
          ))}
        </ul>
        {(page > 0 || events.length === pageSize) && (
          <div className="events-heading">
            <Button disabled={page === 0} onClick={() => setPage(page - 1)}>
              Newer
            </Button>
            <Button
              disabled={events.length < pageSize}
              onClick={() => setPage(page + 1)}
            >
              Older
            </Button>
          </div>
        )}
      </div>
      <EventPicker
        open={picking}
        title="New event"
        onClose={() => setPicking(false)}
        onPick={(e) => navigate(`/events/${e.slug}`)}
      />
    </div>
  );
};
