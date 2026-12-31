import React, { useState } from "react";
import { BroadcastTournamentForm } from "../broadcasts/BroadcastTournamentForm";
import { Button, Modal } from "antd";
import { Link } from "react-router";
import { useQuery } from "@connectrpc/connect-query";
import { getTournamentLinks } from "../gen/api/proto/broadcast_service/broadcast_service-BroadcastService_connectquery";
import { getEvent } from "../gen/api/proto/irl_event_service/irl_event_service-IRLEventService_connectquery";
import { hasPermission, Perm } from "../mod/perms";
import {
  useLoginStateStoreContext,
  useTournamentStoreContext,
} from "../store/store";

// The annotated games of an in-person tournament's event.
export const useAnnotatedGames = (tournamentId: string, irlMode: boolean) => {
  const { data: links } = useQuery(
    getTournamentLinks,
    { tournamentId },
    { enabled: irlMode && !!tournamentId },
  );
  const { data } = useQuery(
    getEvent,
    { slug: links?.eventSlug },
    { enabled: irlMode && !!links?.eventGames },
  );
  return data?.games;
};

// Links from an in-person tournament to its event and, while it is live, its
// broadcast. If it has no broadcast, its directors get a button that makes one.
export const TournamentLinks = (props: { tournamentID: string }) => {
  const { tournamentID } = props;
  const { loginState } = useLoginStateStoreContext();
  const { tournamentContext } = useTournamentStoreContext();
  const [open, setOpen] = useState(false);
  const { data } = useQuery(getTournamentLinks, {
    tournamentId: tournamentID,
  });

  if (!data) return null;
  const { broadcastSlug, broadcastEnded, eventSlug, eventGames } = data;
  // Once it is over, its games are looked for at the event, if it has one.
  const showBroadcast = broadcastSlug && !(broadcastEnded && eventSlug);
  const links = (eventSlug || showBroadcast) && (
    <p>
      {eventSlug && (
        <Link to={`/events/${eventSlug}`}>
          {eventGames ? `Annotated games (${eventGames})` : "Event page"}
        </Link>
      )}
      {eventSlug && showBroadcast && " · "}
      {showBroadcast && (
        <Link to={`/broadcasts/${broadcastSlug}`}>
          {broadcastEnded ? "Broadcast" : "Live broadcast"}
        </Link>
      )}
    </p>
  );
  // A read-only director is listed as "name:readonly", so isn't found.
  const directs =
    tournamentContext.directors.includes(loginState.username) ||
    hasPermission(loginState.permissions, Perm.CanManageTournaments);
  if (broadcastSlug || !directs) {
    return links || null;
  }

  return (
    <>
      {links}
      <Button onClick={() => setOpen(true)} block>
        Broadcast this tournament
      </Button>
      <Modal
        open={open}
        title="Broadcast this tournament"
        onCancel={() => setOpen(false)}
        footer={null}
        destroyOnHidden
      >
        <BroadcastTournamentForm tournamentId={tournamentID} />
      </Modal>
    </>
  );
};
