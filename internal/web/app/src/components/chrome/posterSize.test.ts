import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setIdentityEpochSignal } from "@/lib/api";
import { fetchClientPrefs, setClientPref } from "@/lib/graphql/viewer";
import {
  currentScreenKind,
  POSTER_SIZE_KEY,
  POSTER_SIZE_PREF_KEY,
  posterSizeKey,
  posterSizePrefKey,
  readPosterSize,
  resetPosterSizeSync,
  setPosterSize,
  usePosterSize,
  usePosterSizeRoot,
} from "./posterSize";

vi.mock("@/lib/graphql/viewer", () => ({
  fetchClientPrefs: vi.fn(),
  setClientPref: vi.fn(),
}));

const saved = (value: string) => [{ key: POSTER_SIZE_PREF_KEY, value }];

beforeEach(() => {
  localStorage.clear();
  vi.mocked(setClientPref).mockResolvedValue({ key: POSTER_SIZE_PREF_KEY });
});

afterEach(() => {
  setIdentityEpochSignal(undefined);
  resetPosterSizeSync();
  localStorage.clear();
  vi.mocked(fetchClientPrefs).mockReset();
  vi.mocked(setClientPref).mockReset();
});

describe("poster size roaming with the Profile (CORE-2914)", () => {
  it("draws the Profile's saved size in a browser that held another", async () => {
    localStorage.setItem(POSTER_SIZE_KEY, "large");
    vi.mocked(fetchClientPrefs).mockResolvedValue(saved("small"));

    renderHook(() => usePosterSizeRoot("p1"));

    await waitFor(() => expect(readPosterSize()).toBe("small"));
    expect(document.documentElement.dataset.posterSize).toBe("small");
    // Adopting the Profile's size is not a pick: nothing is written back.
    expect(setClientPref).not.toHaveBeenCalled();
  });

  it.each([[[]], [saved("huge")]])(
    "keeps the browser's value and saves nothing when the Profile has no usable size (%j)",
    async (prefs) => {
      localStorage.setItem(POSTER_SIZE_KEY, "medium");
      vi.mocked(fetchClientPrefs).mockResolvedValue(prefs);

      renderHook(() => usePosterSizeRoot("p1"));

      await waitFor(() => expect(fetchClientPrefs).toHaveBeenCalled());
      await Promise.resolve();
      expect(readPosterSize()).toBe("medium");
      expect(setClientPref).not.toHaveBeenCalled();
    },
  );

  it("saves each pick to the Profile in order", async () => {
    vi.mocked(fetchClientPrefs).mockResolvedValue([]);
    renderHook(() => usePosterSizeRoot("p1"));

    setPosterSize("medium");
    setPosterSize("small");

    expect(readPosterSize()).toBe("small");
    await waitFor(() => expect(setClientPref).toHaveBeenCalledTimes(2));
    expect(vi.mocked(setClientPref).mock.calls).toEqual([
      [posterSizePrefKey("desktop"), "medium"],
      [posterSizePrefKey("desktop"), "small"],
    ]);
  });

  it("lets a pick made while the Profile's read is in flight win over the older read", async () => {
    let resolveRead: (prefs: { key: string; value: string }[]) => void = () => {};
    vi.mocked(fetchClientPrefs).mockReturnValue(
      new Promise((resolve) => {
        resolveRead = resolve;
      }),
    );
    renderHook(() => usePosterSizeRoot("p1"));

    setPosterSize("medium");
    resolveRead(saved("small"));
    await waitFor(() =>
      expect(setClientPref).toHaveBeenCalledWith(posterSizePrefKey("desktop"), "medium"),
    );
    expect(readPosterSize()).toBe("medium");
  });

  it("saves nothing without a Profile", async () => {
    renderHook(() => usePosterSizeRoot(null));

    setPosterSize("small");

    expect(readPosterSize()).toBe("small");
    await Promise.resolve();
    expect(fetchClientPrefs).not.toHaveBeenCalled();
    expect(setClientPref).not.toHaveBeenCalled();
  });

  it("drops a save queued behind another once the identity changes", async () => {
    vi.mocked(fetchClientPrefs).mockResolvedValue([]);
    const first = new AbortController();
    setIdentityEpochSignal(first.signal);
    let releaseFirst: () => void = () => {};
    vi.mocked(setClientPref).mockReturnValueOnce(
      new Promise((resolve) => {
        releaseFirst = () => resolve({ key: POSTER_SIZE_PREF_KEY });
      }),
    );
    renderHook(() => usePosterSizeRoot("p1"));

    setPosterSize("medium");
    setPosterSize("small");
    await waitFor(() => expect(setClientPref).toHaveBeenCalledTimes(1));
    // A reveal, relock or Profile switch starts a new epoch.
    first.abort();
    setIdentityEpochSignal(new AbortController().signal);
    releaseFirst();
    await new Promise((resolve) => setTimeout(resolve, 0));

    expect(setClientPref).toHaveBeenCalledTimes(1);
  });

  it("never writes one Profile's pick under the next Profile", async () => {
    vi.mocked(fetchClientPrefs).mockResolvedValue([]);
    let releaseFirst: () => void = () => {};
    vi.mocked(setClientPref).mockReturnValueOnce(
      new Promise((resolve) => {
        releaseFirst = () => resolve({ key: POSTER_SIZE_PREF_KEY });
      }),
    );
    const { rerender } = renderHook(({ id }) => usePosterSizeRoot(id), {
      initialProps: { id: "p1" as string | null },
    });

    setPosterSize("medium");
    setPosterSize("small");
    await waitFor(() => expect(setClientPref).toHaveBeenCalledTimes(1));
    rerender({ id: "p2" });
    releaseFirst();
    await new Promise((resolve) => setTimeout(resolve, 0));

    expect(setClientPref).toHaveBeenCalledTimes(1);
    // The next Profile with no saved size keeps the browser's value.
    expect(readPosterSize()).toBe("small");
  });

  it("keeps the browser's pick when the save fails, and reads again after a failed read", async () => {
    vi.mocked(fetchClientPrefs).mockRejectedValueOnce(new Error("offline"));
    vi.mocked(setClientPref).mockRejectedValueOnce(new Error("offline"));
    const first = renderHook(() => usePosterSizeRoot("p1"));
    await waitFor(() => expect(fetchClientPrefs).toHaveBeenCalledTimes(1));

    setPosterSize("small");
    await waitFor(() => expect(setClientPref).toHaveBeenCalledTimes(1));
    expect(readPosterSize()).toBe("small");

    // The next shell mount reads again; the pick made meanwhile still wins.
    first.unmount();
    vi.mocked(fetchClientPrefs).mockResolvedValue(saved("large"));
    renderHook(() => usePosterSizeRoot("p1"));
    await waitFor(() => expect(fetchClientPrefs).toHaveBeenCalledTimes(2));
    await Promise.resolve();
    expect(readPosterSize()).toBe("small");
  });

  it("keeps a queued save when a retried read replaces a failed one", async () => {
    vi.mocked(fetchClientPrefs).mockRejectedValueOnce(new Error("offline"));
    let releaseFirst: () => void = () => {};
    vi.mocked(setClientPref).mockReturnValueOnce(
      new Promise((resolve) => {
        releaseFirst = () => resolve({ key: POSTER_SIZE_PREF_KEY });
      }),
    );
    const first = renderHook(() => usePosterSizeRoot("p1"));
    await waitFor(() => expect(fetchClientPrefs).toHaveBeenCalledTimes(1));
    await new Promise((resolve) => setTimeout(resolve, 0));

    setPosterSize("medium");
    setPosterSize("small");
    await waitFor(() => expect(setClientPref).toHaveBeenCalledTimes(1));
    first.unmount();
    vi.mocked(fetchClientPrefs).mockResolvedValue([]);
    renderHook(() => usePosterSizeRoot("p1"));
    releaseFirst();

    await waitFor(() => expect(setClientPref).toHaveBeenCalledTimes(2));
    expect(setClientPref).toHaveBeenLastCalledWith(posterSizePrefKey("desktop"), "small");
  });

  it("finishes queued saves and keeps the pick across a Console visit", async () => {
    vi.mocked(fetchClientPrefs).mockResolvedValue(saved("large"));
    let releaseFirst: () => void = () => {};
    vi.mocked(setClientPref).mockReturnValueOnce(
      new Promise((resolve) => {
        releaseFirst = () => resolve({ key: POSTER_SIZE_PREF_KEY });
      }),
    );
    const { rerender } = renderHook(({ id }) => usePosterSizeRoot(id), {
      initialProps: { id: "p1" as string | null },
    });
    await waitFor(() => expect(fetchClientPrefs).toHaveBeenCalledTimes(1));

    setPosterSize("medium");
    setPosterSize("small");
    await waitFor(() => expect(setClientPref).toHaveBeenCalledTimes(1));
    rerender({ id: null });
    // A pick in the Console stays the browser's own.
    setPosterSize("medium");
    setPosterSize("small");
    releaseFirst();
    await waitFor(() => expect(setClientPref).toHaveBeenCalledTimes(2));
    expect(setClientPref).toHaveBeenLastCalledWith(posterSizePrefKey("desktop"), "small");

    // Back in the Viewer the loaded Profile is not read again over the pick.
    rerender({ id: "p1" });
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(fetchClientPrefs).toHaveBeenCalledTimes(1);
    expect(setClientPref).toHaveBeenCalledTimes(2);
    expect(readPosterSize()).toBe("small");
  });

  it("lets another tab's change win over a read still in flight", async () => {
    let resolveRead: (prefs: { key: string; value: string }[]) => void = () => {};
    vi.mocked(fetchClientPrefs).mockReturnValue(
      new Promise((resolve) => {
        resolveRead = resolve;
      }),
    );
    renderHook(() => usePosterSizeRoot("p1"));

    // Another tab picks Small and saves it; the read lands before this tab
    // hears the storage event.
    localStorage.setItem(POSTER_SIZE_KEY, "small");
    resolveRead(saved("large"));
    await new Promise((resolve) => setTimeout(resolve, 0));

    expect(readPosterSize()).toBe("small");
    expect(setClientPref).not.toHaveBeenCalled();
  });

  it("lets another tab's changes win even when they end on the starting value", async () => {
    localStorage.setItem(POSTER_SIZE_KEY, "medium");
    let resolveRead: (prefs: { key: string; value: string }[]) => void = () => {};
    vi.mocked(fetchClientPrefs).mockReturnValue(
      new Promise((resolve) => {
        resolveRead = resolve;
      }),
    );
    renderHook(() => usePosterSizeRoot("p1"));

    for (const size of ["small", "medium"]) {
      localStorage.setItem(POSTER_SIZE_KEY, size);
      window.dispatchEvent(new StorageEvent("storage", { key: POSTER_SIZE_KEY, newValue: size }));
    }
    resolveRead(saved("large"));
    await new Promise((resolve) => setTimeout(resolve, 0));

    expect(readPosterSize()).toBe("medium");
  });

  it("does not let a read finishing during a Console visit undo a pick made there", async () => {
    localStorage.setItem(POSTER_SIZE_KEY, "medium");
    let resolveRead: (prefs: { key: string; value: string }[]) => void = () => {};
    vi.mocked(fetchClientPrefs).mockReturnValue(
      new Promise((resolve) => {
        resolveRead = resolve;
      }),
    );
    const { rerender } = renderHook(({ id }) => usePosterSizeRoot(id), {
      initialProps: { id: "p1" as string | null },
    });
    rerender({ id: null });
    setPosterSize("small");
    resolveRead(saved("large"));
    await new Promise((resolve) => setTimeout(resolve, 0));

    expect(readPosterSize()).toBe("small");
    expect(setClientPref).not.toHaveBeenCalled();
  });

  it("reads the Profile again in a new identity epoch", async () => {
    setIdentityEpochSignal(new AbortController().signal);
    vi.mocked(fetchClientPrefs).mockResolvedValueOnce(saved("large"));
    const { rerender } = renderHook(({ id }) => usePosterSizeRoot(id), {
      initialProps: { id: "p1" as string | null },
    });
    await waitFor(() => expect(readPosterSize()).toBe("large"));

    // A session refresh: no Profile while the next epoch loads, then the same one.
    rerender({ id: null });
    setIdentityEpochSignal(new AbortController().signal);
    vi.mocked(fetchClientPrefs).mockResolvedValueOnce(saved("small"));
    rerender({ id: "p1" });

    await waitFor(() => expect(readPosterSize()).toBe("small"));
    expect(fetchClientPrefs).toHaveBeenCalledTimes(2);
  });
});

