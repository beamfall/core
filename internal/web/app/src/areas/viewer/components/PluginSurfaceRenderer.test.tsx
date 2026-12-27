import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import { invokePluginSurfaceAction, queryPluginSurface } from "@/lib/graphql/pluginSurfaces";
import type { PluginSurfaceQueryResponse } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { PluginSurfaceRenderer } from "./PluginSurfaceRenderer";

vi.mock("@/lib/graphql/pluginSurfaces", () => ({
  queryPluginSurface: vi.fn(),
  invokePluginSurfaceAction: vi.fn(),
}));
afterEach(() => {
  cleanup();
  vi.resetAllMocks();
});

it("does not resurrect previous actions during a failed filter retry", async () => {
  let finish!: (data: PluginSurfaceQueryResponse) => void;
  const retry = new Promise<PluginSurfaceQueryResponse>((resolve) => {
    finish = resolve;
  });
  vi.mocked(queryPluginSurface)
    .mockResolvedValueOnce({
      filters: [
        { id: "open", label: "Open" },
        { id: "done", label: "Completed" },
      ],
      items: [
        { id: "one", title: "Earlier item", actions: [{ id: "accept", label: "Accept item" }] },
      ],
    })
    .mockRejectedValueOnce(new Error("unavailable"))
    .mockReturnValueOnce(retry);
  mount();
  expect(await screen.findByRole("button", { name: "Accept item" })).toBeEnabled();
  fireEvent.click(screen.getByRole("button", { name: "Completed" }));
  fireEvent.click(await screen.findByRole("button", { name: /try again/i }));
  expect(queryPluginSurface).toHaveBeenLastCalledWith(expect.objectContaining({ filter: "done" }));
  expect(screen.getByRole("button", { name: "Open" })).toBeEnabled();
  expect(screen.queryByText("Earlier item")).toBeNull();
  expect(screen.queryByRole("button", { name: "Accept item" })).toBeNull();
  finish({ items: [{ id: "two", title: "New result" }] });
  expect(await screen.findByText("New result")).toBeVisible();
});

function mount() {
  render(
    <I18nProvider>
      <MemoryRouter>
        <PluginSurfaceRenderer
          surface={{
            pluginID: "sample",
            surfaceID: "queue",
            placement: "workflow",
            title: "Queue",
            healthy: true,
            adminOnly: false,
            searchable: false,
          }}
        />
      </MemoryRouter>
    </I18nProvider>,
  );
}
const previous = {
  filters: [
    { id: "all", label: "All" },
    { id: "done", label: "Completed" },
  ],
  items: [{ id: "a", title: "Earlier", actions: [{ id: "accept", label: "Accept item" }] }],
};
it("refreshes the new filter after a pending action commits", async () => {
  let commit!: (value: { ok: boolean; refresh: boolean }) => void;
  vi.mocked(invokePluginSurfaceAction).mockReturnValueOnce(
    new Promise((resolve) => {
      commit = resolve;
    }),
  );
  vi.mocked(queryPluginSurface)
    .mockResolvedValueOnce(previous)
    .mockResolvedValueOnce({ items: [{ id: "b", title: "In flight" }] })
    .mockResolvedValueOnce({ items: [{ id: "c", title: "Current result" }] });
  mount();
  fireEvent.click(await screen.findByRole("button", { name: "Accept item" }));
  fireEvent.click(screen.getByRole("button", { name: "Completed" }));
  expect(await screen.findByText("In flight")).toBeVisible();
  commit({ ok: true, refresh: true });
  expect(await screen.findByText("Current result")).toBeVisible();
  expect(queryPluginSurface).toHaveBeenLastCalledWith(expect.objectContaining({ filter: "done" }));
});
it("puts keyboard focus back on the matching command after a refresh", async () => {
  vi.mocked(queryPluginSurface).mockResolvedValue(previous);
  vi.mocked(invokePluginSurfaceAction).mockResolvedValueOnce({ ok: true, refresh: true });
  mount();
  const trigger = await screen.findByRole("button", { name: "Accept item" });
  trigger.focus();
  fireEvent.click(trigger);
  await waitFor(() => expect(queryPluginSurface).toHaveBeenCalledTimes(2));
  await waitFor(() => expect(screen.getByRole("button", { name: "Accept item" })).toHaveFocus());
});

it("forwards mediaID and entityID to query and action mutations", async () => {
  vi.mocked(queryPluginSurface).mockResolvedValue({
    items: [{ id: "row-1", title: "Companion note", actions: [{ id: "pin", label: "Pin note" }] }],
  });
  vi.mocked(invokePluginSurfaceAction).mockResolvedValueOnce({ ok: true, refresh: false });
  render(
    <I18nProvider>
      <MemoryRouter>
        <PluginSurfaceRenderer
          surface={{
            pluginID: "sample",
            surfaceID: "detail",
            placement: "entity-detail",
            title: "Detail companion",
            healthy: true,
            adminOnly: false,
            searchable: false,
          }}
          mediaID="media-42"
          entityID="entity-7"
        />
      </MemoryRouter>
    </I18nProvider>,
  );
  const button = await screen.findByRole("button", { name: "Pin note" });
  expect(queryPluginSurface).toHaveBeenCalledWith(
    expect.objectContaining({
      pluginID: "sample",
      surfaceID: "detail",
      mediaID: "media-42",
      entityID: "entity-7",
    }),
  );
  fireEvent.click(button);
  await waitFor(() =>
    expect(invokePluginSurfaceAction).toHaveBeenCalledWith(
      expect.objectContaining({
        pluginID: "sample",
        surfaceID: "detail",
        actionID: "pin",
        mediaID: "media-42",
        entityID: "entity-7",
      }),
    ),
  );
});
