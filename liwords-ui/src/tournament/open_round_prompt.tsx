import { Alert, App, Button } from "antd";
import React, { useState } from "react";
import { TournamentService } from "../gen/api/proto/tournament_service/tournament_service_pb";
import { Division } from "../store/reducers/tournament_reducer";
import {
  isRoundPaired,
  pairingBasisRound,
  roundWaitingToOpen,
} from "../store/selectors/round_selectors";
import { useTournamentStoreContext } from "../store/store";
import { useClient } from "../utils/hooks/connect";
import { flashTournamentError } from "./tournament_error";

type PromptProps = {
  division: Division;
  onOpened: (divisionID: string, round: number) => void;
};

const OpenRoundPrompt = ({ division, onOpened }: PromptProps) => {
  const { tournamentContext } = useTournamentStoreContext();
  const tournamentClient = useClient(TournamentService);
  const { message, notification } = App.useApp();
  const [opening, setOpening] = useState(false);

  const round = roundWaitingToOpen(division);
  if (round === undefined) {
    return null;
  }
  const paired = isRoundPaired(division, round);
  const openRound = async () => {
    setOpening(true);
    try {
      await tournamentClient.startRoundCountdown({
        id: tournamentContext.metadata.id,
        division: division.divisionID,
        round,
      });
      onOpened(division.divisionID, round);
    } catch (e) {
      flashTournamentError(message, notification, e, tournamentContext);
    } finally {
      setOpening(false);
    }
  };
  const scoresIn = `${division.divisionID}: all round ${
    pairingBasisRound(division, round) + 1
  } scores are in.`;

  return (
    <Alert
      type="warning"
      showIcon
      style={{ margin: "12px 16px 0" }}
      message={
        paired
          ? `${scoresIn} Round ${round + 1} is not open yet.`
          : `${scoresIn} Round ${round + 1} can't be opened until everyone is paired.`
      }
      action={
        paired ? (
          <Button
            type="primary"
            size="small"
            style={{ margin: 0 }}
            loading={opening}
            onClick={openRound}
          >
            Open Round {round + 1}
          </Button>
        ) : undefined
      }
    />
  );
};

// OpenRoundPrompts tells a director about every division whose next round is
// only waiting for them, whichever division and round they are looking at.
export const OpenRoundPrompts = (props: {
  onOpened: PromptProps["onOpened"];
}) => {
  const { tournamentContext } = useTournamentStoreContext();
  return (
    <>
      {Object.values(tournamentContext.divisions).map((division) => (
        <OpenRoundPrompt
          key={division.divisionID}
          division={division}
          onOpened={props.onOpened}
        />
      ))}
    </>
  );
};
