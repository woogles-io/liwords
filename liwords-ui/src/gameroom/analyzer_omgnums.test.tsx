import { cleanup, render } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import React from "react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it } from "vitest";
import { Store } from "../store/store";
import { Analyzer, AnalyzerContextProvider } from "./analyzer";

afterEach(cleanup);

it("keeps an OMGNums card's buttons in its header, above the note", () => {
  const { container } = render(
    <MemoryRouter>
      <Store>
        <QueryClientProvider client={new QueryClient()}>
          <AnalyzerContextProvider lexicon="OMGNums" variant="omgnums">
            <Analyzer includeCard />
          </AnalyzerContextProvider>
        </QueryClientProvider>
      </Store>
    </MemoryRouter>,
  );
  expect(
    container.querySelector(".ant-card-extra .analyzer-controls"),
  ).not.toBeNull();
  const body = container.querySelector(".ant-card-body")!;
  expect(body.textContent).toContain("only in Macondo");
  expect(body.querySelector(".analyzer-controls")).toBeNull();
});
