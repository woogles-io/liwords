import { create } from "@bufbuild/protobuf";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { App } from "antd";
import React, { useEffect, useState } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it } from "vitest";
import { ActionType } from "../actions/actions";
import {
  GameRequestSchema,
  GameRulesSchema,
  RatingMode,
} from "../gen/api/proto/ipc/omgwords_pb";
import { TournamentMetadataSchema } from "../gen/api/proto/tournament_service/tournament_service_pb";
import { ChallengeRule } from "../gen/api/proto/vendored/macondo/macondo_pb";
import { SoughtGame } from "../store/reducers/lobby_reducer";
import { Store, useTournamentStoreContext } from "../store/store";
import { BotTypesEnum } from "./bots";
import { SeekForm } from "./seek_form";
import { sendSeek } from "./sought_game_interactions";

// What the seek form starts with: unrated games, unless the player picked
// rated before and the form saved that. In a club room whose director lets
// players pick, the choices saved by the form are kept, unrated and zero
// overtime included.

type FormProps = React.ComponentProps<typeof SeekForm>;

const lobbySeek: FormProps = {
  id: "open-seek",
  loggedIn: true,
  onFormSubmit: () => {},
  showFriendInput: false,
};

afterEach(() => {
  cleanup();
  localStorage.clear();
  formProps = lobbySeek;
});

let dispatchTournament: ReturnType<
  typeof useTournamentStoreContext
>["dispatchTournamentContext"] = () => {};
let showForm: (show: boolean) => void = () => {};
let formProps = lobbySeek;

// Mounts the form only when told to, because it reads the store and the
// saved choices once, when it mounts.
const Probe = () => {
  const { dispatchTournamentContext } = useTournamentStoreContext();
  const [show, setShow] = useState(false);
  useEffect(() => {
    dispatchTournament = dispatchTournamentContext;
    showForm = setShow;
  }, [dispatchTournamentContext]);
  return show ? <SeekForm {...formProps} /> : null;
};

const renderStore = () =>
  render(
    <MemoryRouter initialEntries={["/"]}>
      <Store>
        <QueryClientProvider client={new QueryClient()}>
          <App>
            <Probe />
          </App>
        </QueryClientProvider>
      </Store>
    </MemoryRouter>,
  );

const openForm = () => {
  act(() => {
    showForm(true);
  });
};

const shownRatingType = () =>
  screen
    .getByLabelText("Rating type")
    .closest(".ant-select")
    ?.querySelector(".ant-select-selection-item")?.textContent;

it("starts on unrated games", () => {
  renderStore();
  openForm();
  expect(shownRatingType()).toBe("Unrated");
});

it("keeps rated when the player picked it before", () => {
  localStorage.setItem("lastSeekForm", JSON.stringify({ rated: true }));
  renderStore();
  openForm();
  expect(shownRatingType()).toBe("Rated");
});

it("keeps saved unrated, shortest time and no overtime in a club", () => {
  localStorage.setItem(
    "lastMatchForm",
    JSON.stringify({
      extratime: 0,
      incOrOT: "overtime",
      initialtimeslider: 0,
      rated: false,
    }),
  );
  renderStore();
  act(() => {
    dispatchTournament({
      actionType: ActionType.SetTourneyMetadata,
      payload: {
        directors: [],
        metadata: create(TournamentMetadataSchema, {
          id: "club",
          defaultClubSettings: create(GameRequestSchema, {
            challengeRule: ChallengeRule.FIVE_POINT,
            initialTimeSeconds: 1200,
            lexicon: "CSW24",
            maxOvertimeMinutes: 1,
            ratingMode: RatingMode.RATED,
            rules: create(GameRulesSchema, { variantName: "classic" }),
          }),
          freeformClubSettingFields: ["rating_mode", "time"],
        }),
      },
    });
  });
  formProps = {
    ...lobbySeek,
    id: "match-seek",
    showFriendInput: true,
    tournamentID: "club",
  };
  openForm();
  expect(shownRatingType()).toBe("Unrated");
  expect(screen.getByLabelText("Overtime")).toHaveValue("0");
  expect(screen.getByRole("slider")).toHaveAttribute("aria-valuenow", "0");
});

