import React, { useState } from "react";
import { Button, Form, Modal } from "antd";
import { Link, useNavigate } from "react-router";
import { useMutation, useQuery } from "@connectrpc/connect-query";
import {
  broadcastTournament,
  getTournamentBroadcast,
} from "../gen/api/proto/broadcast_service/broadcast_service-BroadcastService_connectquery";
import {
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

type BroadcastSettings = { lexicon: string; challengerule: ChallengeRule };

// The broadcast of an in-person tournament: a link to it, or for a director
// who may make one, a button that does. Shows nothing otherwise.
export const TournamentBroadcast = (props: { tournamentID: string }) => {
  const { tournamentID } = props;
  const { loginState } = useLoginStateStoreContext();
  const { tournamentContext } = useTournamentStoreContext();
  const navigate = useNavigate();
  const [open, setOpen] = useState(false);
  const { data } = useQuery(getTournamentBroadcast, {
    tournamentId: tournamentID,
  });
  const make = useMutation(broadcastTournament);
  const pick = useMutation(pickEvent);
  const link = useMutation(linkBroadcast);

  if (!data) return null;
  if (data.slug) {
    return (
      <p>
        <Link to={`/broadcasts/${data.slug}`}>
          Broadcast and annotated games
        </Link>
      </p>
    );
  }
  // A read-only director is listed as "name:readonly", so isn't found.
  const directs =
    tournamentContext.directors.includes(loginState.username) ||
    hasPermission(loginState.permissions, Perm.CanManageTournaments);
  if (
    !directs ||
    !hasPermission(loginState.permissions, Perm.CanCreateBroadcasts)
  ) {
    return null;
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
