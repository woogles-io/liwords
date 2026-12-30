import { useCallback } from "react";
import { flashError, useClient } from "../utils/hooks/connect";
import { IRLEventService } from "../gen/api/proto/irl_event_service/irl_event_service_pb";
import { GamePlace, rememberPlace } from "./events";

// Puts a game of the user's in an event. Resolves to whether it could.
export const useAttachGame = () => {
  const client = useClient(IRLEventService);
  return useCallback(
    async (gameUuid: string, place: GamePlace) => {
      try {
        await client.attachGames({
          eventUuid: place.event.uuid,
          games: [{ gameUuid, division: place.division, round: place.round }],
        });
        rememberPlace(place);
        return true;
      } catch (e) {
        flashError(e);
        return false;
      }
    },
    [client],
  );
};
