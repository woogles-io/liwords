import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { AnnouncementsWidget } from "./announcements";

// The tabs' contents are left loading: only which tab is open matters here.
vi.mock("../utils/hooks/connect", () => {
  const pending = () => new Promise(() => {});
  const client = {
    getAnnouncements: pending,
    getAllLeagues: pending,
    getPastTournaments: pending,
    getRecentAndUpcomingTournaments: pending,
  };
  return { useClient: () => client };
});
vi.mock("@connectrpc/connect-query", () => ({
  useQuery: () => ({ data: undefined }),
}));

const open = () =>
  render(
    <MemoryRouter>
      <AnnouncementsWidget />
    </MemoryRouter>,
  );
const selectedTab = () =>
  screen.getByRole("tab", { selected: true }).textContent;

beforeEach(() => localStorage.clear());
afterEach(cleanup);

it("opens on Events until a tab is picked", () => {
  open();
  expect(selectedTab()).toBe("Events");
});

it("opens on the tab last picked", () => {
  open();
  fireEvent.click(screen.getByRole("tab", { name: "Announcements" }));
  expect(selectedTab()).toBe("Announcements");
  cleanup();
  open();
  expect(selectedTab()).toBe("Announcements");
});

it("opens on Events if the saved tab no longer exists", () => {
  localStorage.setItem("lastAnnouncementsWidgetTab", "gone");
  open();
  expect(selectedTab()).toBe("Events");
});
