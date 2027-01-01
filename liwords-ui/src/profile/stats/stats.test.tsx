import { create } from "@bufbuild/protobuf";
import {
  Code,
  ConnectError,
  createRouterTransport,
  type ConnectRouter,
} from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import { MantineProvider } from "@mantine/core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import React from "react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";
import {
  RatingLineSchema,
  RecordSchema,
  StatsList,
  StatsService,
  Window,
  TotalsSchema,
  type Totals,
} from "../../gen/api/proto/stats_service/stats_service_pb";
import { RatingChange } from "../../gameroom/rating_change";
import { AggregateStatsCard } from "./aggregate_stats";
import { recordText, scoreText, signed, winPercent } from "./format";
import { HeadToHeadCard } from "./head_to_head";
import { mergeLines } from "./rating_chart";
import { PoolDetail } from "./pool_detail";
import { WordSearchCard } from "./word_search";

const show = (ui: React.ReactNode, routes: (r: ConnectRouter) => void) =>
  render(
    <MantineProvider>
      <TransportProvider transport={createRouterTransport(routes)}>
        <QueryClientProvider client={new QueryClient()}>
          <MemoryRouter>{ui}</MemoryRouter>
        </QueryClientProvider>
      </TransportProvider>
    </MantineProvider>,
  );

describe("stats text", () => {
  it("counts a draw as half a win", () => {
    const r = create(RecordSchema, { games: 4, wins: 2, losses: 1, draws: 1 });
    expect(winPercent(r)).toBe("63%");
    expect(recordText(r)).toBe("2–1–1");
    expect(winPercent(create(RecordSchema, {}))).toBe("–");
  });

  it("signs spreads, but not zero", () => {
    expect(signed(12.4)).toBe("+12");
    expect(signed(-12.4)).toBe("-12");
    expect(signed(-0.3)).toBe("0");
  });

  it("keeps negative scores readable", () => {
    expect(scoreText({ score: 400, opponentScore: 350 })).toBe("400–350");
    expect(scoreText({ score: -10, opponentScore: -15 })).toBe("-10 – -15");
  });
});

describe("mergeLines", () => {
  it("puts both systems' days in one list, in order", () => {
    const now = create(RatingLineSchema, {
      points: [
        { date: "2026-12-01", rating: 1500.4 },
        { date: "2026-12-03", rating: 1510 },
      ],
    });
    const old = create(RatingLineSchema, {
      points: [
        { date: "2026-11-01", rating: 1700 },
        { date: "2026-12-01", rating: 1710 },
      ],
    });
    expect(mergeLines(now, old)).toEqual([
      { at: Date.UTC(2026, 10, 1), old: 1700 },
      { at: Date.UTC(2026, 11, 1), old: 1710, current: 1500 },
      { at: Date.UTC(2026, 11, 3), current: 1510 },
    ]);
  });
});

describe("mergeLines before a rating is established", () => {
  it("has a line of its own, which meets the established one", () => {
    const line = create(RatingLineSchema, {
      points: [
        { date: "2026-12-01", rating: 2100, provisional: true },
        { date: "2026-12-02", rating: 1900 },
        { date: "2026-12-03", rating: 1910 },
      ],
    });
    expect(mergeLines(line)).toEqual([
      { at: Date.UTC(2026, 11, 1), early: 2100 },
      { at: Date.UTC(2026, 11, 2), early: 1900, current: 1900 },
      { at: Date.UTC(2026, 11, 3), current: 1910 },
    ]);
  });
});

describe("RatingChange", () => {
  it("asks only when clicked, and shows a bot's rating as fixed", async () => {
    const getGameRatingChange = vi.fn(() => ({
      changes: [
        { player: { userId: "a", username: "ann" }, before: 1900, after: 2000 },
        {
          player: { userId: "b", username: "SomeBot" },
          before: 2050,
          after: 2050,
          fixed: true,
        },
      ],
    }));
    const { container } = show(<RatingChange gameID="g1" />, (r) =>
      r.service(StatsService, { getGameRatingChange }),
    );
    expect(getGameRatingChange).not.toHaveBeenCalled();
    fireEvent.click(screen.getByText("Show rating change"));
    await screen.findByText("2000");
    expect(container.textContent).toContain("ann 1900 → 2000 (+100)");
    expect(container.textContent).toContain("SomeBot 2050 (fixed rating)");
  });

  it("shows a refusal once, without retrying", async () => {
    const getGameRatingChange = vi.fn(() => {
      throw new ConnectError("slow down", Code.ResourceExhausted);
    });
    show(<RatingChange gameID="g1" />, (r) =>
      r.service(StatsService, { getGameRatingChange }),
    );
    fireEvent.click(screen.getByText("Show rating change"));
    await screen.findByText("slow down");
    expect(getGameRatingChange).toHaveBeenCalledTimes(1);
  });
});

