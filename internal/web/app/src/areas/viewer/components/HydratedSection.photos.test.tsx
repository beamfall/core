import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Section, SourceItem } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { clearViewerCache } from "@/lib/viewerCache";
import { fetchSectionItems } from "../lib/sections";
import { HydratedSection } from "./HydratedSection";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, subscribeEvents: vi.fn(() => () => {}) };
});

vi.mock("../lib/sections", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../lib/sections")>();
  return { ...actual, fetchSectionItems: vi.fn() };
});

vi.mock("@/lib/graphql", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/graphql")>()),
  fetchMultiItemContainers: vi.fn(async () => new Set<string>()),
}));

vi.mock("@/lib/session", () => ({ useViewerIdentity: () => null }));

// The Photos plugin's home Layout (ADR-0043 §2.5) as the server hands it to
// the viewer: only generic Section kinds and Source vocabulary.
const homeLayout: Section[] = [
  {
    id: "all-photos",
    kind: "grid",
    title: { en: "All Photos" },
    artworkSlot: "thumb",
    source: { kind: "all-items" } as Section["source"],
  },
  {
    id: "albums",
    kind: "grid",
    title: { en: "Albums" },
    artworkSlot: "poster",
    source: { kind: "entity-items", entityKind: "album" } as Section["source"],
  },
  {
    id: "by-location",
    kind: "grid",
    title: { en: "Places" },
    artworkSlot: "poster",
    source: { kind: "entity-items", entityKind: "location" } as Section["source"],
  },
  {
    id: "on-this-day",
    kind: "shelf",
    title: { en: "On This Day" },
    artworkSlot: "thumb",
    source: { kind: "on-this-day" } as Section["source"],
  },
];

const feeds: Record<string, SourceItem[]> = {
  "all-photos": [{ id: "p1", kind: "media", title: "Beach sunset" }],
  albums: [{ id: "a1", kind: "entity", title: "Summer 2025" }],
  "by-location": [{ id: "l1", kind: "entity", title: "Lisbon" }],
  "on-this-day": [{ id: "p2", kind: "media", title: "Birthday party" }],
};

afterEach(() => {
  cleanup();
  vi.mocked(fetchSectionItems).mockReset();
  clearViewerCache();
});

describe("photos browse sections", () => {
  // feature:photos-browse
  it("renders the timeline, album, place and on-this-day sections from the generic renderer", async () => {
    vi.mocked(fetchSectionItems).mockImplementation(async (section) => feeds[section.id] ?? []);
    render(
      <I18nProvider>
        <MemoryRouter>
          {homeLayout.map((section) => (
            <HydratedSection
              key={section.id}
              section={section}
              libraryID="lib-photos"
              entityID=""
            />
          ))}
        </MemoryRouter>
      </I18nProvider>,
    );

    for (const [title, item] of [
      ["All Photos", "Beach sunset"],
      ["Albums", "Summer 2025"],
      ["Places", "Lisbon"],
      ["On This Day", "Birthday party"],
    ]) {
      const list = await screen.findByRole("list", { name: title });
      expect(list).toBeInTheDocument();
      expect(screen.getByRole("link", { name: new RegExp(`^${item}`) })).toBeVisible();
    }
  });

  // feature:photos-browse
  it("hides a Places section when the library has no GPS data (empty source)", async () => {
    vi.mocked(fetchSectionItems).mockResolvedValue([]);
    const { container } = render(
      <I18nProvider>
        <MemoryRouter>
          <HydratedSection section={homeLayout[2]} libraryID="lib-photos" entityID="" />
        </MemoryRouter>
      </I18nProvider>,
    );
    await vi.waitFor(() => expect(container).toBeEmptyDOMElement());
    expect(screen.queryByRole("list", { name: "Places" })).toBeNull();
  });
});
