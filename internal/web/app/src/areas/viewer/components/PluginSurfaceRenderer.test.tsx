import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import { queryPluginSurface } from "@/lib/graphql/pluginSurfaces";
import type { PluginSurfaceQueryResponse } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { PluginSurfaceRenderer } from "./PluginSurfaceRenderer";

vi.mock("@/lib/graphql/pluginSurfaces", () => ({
  queryPluginSurface: vi.fn(),
  invokePluginSurfaceAction: vi.fn(),
}));
afterEach(cleanup);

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
