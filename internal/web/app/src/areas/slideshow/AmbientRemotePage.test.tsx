import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { graphql, subscribeEvents } from "@/lib/api";
import { I18nProvider } from "@/lib/i18n";
import { AmbientRemotePage } from "./AmbientRemotePage";

let emit: (event: MessageEvent) => void = () => {};
vi.mock("@/lib/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  subscribeEvents: vi.fn((onEvent: (event: MessageEvent) => void) => {
    emit = onEvent;
    return () => {};
  }),
  graphql: vi.fn(async () => ({ transitionGroup: { item: "m2", presentAtMS: 0 } })),
}));
vi.mock("@/lib/graphql/viewer", () => ({
  fetchMedia: vi.fn(async (id: string) => ({ id, title: `Photo ${id}`, artworkSlots: {} })),
}));

function renderRemote() {
  return render(
    <I18nProvider>
      <MemoryRouter initialEntries={["/ambient-remote"]}>
        <Routes>
          <Route path="/ambient-remote" element={<AmbientRemotePage />} />
          <Route path="/view/*" element={<p>viewer open</p>} />
        </Routes>
      </MemoryRouter>
    </I18nProvider>,
  );
}

const slideEvent = (payload: Record<string, unknown>) =>
  ({ type: "group.sync", data: JSON.stringify({ payload }) }) as MessageEvent;

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("AmbientRemotePage", () => {
  it("waits for a slideshow, then drives it", async () => {
    renderRemote();
    expect(subscribeEvents).toHaveBeenCalled();
    expect(screen.getByText(/Start a slideshow/)).toBeInTheDocument();
    emit(
      slideEvent({
        groupID: "g1",
        signal: "transition",
        slides: true,
        item: "m1",
        intervalMS: 600000,
        presentAtMS: Date.now(),
      }),
    );
    expect(await screen.findByText("Photo m1")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Skip" }));
    await waitFor(() =>
      expect(graphql).toHaveBeenCalledWith(expect.stringContaining("slideAction"), {
        groupID: "g1",
        slideAction: "next",
        item: "",
      }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Hide from Ambient" }));
    await waitFor(() =>
      expect(graphql).toHaveBeenCalledWith(
        expect.any(String),
        expect.objectContaining({ slideAction: "hide" }),
      ),
    );
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Open on this device" })).toBeEnabled(),
    );
    fireEvent.click(screen.getByRole("button", { name: "Open on this device" }));
    expect(await screen.findByText("viewer open")).toBeInTheDocument();
  });
});
