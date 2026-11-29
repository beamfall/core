import "@testing-library/jest-dom/vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { reasonLabel } from "@/components/assign/matchLabels";
import {
  fetchLibraryHealthIssues,
  fixMatchCurrent,
  fixMatchSources,
  type LibraryHealthIssuePage,
} from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { STRINGS, type StringKey } from "@/strings";
import { audiobookHealthStrings } from "@/strings/audiobook-health";
import { AudiobookHealth } from "./AudiobookHealth";

const events = vi.hoisted(() => ({ receive: (_event: MessageEvent) => {} }));
vi.mock("@/lib/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  subscribeEvents: (receive: (event: MessageEvent) => void) => {
    events.receive = receive;
    return () => {};
  },
}));
vi.mock("@/lib/graphql", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/graphql")>()),
  fetchLibraryHealthIssues: vi.fn(),
  fixMatchCurrent: vi.fn(),
  fixMatchSources: vi.fn(),
}));

const counts = { "missing-cover": 26, unmatched: 4, "scan-refusal": 1, "suspected-split": 2 };
const refusal = "file has a book (album) tag but no positive part ordinal (track) tag";

function renderHealth(locale: "en" | "fr" = "en") {
  render(
    <MemoryRouter>
      <I18nProvider initialLocale={locale}>
        <AudiobookHealth />
      </I18nProvider>
    </MemoryRouter>,
  );
}

beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(fixMatchCurrent).mockResolvedValue(null);
  vi.mocked(fixMatchSources).mockResolvedValue([]);
  vi.mocked(fetchLibraryHealthIssues).mockImplementation(async ({ kind, offset }) => {
    const items: Record<keyof typeof counts, LibraryHealthIssuePage["items"]> = {
      "missing-cover": [
        { id: "missing book", title: offset ? "Page two" : "Missing Book", libraryID: "library" },
      ],
      unmatched: [
        {
          id: "unmatched",
          title: "Unmatched Book",
          libraryID: "library",
          credit: "The Author",
          coverURL: "/api/media/artwork/unmatched/poster?v=2",
        },
      ],
      "scan-refusal": [
        { id: "urec-7", title: "Refused Book", libraryID: "library", reason: refusal },
      ],
      "suspected-split": [{ id: "split", title: "Story Part 1", libraryID: "library" }],
    };
    return { counts, items: items[kind] };
  });
});

it.each([
  ["file has a part ordinal tag but no book (album) tag", "bookHealthRefusalMissingAlbum"],
  [refusal, "bookHealthRefusalMissingTrack"],
  ["untagged file does not start with a positive part number", "bookHealthRefusalMissingNumber"],
  ["untagged file's folder does not name the book", "bookHealthRefusalFolderName"],
  ["folder mixes files with conflicting book (album) tags", "bookHealthRefusalConflictingAlbums"],
] as const)("localizes the parser report %s in every web locale", (reason, key) => {
  for (const locale of Object.keys(
    audiobookHealthStrings,
  ) as (keyof typeof audiobookHealthStrings)[]) {
    const expected = audiobookHealthStrings[locale][key];
    expect(reasonLabel((name: StringKey) => STRINGS[locale][name], reason)).toBe(expected);
    expect(expected).not.toBe(reason);
  }
});

describe("Audiobook Health", () => {
  it("shows all counts and opens each fix for the selected issue", async () => {
    renderHealth();
    expect(await screen.findByRole("button", { name: "Missing cover 26" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(screen.getByRole("link", { name: "Edit artwork" })).toHaveAttribute(
      "href",
      "/manage/items/missing%20book#item-metadata-artwork",
    );

    fireEvent.click(screen.getByRole("button", { name: "Unmatched 4" }));
    const row = (await screen.findByText("Unmatched Book")).closest("tr");
    if (!row) throw new Error("Missing issue row");
    expect(within(row).getByText("The Author")).toBeVisible();
    expect(row.querySelector("img")).toHaveAttribute(
      "src",
      "/api/media/artwork/unmatched/poster?v=2",
    );
    fireEvent.click(within(row).getByRole("button", { name: "Fix match" }));
    expect(await screen.findByRole("dialog")).toBeVisible();
    await waitFor(() => expect(fixMatchSources).toHaveBeenCalledWith("unmatched"));
    fireEvent.keyDown(screen.getByRole("dialog"), { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());

    fireEvent.click(screen.getByRole("button", { name: "Scan refusals 1" }));
    expect(await screen.findByRole("link", { name: "Review refusal" })).toHaveAttribute(
      "href",
      "/manage/unmatched/urec-7",
    );

    fireEvent.click(screen.getByRole("button", { name: "Suspected split 2" }));
    expect(await screen.findByRole("link", { name: "Edit item" })).toHaveAttribute(
      "href",
      "/manage/items/split",
    );
  });

  it("refreshes the current page and every chip after a completed scan", async () => {
    renderHealth();
    fireEvent.click(await screen.findByRole("button", { name: "Next page" }));
    expect(await screen.findByText("Page two")).toBeVisible();
    vi.mocked(fetchLibraryHealthIssues).mockResolvedValueOnce({
      counts: { ...counts, "missing-cover": 25, "scan-refusal": 2 },
      items: [],
    });
    await act(async () => {
      events.receive(new MessageEvent("job.scan-summary"));
    });
    expect(await screen.findByText("No issues on this page.")).toBeVisible();
    expect(screen.getByRole("button", { name: "Scan refusals 2" })).toBeVisible();
    expect(fetchLibraryHealthIssues).toHaveBeenLastCalledWith(
      expect.objectContaining({ offset: 25, kind: "missing-cover" }),
      expect.any(AbortSignal),
    );
    expect(screen.getByRole("button", { name: "Previous page" })).toBeEnabled();
  });

  it("localizes refusal reasons and request errors", async () => {
    renderHealth("fr");
    fireEvent.click(await screen.findByRole("button", { name: "Refus d’analyse 1" }));
    expect(
      await screen.findByText(
        "Le fichier a une étiquette de titre du livre mais aucun numéro de piste positif.",
      ),
    ).toBeVisible();
    expect(screen.queryByText(refusal)).not.toBeInTheDocument();
    vi.mocked(fetchLibraryHealthIssues).mockRejectedValueOnce(new Error("raw failure"));
    fireEvent.click(screen.getByRole("button", { name: "Couverture manquante 26" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Impossible de charger les problèmes des livres audio.",
    );
  });
});
