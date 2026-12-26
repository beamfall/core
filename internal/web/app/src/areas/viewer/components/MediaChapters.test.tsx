import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fetchPlaybackMarkers } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { MediaChapters } from "./MediaChapters";

vi.mock("@/lib/graphql", () => ({ fetchPlaybackMarkers: vi.fn() }));

function mount(playable?: boolean, onPlayAt?: (seconds: number) => void) {
  render(
    <MemoryRouter>
      <I18nProvider initialLocale="en">
        <MediaChapters mediaID="m1" playable={playable} onPlayAt={onPlayAt} />
      </I18nProvider>
    </MemoryRouter>,
  );
}

beforeEach(() => {
  vi.mocked(fetchPlaybackMarkers).mockResolvedValue([
    { startSeconds: 0, segmentKind: "", title: "Opening" },
    { startSeconds: 90, segmentKind: "", title: "Second act" },
  ]);
});
afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("MediaChapters", () => {
  it("links each chapter to the player at its start", async () => {
    mount();
    expect(await screen.findByText("Second act")).toBeInTheDocument();
    expect(screen.getAllByRole("link")).toHaveLength(2);
  });

  it("lists chapters without links when the item is ask-only (CORE-3801)", async () => {
    mount(false);
    expect(await screen.findByText("Second act")).toBeInTheDocument();
    expect(screen.getByText("Opening")).toBeInTheDocument();
    expect(screen.queryAllByRole("link")).toHaveLength(0);
  });
});

it("uses the chosen playback source instead of a local watch link", async () => {
  const play = vi.fn();
  mount(true, play);
  fireEvent.click(await screen.findByText("Second act"));
  expect(play).toHaveBeenCalledWith(90);
  expect(screen.queryByRole("link")).toBeNull();
});
