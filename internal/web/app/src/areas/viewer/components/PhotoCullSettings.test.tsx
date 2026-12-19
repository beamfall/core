import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import {
  clearPhotoCullDevice,
  PhotoCullFlagStore,
  photoCullLibraryCounts,
  photoCullServerScope,
} from "@/lib/photoCullStore";
import { PhotoCullSettings } from "./PhotoCullSettings";

const session = vi.hoisted(() => ({ profileID: "p1" as string | null }));

vi.mock("@/lib/session", () => ({
  useSession: () => ({
    session: session.profileID ? { profileID: session.profileID, revealed: false } : null,
    manifest: {
      navigation: [{ libraryID: "lib1", title: "Holidays" }],
    },
  }),
}));

class TestStorage implements Storage {
  readonly data = new Map<string, string>();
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

let storage: TestStorage;

function seed(profileID: string, libraryID: string, ids: string[]) {
  const store = new PhotoCullFlagStore(
    { server: photoCullServerScope(), profileID, libraryID, revealed: false },
    storage,
  );
  for (const id of ids) store.set(id, "pick");
}

function counts(profileID: string) {
  return photoCullLibraryCounts(photoCullServerScope(), profileID, storage);
}

function renderSettings() {
  return render(
    <I18nProvider initialLocale="en">
      <PhotoCullSettings storage={storage} />
    </I18nProvider>,
  );
}

beforeEach(() => {
  storage = new TestStorage();
  session.profileID = "p1";
  seed("p1", "lib1", ["a", "b"]);
  seed("p1", "lib2", ["c"]);
  seed("p2", "lib1", ["d"]);
  storage.setItem("unrelated", "kept");
});

afterEach(() => {
  cleanup();
  clearPhotoCullDevice(null);
});

describe("photo cull settings", () => {
  it("lists this Profile's Libraries by name with their flag counts", () => {
    renderSettings();
    expect(screen.getByText("Holidays: 2 flags")).toBeTruthy();
    expect(screen.getByText("Unavailable Library: 1 flag")).toBeTruthy();
  });

  it("cancelling a Library reset removes nothing", async () => {
    renderSettings();
    const row = screen.getByText("Holidays: 2 flags").closest("li") as HTMLElement;
    // Each Library is a settings row: its count as the title, its Clear as the control.
    const control = row.querySelector(
      '[data-slot="setting-row"] [data-slot="setting-row-control"]',
    );
    expect(within(control as HTMLElement).getByRole("button", { name: "Clear" })).toBeTruthy();
    fireEvent.click(within(row).getByRole("button", { name: "Clear" }));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(counts("p1")).toHaveLength(2);
  });

  it("a confirmed Library reset clears only that Library and reports the count", async () => {
    renderSettings();
    const row = screen.getByText("Holidays: 2 flags").closest("li") as HTMLElement;
    fireEvent.click(within(row).getByRole("button", { name: "Clear" }));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Clear" }));
    await waitFor(() => expect(screen.getByRole("status").textContent).toBe("Cleared 2 flags."));
    expect(counts("p1")).toEqual([{ libraryID: "lib2", count: 1 }]);
    expect(counts("p2")).toEqual([{ libraryID: "lib1", count: 1 }]);
    expect(storage.getItem("unrelated")).toBe("kept");
    expect(screen.queryByText("Holidays: 2 flags")).toBeNull();
  });

  it("a confirmed reset of all Libraries leaves other Profiles and keys alone", async () => {
    renderSettings();
    fireEvent.click(screen.getByRole("button", { name: "Clear all flags" }));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Clear all flags" }));
    await waitFor(() => expect(screen.getByRole("status").textContent).toBe("Cleared 3 flags."));
    expect(counts("p1")).toEqual([]);
    expect(counts("p2")).toEqual([{ libraryID: "lib1", count: 1 }]);
    expect(storage.getItem("unrelated")).toBe("kept");
    expect(screen.getByText("No flags are kept in this browser.")).toBeTruthy();
  });

  it("lists and clears flags held only in memory when storage is blocked", async () => {
    const scope = { server: photoCullServerScope(), profileID: "p1", libraryID: "lib1" };
    const blocked = new PhotoCullFlagStore({ ...scope, revealed: false }, null);
    blocked.set("m1", "pick");
    blocked.set("m2", "reject");
    new PhotoCullFlagStore({ ...scope, revealed: true }, null).set("r1", "pick");
    render(
      <I18nProvider initialLocale="en">
        <PhotoCullSettings storage={null} />
      </I18nProvider>,
    );
    const row = screen.getByText("Holidays: 3 flags").closest("li") as HTMLElement;
    fireEvent.click(within(row).getByRole("button", { name: "Clear" }));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Clear" }));
    await waitFor(() => expect(screen.getByRole("status").textContent).toBe("Cleared 3 flags."));
    expect(screen.getByText("No flags are kept in this browser.")).toBeTruthy();
  });

  it("renders nothing without a Profile", () => {
    session.profileID = null;
    const { container } = renderSettings();
    expect(container.textContent).toBe("");
  });
});
