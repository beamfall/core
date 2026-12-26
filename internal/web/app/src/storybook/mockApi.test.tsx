import "@testing-library/jest-dom/vitest";
import { composeStories } from "@storybook/react-vite";
import { cleanup, render, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it } from "vitest";
import { DirectionProvider } from "@/components/ui/astryx-primitives";
import { TooltipProvider } from "@/components/ui/tooltip";
import { I18nProvider } from "@/lib/i18n";
import * as interactiveStories from "./interactive-states.stories";
import { createStoryMockFetch } from "./mockApi";
import { StoryDataDecorator } from "./StoryDataDecorator";

const composed = composeStories(interactiveStories);

afterEach(() => {
  cleanup();
});

describe("Storybook mockApi & StoryDataDecorator", () => {
  it("handles populated, empty, error, degraded, and loading GraphQL states", async () => {
    const populatedFetch = createStoryMockFetch({ dataState: "populated" });
    const popRes = await populatedFetch("/api/graphql", {
      method: "POST",
      body: JSON.stringify({ query: "query UnmatchedQueue { unmatchedQueue { mediaID } }" }),
    });
    const popJson = (await popRes.json()) as { data: { unmatchedQueue: unknown[] } };
    expect(popJson.data.unmatchedQueue.length).toBeGreaterThan(0);

    // Mutate store via DismissUnmatched
    await populatedFetch("/api/graphql", {
      method: "POST",
      body: JSON.stringify({
        query:
          "mutation DismissUnmatched($mediaID: String!) { dismissUnmatched(mediaID: $mediaID) }",
        variables: { mediaID: "unm-1" },
      }),
    });
    const afterDismiss = await populatedFetch("/api/graphql", {
      method: "POST",
      body: JSON.stringify({ query: "query UnmatchedQueue { unmatchedQueue { mediaID } }" }),
    });
    const afterJson = (await afterDismiss.json()) as {
      data: { unmatchedQueue: { mediaID: string }[] };
    };
    expect(afterJson.data.unmatchedQueue.some((i) => i.mediaID === "unm-1")).toBe(false);

    // Empty state
    const emptyFetch = createStoryMockFetch({ dataState: "empty" });
    const emptyRes = await emptyFetch("/api/graphql", {
      method: "POST",
      body: JSON.stringify({ query: "query UnmatchedQueue { unmatchedQueue { mediaID } }" }),
    });
    const emptyJson = (await emptyRes.json()) as { data: { unmatchedQueue: unknown[] } };
    expect(emptyJson.data.unmatchedQueue).toEqual([]);

    // Error state
    const errorFetch = createStoryMockFetch({ dataState: "error" });
    const errRes = await errorFetch("/api/graphql", {
      method: "POST",
      body: JSON.stringify({ query: "query HostMetrics { hostMetrics { intervalSeconds } }" }),
    });
    const errJson = (await errRes.json()) as { errors: { message: string }[] };
    expect(errJson.errors[0]?.message).toMatch(/Simulated server error/);

    // Degraded state
    const degradedFetch = createStoryMockFetch({ dataState: "degraded" });
    const degRes = await degradedFetch("/api/graphql", {
      method: "POST",
      body: JSON.stringify({
        query: "query Libraries { libraries { id sourceHealth { state } } }",
      }),
    });
    const degJson = (await degRes.json()) as {
      data: { libraries: { sourceHealth?: { state: string } }[] };
    };
    expect(degJson.data.libraries.some((l) => l.sourceHealth?.state === "notAnswering")).toBe(true);

    // Loading state aborts cleanly on signal abort
    const loadingFetch = createStoryMockFetch({ dataState: "loading" });
    const controller = new AbortController();
    const pending = loadingFetch("/api/graphql", {
      method: "POST",
      body: JSON.stringify({ query: "query CurrentSession { currentSession { profileID } }" }),
      signal: controller.signal,
    });
    controller.abort();
    await expect(pending).rejects.toThrow(/aborted/i);
  });

  it("restores original fetch cleanly on unmount", () => {
    const before = globalThis.fetch;
    const { unmount } = render(
      <StoryDataDecorator dataState="populated">
        <div>mounted</div>
      </StoryDataDecorator>,
    );
    expect(globalThis.fetch).not.toBe(before);
    unmount();
    expect(globalThis.fetch).toBe(before);
  });

  it("runs play() interactions on ViewerLibraryMasterDetail and PluginsInteractiveSurface", async () => {
    // waitFor's default 1 s limit covers a whole play() run here, which is too
    // short on a loaded gate host.
    const slow = { timeout: 10_000 };
    const renderStory = (Story: (typeof composed)[keyof typeof composed]) =>
      render(
        <I18nProvider initialLocale="en">
          <DirectionProvider direction="ltr">
            <TooltipProvider>
              <MemoryRouter>
                <Story />
              </MemoryRouter>
            </TooltipProvider>
          </DirectionProvider>
        </I18nProvider>,
      );

    const view1 = renderStory(composed.ViewerLibraryMasterDetail);
    await waitFor(async () => {
      await composed.ViewerLibraryMasterDetail.play?.({
        canvasElement: view1.container,
        globals: { dataState: "populated" },
        parameters: {},
      } as never);
    }, slow);
    cleanup();

    const view2 = renderStory(composed.PluginsInteractiveSurface);
    await waitFor(async () => {
      await composed.PluginsInteractiveSurface.play?.({
        canvasElement: view2.container,
        globals: { dataState: "populated" },
        parameters: {},
      } as never);
    }, slow);
  }, 30_000);
});