describe("poster size per screen (CORE-5010)", () => {
  let width = 1440;
  const listeners = new Set<() => void>();
  const resizeTo = (next: number) => {
    width = next;
    act(() => {
      for (const listener of listeners) listener();
    });
  };

  beforeEach(() => {
    width = 1440;
    listeners.clear();
    vi.stubGlobal("matchMedia", (query: string) => ({
      get matches() {
        return width <= Number(/max-width: (\d+)px/.exec(query)?.[1]);
      },
      addEventListener: (_: string, listener: () => void) => listeners.add(listener),
      removeEventListener: (_: string, listener: () => void) => listeners.delete(listener),
    }));
  });
  afterEach(() => vi.unstubAllGlobals());

  it.each([
    [760, "phone"],
    [761, "tablet"],
    [1100, "tablet"],
    [1101, "desktop"],
  ])("treats a %i px window as a %s", (px, kind) => {
    width = px;
    expect(currentScreenKind()).toBe(kind);
  });

  it("changes only the screen the pick was made on, and follows the window's width", () => {
    const { result, unmount } = renderHook(() => usePosterSize());
    resizeTo(375);
    act(() => result.current[1]("small"));
    expect(result.current[0]).toBe("small");
    resizeTo(1440);
    expect(result.current[0]).toBe("large");
    unmount();
    expect(listeners.size).toBe(0);
  });

  it("saves a size set for another screen under that screen", async () => {
    vi.mocked(fetchClientPrefs).mockResolvedValue([]);
    renderHook(() => usePosterSizeRoot("p1"));
    const { result } = renderHook(() => usePosterSize("phone"));
    act(() => result.current[1]("medium"));
    await waitFor(() =>
      expect(setClientPref).toHaveBeenCalledWith(posterSizePrefKey("phone"), "medium"),
    );
    expect(readPosterSize("phone")).toBe("medium");
    expect(readPosterSize("desktop")).toBe("large");
  });

  it("draws the earlier single size on every screen without one of its own", async () => {
    vi.mocked(fetchClientPrefs).mockResolvedValue([
      { key: POSTER_SIZE_PREF_KEY, value: "medium" },
      { key: posterSizePrefKey("phone"), value: "small" },
    ]);
    renderHook(() => usePosterSizeRoot("p1"));
    await waitFor(() => expect(readPosterSize("desktop")).toBe("medium"));
    expect(readPosterSize("tablet")).toBe("medium");
    expect(readPosterSize("phone")).toBe("small");
    expect(setClientPref).not.toHaveBeenCalled();
  });

  it("a pick during the read holds back only its own screen", async () => {
    let resolveRead: (prefs: { key: string; value: string }[]) => void = () => {};
    vi.mocked(fetchClientPrefs).mockReturnValue(
      new Promise((resolve) => {
        resolveRead = resolve;
      }),
    );
    renderHook(() => usePosterSizeRoot("p1"));
    setPosterSize("medium", "phone");
    resolveRead([{ key: POSTER_SIZE_PREF_KEY, value: "small" }]);
    await waitFor(() => expect(readPosterSize("desktop")).toBe("small"));
    expect(readPosterSize("phone")).toBe("medium");
  });

  it("hears another tab's pick for one screen", () => {
    const { result } = renderHook(() => usePosterSize("tablet"));
    localStorage.setItem(posterSizeKey("tablet"), "small");
    act(() => {
      window.dispatchEvent(new StorageEvent("storage", { key: posterSizeKey("tablet") }));
    });
    expect(result.current[0]).toBe("small");
  });
});
