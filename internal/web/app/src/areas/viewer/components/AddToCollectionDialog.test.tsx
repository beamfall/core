import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  addCollectionMedia,
  createCollection,
  fetchCollections,
  fetchTagAssignments,
  removeCollectionMedia,
} from "@/lib/graphql";
import type { CollectionInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { AddToCollectionDialog } from "./AddToCollectionDialog";

const session = vi.hoisted(() => ({ isManager: true }));

vi.mock("@/lib/graphql", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/graphql")>()),
  addCollectionMedia: vi.fn(),
  createCollection: vi.fn(),
  fetchCollections: vi.fn(),
  fetchTagAssignments: vi.fn(),
  removeCollectionMedia: vi.fn(),
}));
vi.mock("@/lib/session", () => ({
  useSession: () => ({ manifest: { libraries: [{ id: "lib-p" }] }, isManager: session.isManager }),
}));

function collection(id: string, name: string, mediaIDs: string[] = []): CollectionInfo {
  return {
    id,
    libraryID: "lib-p",
    name,
    sortOrder: 0,
    memberCount: mediaIDs.length,
    members: mediaIDs.map((mediaID, sortOrder) => ({ mediaID, sortOrder, addedAt: "" })),
  };
}

function renderDialog() {
  render(
    <I18nProvider initialLocale="en">
      <AddToCollectionDialog mediaIDs={["m-1"]} title="Beach" onClose={() => {}} />
    </I18nProvider>,
  );
}

beforeEach(() => {
  session.isManager = true;
  vi.mocked(fetchTagAssignments).mockResolvedValue({
    targetType: "media",
    targetID: "m-1",
    libraryID: "lib-p",
    tags: [],
  });
  vi.mocked(fetchCollections).mockResolvedValue([
    collection("c-trip", "Trip", ["m-1"]),
    collection("c-pets", "Pets"),
    { ...collection("c-old", "Old"), trashedAt: "2026-11-01T00:00:00Z" },
  ]);
});

afterEach(() => {
  cleanup();
  vi.mocked(fetchCollections).mockReset();
  vi.mocked(fetchTagAssignments).mockReset();
  vi.mocked(addCollectionMedia).mockReset();
  vi.mocked(removeCollectionMedia).mockReset();
  vi.mocked(createCollection).mockReset();
});

describe("AddToCollectionDialog (CORE-2992)", () => {
  it("shows the item's membership in each live collection of its library", async () => {
    renderDialog();

    expect(await screen.findByRole("button", { name: /Trip/ })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(screen.getByRole("button", { name: /Pets/ })).toHaveAttribute("aria-pressed", "false");
    expect(screen.queryByRole("button", { name: /Old/ })).toBeNull();
    expect(fetchCollections).toHaveBeenCalledWith("lib-p");
  });

  it("adds to and removes from a collection", async () => {
    vi.mocked(addCollectionMedia).mockResolvedValue(collection("c-pets", "Pets", ["m-1"]));
    vi.mocked(removeCollectionMedia).mockResolvedValue(collection("c-trip", "Trip"));
    renderDialog();

    fireEvent.click(await screen.findByRole("button", { name: /Pets/ }));
    expect(await screen.findByText("Added to Pets.")).toBeInTheDocument();
    expect(addCollectionMedia).toHaveBeenCalledWith("c-pets", ["m-1"]);
    expect(screen.getByRole("button", { name: /Pets/ })).toHaveAttribute("aria-pressed", "true");

    fireEvent.click(screen.getByRole("button", { name: /Trip/ }));
    expect(await screen.findByText("Removed from Trip.")).toBeInTheDocument();
    expect(removeCollectionMedia).toHaveBeenCalledWith("c-trip", ["m-1"]);
    expect(screen.getByRole("button", { name: /Trip/ })).toHaveAttribute("aria-pressed", "false");
  });

  it("creates a collection in the item's library and adds the item", async () => {
    vi.mocked(createCollection).mockResolvedValue(collection("c-new", "Sunsets"));
    vi.mocked(addCollectionMedia).mockResolvedValue(collection("c-new", "Sunsets", ["m-1"]));
    renderDialog();

    fireEvent.change(await screen.findByRole("textbox", { name: "New collection" }), {
      target: { value: " Sunsets " },
    });
    fireEvent.submit(screen.getByRole("form", { name: "New collection" }));

    expect(await screen.findByText("Added to Sunsets.")).toBeInTheDocument();
    expect(createCollection).toHaveBeenCalledWith({ libraryID: "lib-p", name: "Sunsets" });
    expect(addCollectionMedia).toHaveBeenCalledWith("c-new", ["m-1"]);
    expect(screen.getByRole("button", { name: /Sunsets/ })).toHaveAttribute("aria-pressed", "true");
  });

  it("adds several items, only those a collection lacks", async () => {
    vi.mocked(addCollectionMedia).mockResolvedValue(collection("c-trip", "Trip", ["m-1", "m-2"]));
    render(
      <I18nProvider initialLocale="en">
        <AddToCollectionDialog mediaIDs={["m-1", "m-2"]} title="" onClose={() => {}} />
      </I18nProvider>,
    );

    expect(await screen.findByText("Add 2 items to a collection")).toBeInTheDocument();
    const trip = await screen.findByRole("button", { name: /Trip/ });
    expect(trip).toHaveAttribute("aria-pressed", "false");
    fireEvent.click(trip);
    expect(await screen.findByText("Added to Trip.")).toBeInTheDocument();
    expect(addCollectionMedia).toHaveBeenCalledWith("c-trip", ["m-2"]);
  });

  it("says a failed change failed", async () => {
    vi.mocked(addCollectionMedia).mockRejectedValue(new Error("denied"));
    renderDialog();

    fireEvent.click(await screen.findByRole("button", { name: /Pets/ }));
    expect(await screen.findByRole("status")).toHaveTextContent(/./);
    expect(screen.getByRole("button", { name: /Pets/ })).toHaveAttribute("aria-pressed", "false");
  });

  it("loads nothing on a device that is not a manager", async () => {
    session.isManager = false;
    renderDialog();

    expect(
      await screen.findByText("Collections can be changed from a manager device."),
    ).toBeInTheDocument();
    expect(fetchTagAssignments).not.toHaveBeenCalled();
    expect(fetchCollections).not.toHaveBeenCalled();
  });
});
