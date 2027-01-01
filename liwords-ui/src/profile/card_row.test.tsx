import { MantineProvider } from "@mantine/core";
import { fireEvent, render, screen } from "@testing-library/react";
import React from "react";
import { expect, it, vi } from "vitest";
import { CardRow } from "./card_row";

it("offers an arrow only where there are more cards", () => {
  render(
    <MantineProvider>
      <CardRow label="Cards">
        <p>one</p>
        <p>two</p>
      </CardRow>
    </MantineProvider>,
  );
  const list = screen.getByRole("group", { name: "Cards" });
  const scrollBy = vi.fn();
  Object.defineProperties(list, {
    clientWidth: { value: 100 },
    scrollWidth: { value: 250 },
    scrollBy: { value: scrollBy },
  });
  const arrow = (name: string) =>
    screen.queryByRole("button", { name: `Cards: ${name}` });
  fireEvent.scroll(list, { target: { scrollLeft: 0 } });
  expect(arrow("previous")).toBeNull();
  fireEvent.click(arrow("next")!);
  expect(scrollBy).toHaveBeenCalledWith({ left: 100, behavior: "smooth" });

  fireEvent.scroll(list, { target: { scrollLeft: 60 } });
  expect(arrow("previous")).not.toBeNull();
  expect(arrow("next")).not.toBeNull();

  fireEvent.scroll(list, { target: { scrollLeft: 149.5 } });
  expect(arrow("next")).toBeNull();
});
