import React, { useState } from "react";
import { Button, Form, Modal } from "antd";
import { Link, useNavigate } from "react-router";
import { useMutation, useQuery } from "@connectrpc/connect-query";
import {
  broadcastTournament,
  getTournamentLinks,
} from "../gen/api/proto/broadcast_service/broadcast_service-BroadcastService_connectquery";
import {
  getEvent,
  linkBroadcast,
  pickEvent,
} from "../gen/api/proto/irl_event_service/irl_event_service-IRLEventService_connectquery";
import { ChallengeRule } from "../gen/api/proto/vendored/macondo/macondo_pb";
import { ChallengeRulesFormItem } from "../lobby/challenge_rules_form_item";
import { defaultLetterDistribution } from "../lobby/sought_game_interactions";
import { hasPermission, Perm } from "../mod/perms";
import { LexiconFormItem } from "../shared/lexicon_display";
import {
  useLoginStateStoreContext,
  useTournamentStoreContext,
} from "../store/store";
import { flashError } from "../utils/hooks/connect";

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

type BroadcastSettings = { lexicon: string; challengerule: ChallengeRule };

// Links from an in-person tournament to its event and, while it is live, its
// broadcast. If it has no broadcast, a director who may make one gets a button
// that does.
export const TournamentLinks = (props: { tournamentID: string }) => {
  const { tournamentID } = props;
  const { loginState } = useLoginStateStoreContext();
  const { tournamentContext } = useTournamentStoreContext();
  const navigate = useNavigate();
  const [open, setOpen] = useState(false);
  const { data } = useQuery(getTournamentLinks, {
    tournamentId: tournamentID,
  });
  const make = useMutation(broadcastTournament);
  const pick = useMutation(pickEvent);
  const link = useMutation(linkBroadcast);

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
  if (
    broadcastSlug ||
    !directs ||
    !hasPermission(loginState.permissions, Perm.CanCreateBroadcasts)
  ) {
    return links || null;
  }

  const onFinish = async (vals: BroadcastSettings) => {
    try {
      const { slug } = await make.mutateAsync({
        tournamentId: tournamentID,
        lexicon: vals.lexicon,
        letterDistribution: defaultLetterDistribution(vals.lexicon),
        challengeRule: vals.challengerule,
      });
      try {
        const { event } = await pick.mutateAsync({
          key: `woogles_tournament:${tournamentID}`,
        });
        await link.mutateAsync({
          broadcastSlug: slug,
          eventUuid: event?.uuid ?? "",
        });
      } catch (e) {
        flashError(e); // the broadcast's page asks for its event again
      }
      navigate(`/broadcasts/${slug}`);
    } catch (e) {
      flashError(e);
    }
  };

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
        <p>
          This makes a public page where games can be annotated live. Pairings,
          scores and standings come from this tournament, and its directors
          direct the broadcast too.
        </p>
        <Form
          layout="vertical"
          onFinish={onFinish}
          initialValues={{ challengerule: ChallengeRule.VOID }}
        >
          <LexiconFormItem />
          <ChallengeRulesFormItem disabled={false} />
          <Button
            type="primary"
            htmlType="submit"
            loading={make.isPending || pick.isPending || link.isPending}
          >
            Create broadcast
          </Button>
        </Form>
      </Modal>
    </>
  );
};
