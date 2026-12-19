import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { expect, userEvent, waitFor, within } from "storybook/test";
import type { SourceItem } from "@/lib/graphql/types";
import type { PhotoCullScope } from "@/lib/photoCullStore";
import { createBackdropSvgDataUri } from "@/storybook/fixtures";
import type { PhotoCullRatingApi } from "../lib/photoCull";
import { PhotoCullView } from "./PhotoCullView";

// Culling states (CORE-4759) driven through the real view by play() keyboard and pointer
// input. Every story owns an in-memory Storage and rating API, so nothing reaches the
// browser's localStorage or a server.

const meta: Meta = {
  title: "Features/Photo Culling",
};

export default meta;

type Story = StoryObj;

class MemoryStorage implements Storage {
  private readonly data = new Map<string, string>();
  get length() {
    return this.data.size;
  }
  clear() {
    this.data.clear();
  }
  getItem(key: string) {
    return this.data.get(key) ?? null;
  }
  key(index: number) {
    return [...this.data.keys()][index] ?? null;
  }
  removeItem(key: string) {
    this.data.delete(key);
  }
  setItem(key: string, value: string) {
    this.data.set(key, value);
  }
}

const PHOTO_TITLES = [
  "Harbour at First Light",
  "Harbour at First Light (2)",
  "Lighthouse Steps",
  "Gull on the Breakwater",
  "Tide Pools",
  "Evening Ferry",
];

const PHOTOS: SourceItem[] = PHOTO_TITLES.map(
  (title, index) =>
    ({
      id: `story-photo-${index + 1}`,
      kind: "media",
      mediaClass: "image",
      title,
      artworkSlots: { thumb: createBackdropSvgDataUri(title, "", `cull-${index}`) },
    }) as SourceItem,
);

// Server ratings on the 0-10 scale; the view shows half of each as stars.
const SEEDED_RATINGS: Record<string, number> = {
  "story-photo-3": 8,
  "story-photo-5": 4,
};

function storyRatingApi(): PhotoCullRatingApi {
  const ratings = new Map(Object.entries(SEEDED_RATINGS));
  return {
    read: async (mediaID) => ratings.get(mediaID) ?? 0,
    write: async (mediaID, rating) => {
      ratings.set(mediaID, rating);
      return rating;
    },
  };
}

function CullFixture({ libraryID }: { libraryID: string }) {
  // One storage, API and scope per mounted story; the library ID keeps each story's
  // remembered filter apart.
  const [storage] = useState(() => new MemoryStorage());
  const [ratingApi] = useState(storyRatingApi);
  const [scope] = useState<PhotoCullScope>(() => ({
    server: "https://storybook.invalid/",
    profileID: "story-profile",
    libraryID,
    revealed: false,
  }));
  return (
    <div className="mx-auto max-w-5xl">
      <PhotoCullView
        items={PHOTOS}
        scope={scope}
        ratingApi={ratingApi}
        engagementEpoch={0}
        onExit={() => {}}
        storage={storage}
        platform="MacIntel"
      />
    </div>
  );
}

function card(canvasElement: HTMLElement, index: number): HTMLElement {
  const element = canvasElement.querySelector<HTMLElement>(
    `[data-media-id="story-photo-${index}"]`,
  );
  if (!element) throw new Error(`no card story-photo-${index}`);
  return element;
}

function cullContext(canvasElement: HTMLElement): string | undefined {
  return canvasElement.querySelector<HTMLElement>("[data-cull-context]")?.dataset.cullContext;
}

async function waitForGrid(canvasElement: HTMLElement) {
  await waitFor(() => expect(canvasElement.querySelectorAll("[data-media-id]")).toHaveLength(6));
}

/** Selects photos 1 and 2 with the pointer and opens compare with C. */
async function openCompareOfTwo(canvasElement: HTMLElement) {
  await waitForGrid(canvasElement);
  await userEvent.click(card(canvasElement, 1));
  await userEvent.click(card(canvasElement, 2));
  await userEvent.keyboard("c");
  await waitFor(() => expect(cullContext(canvasElement)).toBe("compare"));
}

export const CullingGrid: Story = {
  render: () => <CullFixture libraryID="story-cull-grid" />,
  play: async ({ canvasElement }) => {
    await waitForGrid(canvasElement);
    card(canvasElement, 1).focus();
    // Pick photo 1, reject photo 2, rate photo 4 with four stars.
    await userEvent.keyboard("p{ArrowRight}x{ArrowRight}{ArrowRight}4");
    await waitFor(() => {
      expect(card(canvasElement, 1)).toHaveAttribute("data-flag", "pick");
      expect(card(canvasElement, 2)).toHaveAttribute("data-flag", "reject");
      expect(within(canvasElement).getByTestId("photo-cull-live")).not.toBeEmptyDOMElement();
    });
    // Two photos selected for compare.
    await userEvent.click(card(canvasElement, 3));
    await userEvent.click(card(canvasElement, 4));
    await expect(card(canvasElement, 3)).toHaveAttribute("aria-pressed", "true");
    await expect(card(canvasElement, 4)).toHaveAttribute("aria-pressed", "true");
  },
};

export const CompareLockedZoom: Story = {
  render: () => <CullFixture libraryID="story-cull-compare" />,
  play: async ({ canvasElement }) => {
    await openCompareOfTwo(canvasElement);
    const canvas = within(canvasElement);
    // Locked by default: zooming the focused pane zooms both.
    await userEvent.keyboard("++");
    await waitFor(() => {
      const a = Number(canvas.getByTestId("photo-cull-transform-A").dataset.scale);
      const b = Number(canvas.getByTestId("photo-cull-transform-B").dataset.scale);
      expect(a).toBeGreaterThan(1);
      expect(b).toBe(a);
    });
  },
};

export const CompareLoupeHeld: Story = {
  render: () => <CullFixture libraryID="story-cull-loupe" />,
  play: async ({ canvasElement }) => {
    await openCompareOfTwo(canvasElement);
    // Focus pane B, then hold Option: B shows photo A until the key is released.
    await userEvent.keyboard("{ArrowRight}");
    await userEvent.keyboard("{Alt>}");
    await waitFor(() => {
      expect(cullContext(canvasElement)).toBe("loupe");
      expect(canvasElement.querySelector('[data-pane="B"]')).toHaveAttribute(
        "data-shown",
        "story-photo-1",
      );
    });
  },
};

export const ShortcutSheet: Story = {
  render: () => <CullFixture libraryID="story-cull-sheet" />,
  play: async ({ canvasElement }) => {
    await waitForGrid(canvasElement);
    card(canvasElement, 1).focus();
    await userEvent.keyboard("?");
    // The dialog renders in a portal outside the canvas.
    const page = within(canvasElement.ownerDocument.body);
    const sheet = await page.findByTestId("photo-cull-sheet");
    const keys = [...sheet.querySelectorAll("kbd")].map((kbd) => kbd.textContent);
    // The grid sheet lists only grid keys: compare (C), not lock (L).
    await expect(keys).toContain("C");
    await expect(keys).not.toContain("L");
  },
};
