import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { PasswordReset } from "./password_reset";

// The top bar needs the whole app's stores; it isn't what is tested here.
vi.mock("../navigation/topbar", () => ({ TopBar: () => null }));

const mock = vi.hoisted(() => ({ resetPasswordStep1: vi.fn() }));
vi.mock("../utils/hooks/connect", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../utils/hooks/connect")>()),
  useClient: () => ({ resetPasswordStep1: mock.resetPasswordStep1 }),
}));

beforeEach(() => {
  mock.resetPasswordStep1.mockReset();
});
afterEach(cleanup);

const typeEmail = (email: string) =>
  fireEvent.change(screen.getByLabelText(/email address/i), {
    target: { value: email },
  });

describe("PasswordReset", () => {
  // Each request counts against a per-browser email limit.
  it("sends one reset at a time, however often Submit is clicked", async () => {
    let refuse: (e: Error) => void = () => {};
    mock.resetPasswordStep1.mockImplementation(
      () => new Promise((_, reject) => (refuse = reject)),
    );
    render(<PasswordReset />);
    typeEmail("someone@example.com");
    const button = screen.getByRole("button", { name: /submit/i });

    fireEvent.click(button);
    await waitFor(() =>
      expect(mock.resetPasswordStep1).toHaveBeenCalledTimes(1),
    );
    for (let i = 0; i < 5; i++) fireEvent.click(button);
    fireEvent.submit(button.closest("form")!);
    await new Promise((r) => setTimeout(r, 50));
    expect(mock.resetPasswordStep1).toHaveBeenCalledTimes(1);

    // After a refusal, the person can try again.
    refuse(
      new ConnectError(
        "Too many requests. Try again in 11 minutes.",
        Code.ResourceExhausted,
      ),
    );
    expect(await screen.findByText(/Try again in 11 minutes/)).toBeTruthy();
    fireEvent.click(button);
    await waitFor(() =>
      expect(mock.resetPasswordStep1).toHaveBeenCalledTimes(2),
    );
  });

  it("replaces the form with a check-your-email message once sent", async () => {
    mock.resetPasswordStep1.mockResolvedValue({});
    render(<PasswordReset />);
    typeEmail("someone@example.com");
    fireEvent.click(screen.getByRole("button", { name: /submit/i }));

    expect(await screen.findByText("Check your email")).toBeTruthy();
    expect(screen.getByText(/someone@example\.com/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: /submit/i })).toBeNull();

    // A typo in the address can still be fixed.
    fireEvent.click(
      screen.getByRole("button", { name: /different email address/i }),
    );
    expect(screen.getByRole("button", { name: /submit/i })).toBeTruthy();
  });
});
