import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { clearViewerCache } from "@/lib/viewerCache";
import { fetchPlaces } from "../lib/places";
import { LibraryPlaces } from "./LibraryPlaces";

vi.mock("@/lib/session", () => ({ useViewerIdentity: () => "viewer-a" }));
vi.mock("../lib/places", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../lib/places")>()),
  fetchPlaces: vi.fn(),
  placeCover: vi.fn(async () => ""),
}));

const item = (id: string, title: string, mediaCount: number) =>
  ({ id, title, mediaCount }) as Awaited<ReturnType<typeof fetchPlaces>>[number];

function renderPlaces() {
  return render(
    <I18nProvider>
      <MemoryRouter>
        <LibraryPlaces libraryID="lib-p" />
      </MemoryRouter>
    </I18nProvider>,
  );
}

afterEach(() => {
  cleanup();
  clearViewerCache();
  vi.mocked(fetchPlaces).mockReset();
});

describe("LibraryPlaces (CORE-2993)", () => {
  it("lists places by country, then city, with counts, and hides empty places", async () => {
    vi.mocked(fetchPlaces).mockResolvedValue([
      item("p1", "Paris, France", 2),
      item("p2", "Lyon, France", 1),
      item("p3", "Nice, France", 0),
      item("p4", "Kyoto, Japan", 1),
    ]);
    renderPlaces();
    const list = await screen.findByRole("region", { name: "Places by country" });
    const headings = within(list).getAllByRole("heading", { level: 2 });
    expect(headings.map((h) => h.textContent)).toEqual(["France3 photos", "Japan1 photo"]);
    const france = within(list).getByRole("region", { name: /France/ });
    expect(
      within(france)
        .getAllByRole("link")
        .map((link) => link.textContent),
    ).toEqual(["Lyon1 photo", "Paris2 photos"]);
    expect(screen.queryByText("Nice")).toBeNull();
    expect(screen.getByRole("link", { name: /Kyoto/ })).toHaveAttribute("href", "/entity/p4");
  });

  it("says so when no place has a visible photo", async () => {
    vi.mocked(fetchPlaces).mockResolvedValue([item("p1", "Rome, Italy", 0)]);
    renderPlaces();
    expect(await screen.findByText(/No places yet/)).toBeInTheDocument();
  });

  it("offers a retry when the read fails", async () => {
    vi.mocked(fetchPlaces).mockRejectedValueOnce(new Error("offline")).mockResolvedValue([]);
    renderPlaces();
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Could not load places.");
    within(alert).getByRole("button").click();
    expect(await screen.findByText(/No places yet/)).toBeInTheDocument();
  });
});