it("sends Void for a bot that only plays Void", async () => {
  let sent: SoughtGame | undefined;
  formProps = {
    id: "bot-seek",
    loggedIn: true,
    onFormSubmit: (g) => {
      sent = g;
    },
    showFriendInput: false,
    vsBot: true,
  };
  renderStore();
  openForm();
  await act(async () => {
    fireEvent.submit(document.getElementById("bot-seek")!);
  });
  await waitFor(() => expect(sent).toBeDefined());
  // BeginnerBot, the default bot, plays Void only, so the form hides the
  // challenge rule; the seek must still carry one to be encoded.
  expect(sent!.botType).toBe(BotTypesEnum.BEGINNER);
  expect(sent!.challengeRule).toBe(ChallengeRule.VOID);
  expect(() => sendSeek(sent!, () => {})).not.toThrow();
});

// Picks an option of a select by its label, as a click does.
const pick = async (label: string, option: string) => {
  const select = screen.getByLabelText(label);
  fireEvent.mouseDown(select);
  const found = await waitFor(() => {
    const el = Array.from(
      document.querySelectorAll(
        ".ant-select-dropdown:not(.ant-select-dropdown-hidden) .ant-select-item-option",
      ),
    ).find((o) => o.textContent?.trim() === option);
    expect(el).toBeDefined();
    return el!;
  });
  await act(async () => {
    fireEvent.click(found);
  });
};

it("plays OMGNums against HastyBot, and goes back to the bot picked", async () => {
  let sent: SoughtGame | undefined;
  formProps = {
    id: "bot-seek",
    loggedIn: true,
    onFormSubmit: (g) => {
      sent = g;
    },
    showFriendInput: false,
    vsBot: true,
  };
  localStorage.setItem(
    "lastBotForm",
    JSON.stringify({ lexicon: "NWL23", botType: BotTypesEnum.EXPERT }),
  );
  renderStore();
  openForm();
  const submit = async () => {
    sent = undefined;
    await act(async () => {
      fireEvent.submit(document.getElementById("bot-seek")!);
    });
    await waitFor(() => expect(sent).toBeDefined());
    return sent!;
  };

  await pick("Game type", "OMGNums");
  expect(screen.getByText(/memory of Amnuay Ploysangngam/)).toBeVisible();
  expect(await submit()).toMatchObject({
    variant: "omgnums",
    lexicon: "OMGNums",
    botType: BotTypesEnum.MASTER,
  });

  await pick("Game type", "Classic");
  expect(screen.queryByText(/Amnuay Ploysangngam/)).toBeNull();
  expect(await submit()).toMatchObject({
    variant: "classic",
    lexicon: "NWL23",
    botType: BotTypesEnum.EXPERT,
  });
});

it("doesn't bring a saved OMGNums game to a club with its own lexicon", async () => {
  localStorage.setItem(
    "lastMatchForm",
    JSON.stringify({ variant: "omgnums", lexicon: "OMGNums" }),
  );
  let sent: SoughtGame | undefined;
  renderStore();
  act(() => {
    dispatchTournament({
      actionType: ActionType.SetTourneyMetadata,
      payload: {
        directors: [],
        metadata: create(TournamentMetadataSchema, {
          id: "club",
          defaultClubSettings: create(GameRequestSchema, {
            challengeRule: ChallengeRule.FIVE_POINT,
            initialTimeSeconds: 1200,
            lexicon: "NWL23",
            maxOvertimeMinutes: 1,
            ratingMode: RatingMode.RATED,
            rules: create(GameRulesSchema, { variantName: "classic" }),
          }),
          freeformClubSettingFields: ["variant_name"],
        }),
      },
    });
  });
  formProps = {
    ...lobbySeek,
    id: "match-seek",
    onFormSubmit: (g) => {
      sent = g;
    },
    tournamentID: "club",
  };
  openForm();
  await act(async () => {
    fireEvent.submit(document.getElementById("match-seek")!);
  });
  await waitFor(() => expect(sent).toBeDefined());
  expect(sent).toMatchObject({ variant: "classic", lexicon: "NWL23" });
});
