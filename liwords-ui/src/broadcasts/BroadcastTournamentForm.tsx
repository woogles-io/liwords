import { Button, Form, Spin } from "antd";
import { useNavigate } from "react-router";
import { useMutation, useQuery } from "@connectrpc/connect-query";
import {
  broadcastTournament,
  getTournamentGameSettings,
} from "../gen/api/proto/broadcast_service/broadcast_service-BroadcastService_connectquery";
import { ChallengeRule } from "../gen/api/proto/vendored/macondo/macondo_pb";
import { ChallengeRulesFormItem } from "../lobby/challenge_rules_form_item";
import { defaultLetterDistribution } from "../lobby/sought_game_interactions";
import { LexiconFormItem } from "../shared/lexicon_display";
import { flashError } from "../utils/hooks/connect";

type Settings = { lexicon: string; challengerule: ChallengeRule };

// Broadcasts an in-person tournament run on Woogles, which needs no feed
// address: its pairings and scores are here.
export const BroadcastTournamentForm = (props: { tournamentId: string }) => {
  const navigate = useNavigate();
  const make = useMutation(broadcastTournament, {
    onSuccess: ({ slug }) => navigate(`/broadcasts/${slug}`),
    onError: (e) => flashError(e),
  });
  // What its divisions play, if they say so and agree.
  const { data: theirs, isLoading } = useQuery(
    getTournamentGameSettings,
    { tournamentId: props.tournamentId },
    { retry: false },
  );
  const onFinish = (vals: Settings) =>
    make.mutate({
      tournamentId: props.tournamentId,
      lexicon: vals.lexicon,
      letterDistribution: defaultLetterDistribution(vals.lexicon),
      challengeRule: vals.challengerule,
    });
  if (isLoading) return <Spin />;
  return (
    <>
      <p>
        This makes a public page where games can be annotated live. Pairings,
        scores and standings come from its tournament on Woogles, whose
        directors direct the broadcast too.
      </p>
      <Form<Settings>
        layout="vertical"
        onFinish={onFinish}
        initialValues={{
          lexicon: theirs?.lexicon || undefined,
          challengerule: theirs?.challengeRule || undefined, // not Void
        }}
      >
        <LexiconFormItem />
        <ChallengeRulesFormItem disabled={false} inPerson />
        <Button type="primary" htmlType="submit" loading={make.isPending}>
          Add broadcast
        </Button>
      </Form>
    </>
  );
};
