import { readFileSync } from "fs";
import { resolve } from "path";
import { describe, expect, it, vi } from "vitest";

// Runs public/sw.js (this repository's own file) against a fake service
// worker scope and returns its push handler and the notifications it shows.
const loadWorker = () => {
  const handlers: Record<string, (event: unknown) => void> = {};
  const showNotification = vi.fn(async () => undefined);
  const self = {
    addEventListener: (type: string, fn: (event: unknown) => void) => {
      handlers[type] = fn;
    },
    skipWaiting: () => undefined,
    registration: { showNotification },
  };
  const openWindow = vi.fn(async (path: string) => path);
  const clients = {
    claim: async () => {},
    matchAll: async () => [],
    openWindow,
  };
  const source = readFileSync(resolve(__dirname, "../../public/sw.js"), "utf8");
  new Function("self", "clients", source)(self, clients);
  const push = async (data: object) => {
    let done: Promise<unknown> = Promise.resolve();
    handlers.push({
      data: { json: () => data },
      waitUntil: (p: Promise<unknown>) => {
        done = p;
      },
    });
    await done;
  };
  // Clicks the notification the last push showed.
  const click = async () => {
    const [, options] = showNotification.mock.calls.at(-1) as unknown as [
      string,
      { data: object },
    ];
    let done: Promise<unknown> = Promise.resolve();
    handlers.notificationclick({
      notification: { close: () => undefined, data: options.data },
      waitUntil: (p: Promise<unknown>) => {
        done = p;
      },
    });
    await done;
  };
  return { push, click, showNotification, openWindow };
};

describe("sw.js push", () => {
  it("shows the turn with the deadline in the device's own time", async () => {
    const w = loadWorker();
    const deadline = Date.UTC(2026, 10, 14, 6, 30);
    await w.push({
      gameId: "abc",
      title: "Your turn vs cesar4",
      body: "It's your turn to play",
      deadline,
    });
    const moveBy = new Intl.DateTimeFormat(undefined, {
      month: "short",
      day: "numeric",
      hour: "numeric",
      minute: "2-digit",
      timeZoneName: "short",
    }).format(new Date(deadline));
    expect(w.showNotification).toHaveBeenCalledWith("Your turn vs cesar4", {
      body: `It's your turn to play - move by ${moveBy}`,
      icon: "/logo192.png",
      badge: "/favicon.ico",
      tag: "woogles-turn-abc",
      data: { gameId: "abc" },
    });
  });

  it("shows the turn without a deadline as it is", async () => {
    const w = loadWorker();
    await w.push({ gameId: "abc", title: "t", body: "b" });
    expect(w.showNotification).toHaveBeenCalledWith(
      "t",
      expect.objectContaining({ body: "b" }),
    );
  });

  it("shows nothing for a push that is not a turn", async () => {
    const w = loadWorker();
    await w.push({ nothing: true });
    expect(w.showNotification).not.toHaveBeenCalled();
  });

  it("opens a turn's game when clicked", async () => {
    const w = loadWorker();
    await w.push({ gameId: "abc", title: "t", body: "b" });
    await w.click();
    expect(w.openWindow).toHaveBeenCalledWith("/game/abc");
  });

  it("shows a season start once and opens its league when clicked", async () => {
    const w = loadWorker();
    await w.push({
      gameId: "g2",
      title: "NWL Corres season 12 has started",
      body: "You have 14 games, 7 waiting for your move",
      deadline: 0,
      url: "/leagues/nwl-corres",
    });
    expect(w.showNotification).toHaveBeenCalledWith(
      "NWL Corres season 12 has started",
      expect.objectContaining({
        body: "You have 14 games, 7 waiting for your move",
        tag: "woogles-/leagues/nwl-corres",
        data: { gameId: "g2", url: "/leagues/nwl-corres" },
      }),
    );
    await w.click();
    expect(w.openWindow).toHaveBeenCalledWith("/leagues/nwl-corres");
  });

  it("opens the game, not a url off this site", async () => {
    for (const url of ["https://example.com/x", "//example.com/x", 3]) {
      const w = loadWorker();
      await w.push({ gameId: "abc", title: "t", body: "b", url });
      await w.click();
      expect(w.openWindow).toHaveBeenCalledWith("/game/abc");
    }
  });
});