describe("AggregateStatsCard", () => {
  const card = (totals?: Totals) =>
    show(
      <AggregateStatsCard totals={totals} />,
      () => {},
    ).container.querySelector(".aggregate-stats")?.textContent;

  it("shows the totals of all rated games", () => {
    const totals = create(TotalsSchema, {
      games: 1598,
      points: BigInt(205923),
    });
    expect(card(totals)).toMatch(
      /^1,598games played.*205,923points scored.*All rated games$/,
    );
  });

  it("is left out without games, or from a server without totals", () => {
    expect(card(create(TotalsSchema, {}))).toBeUndefined();
    expect(card(undefined)).toBeUndefined();
  });
});

describe("HeadToHeadCard", () => {
  const getHeadToHead = vi.fn(
    (req: { username: string; opponentUsername: string }) => ({
      player: { username: req.username },
      opponent: { username: req.opponentUsername },
      record: { games: 3, wins: 2, losses: 1 },
    }),
  );
  const routes = (r: ConnectRouter) =>
    r.service(StatsService, { getHeadToHead });

  it("shows the viewer's record on someone else's profile", async () => {
    show(<HeadToHeadCard viewer="ann" username="Bob" />, routes);
    await screen.findByText("ann vs. Bob");
    expect(screen.getByText("You vs. Bob")).toBeTruthy();
  });

  it("asks nothing on one's own profile until a name is typed", async () => {
    getHeadToHead.mockClear();
    show(<HeadToHeadCard viewer="ann" username="Ann" />, routes);
    expect(getHeadToHead).not.toHaveBeenCalled();
    fireEvent.change(screen.getByLabelText("Opponent's username"), {
      target: { value: " cat " },
    });
    fireEvent.click(screen.getByText("Look up"));
    await screen.findByText("Ann vs. cat");
  });

  it("goes back to the viewer's record when the search is cleared", async () => {
    show(<HeadToHeadCard viewer="ann" username="Bob" />, routes);
    await screen.findByText("ann vs. Bob");
    const input = screen.getByLabelText<HTMLInputElement>(
      "Opponent's username",
    );
    expect(screen.queryByLabelText("Clear the search")).toBeNull();
    fireEvent.change(input, { target: { value: "cat" } });
    fireEvent.click(screen.getByText("Look up"));
    await screen.findByText("Bob vs. cat");
    fireEvent.click(screen.getByLabelText("Clear the search"));
    await screen.findByText("ann vs. Bob");
    expect(screen.queryByText("Bob vs. cat")).toBeNull();
    expect(input.value).toBe("");
    expect(screen.queryByLabelText("Clear the search")).toBeNull();
  });
});

describe("results after a win or a loss", () => {
  const details = (pool: string) =>
    show(
      <PoolDetail
        username="cesar"
        pool={pool}
        statsWindow={Window.ALL_TIME}
        loggedIn={false}
      />,
      ({ service }) => {
        service(StatsService, {
          getRatingHistory: () => ({}),
          getPlayerStats: () => ({
            summary: { record: { games: 20 } },
            afterWin: { games: 6, wins: 3, losses: 3 },
            afterLoss: { games: 10, wins: 5, losses: 5 },
            plays: { plays: 33 },
          }),
        });
      },
    );

  it("say how soon after", async () => {
    details("CSW24.classic.regular");
    expect(await screen.findByText("Within 15 min of a win")).toBeTruthy();
    expect(screen.getByText("Within 15 min of a loss")).toBeTruthy();
  });

  it("are left out for correspondence, where games overlap", async () => {
    details("RD28.classic.corres");
    expect(await screen.findByText("Longest win streak")).toBeTruthy();
    expect(screen.queryByText(/Within 15 min/)).toBeNull();
  });
});

describe("the lists in the details", () => {
  const plays = (from: number, to: number) =>
    Array.from({ length: to - from }, (_, i) => ({
      gameId: `g${from + i}`,
      word: `WORD${from + i}`,
      score: 200 - from - i,
      turnNumber: 1,
    }));

  it("go page by page, fetching more only when needed", async () => {
    const asked: string[] = [];
    let fail = true;
    show(
      <PoolDetail
        username="cesar"
        pool="CSW24.classic.regular"
        statsWindow={Window.LAST_500}
        loggedIn={false}
      />,
      ({ service }) => {
        service(StatsService, {
          getRatingHistory: () => ({}),
          getPlayerStats: () => ({
            summary: { record: { games: 1 } },
            topGames: [{ gameId: "top", score: 500, opponentScore: 300 }],
            plays: { plays: 33, topPlays: plays(0, 5) },
          }),
          getPlayerStatsList: (req) => {
            asked.push(`${StatsList[req.list]} ${req.window} ${req.offset}`);
            if (req.offset === 30 && fail) {
              fail = false;
              throw new ConnectError("too fast", Code.ResourceExhausted);
            }
            // A new game moved the list down by one: g4 comes again.
            return req.offset === 5
              ? { plays: plays(4, 29), nextOffset: 30 }
              : { plays: plays(29, 33) };
          },
        });
      },
    );
    const button = (which: string) =>
      screen.getByLabelText<HTMLButtonElement>(`${which}: Top plays`);
    const words = () =>
      screen.queryAllByText(/^WORD/).map((e) => e.textContent?.split(" ")[0]);
    const page = (from: number, to: number) =>
      plays(from, to).map((p) => p.word);
    await screen.findByText(/WORD4/);
    expect(button("Previous").disabled).toBe(true);
    for (const n of [5, 10, 15, 20]) {
      fireEvent.click(button("Next"));
      await screen.findByText(`${n + 1}–${n + 5}`);
      expect(words()).toEqual(page(n, n + 5));
      expect(asked.length).toBe(1);
    }
    // 29 are here. The next page stays away until it is whole.
    fireEvent.click(button("Next"));
    await screen.findByText(/too fast/);
    expect(words()).toEqual(page(20, 25));
    fireEvent.click(button("Next"));
    await screen.findByText("26–30");
    expect(words()).toEqual(page(25, 30));
    fireEvent.click(button("Next"));
    await screen.findByText("31–33");
    expect(words()).toEqual(page(30, 33));
    expect(button("Next").disabled).toBe(true);
    fireEvent.click(button("Previous"));
    expect(words()).toEqual(page(25, 30));
    // A list that is all here has no arrows.
    expect(screen.getByText("Top games")).toBeTruthy();
    expect(screen.queryByLabelText("Next: Top games")).toBeNull();
    expect(asked).toEqual(
      [5, 30, 30].map((o) => `TOP_PLAYS ${Window.LAST_500} ${o}`),
    );
  });
});

describe("word search", () => {
  it("lists the plays, a page at a time", async () => {
    const asked: string[] = [];
    show(<WordSearchCard viewer="cesar" username="cesar" />, ({ service }) => {
      service(StatsService, {
        searchWord: (req) => {
          asked.push(`${req.word} ${req.username} ${req.cursor}`);
          return req.cursor
            ? {
                plays: [
                  {
                    play: { gameId: "old", word: "[QU]AY", score: 30 },
                    lexicon: "CSW19",
                    phony: true,
                  },
                ],
              }
            : {
                plays: [
                  {
                    play: {
                      gameId: "new",
                      word: "GRIVATION",
                      score: 76,
                      turnNumber: 17,
                    },
                    lexicon: "CSW24",
                  },
                ],
                nextCursor: "more",
              };
        },
      });
    });
    fireEvent.change(screen.getByLabelText("Word"), {
      target: { value: " grivation " },
    });
    fireEvent.click(screen.getByRole("button", { name: "Search" }));
    const link = await screen.findByRole("link", { name: "GRIVATION 76" });
    expect(link.getAttribute("href")).toBe("/game/new?turn=17");
    fireEvent.click(await screen.findByRole("button", { name: "Show more" }));
    await screen.findByRole("link", { name: "[QU]AY 30" });
    expect(screen.getByText(/also made GRIVATION, phony/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
    expect(asked).toEqual(["GRIVATION cesar ", "GRIVATION cesar more"]);

    fireEvent.click(screen.getByLabelText("Clear the search"));
    expect(screen.queryAllByRole("link")).toEqual([]);
    expect(screen.getByLabelText<HTMLInputElement>("Word").value).toBe("");
    expect(asked.length).toBe(2);
  });
});
