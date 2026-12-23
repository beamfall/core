import { act, renderHook, waitFor } from "@testing-library/react";
import { MemoryRouter, useLocation, useNavigate } from "react-router";
import { beforeEach, expect, it, vi } from "vitest";
import { local, type Member } from "@/lib/circleDirectory";
import { I18nProvider } from "@/lib/i18n";
import { personalKey } from "../actions/SourceActions";
import type { Copy } from "../lib/sourceCatalog";
import * as skip from "./alwaysSkip";
import { writePlayModes } from "./nowPlaying";
import { PlayerHost, usePlayerHost } from "./PlayerHost";
import { SourcePlayback } from "./SourcePlayback";
import { SourceQueue, useSourceQueue } from "./SourceQueue";

const env = vi.hoisted(() => ({
  members: [] as Member[],
  identity: "viewer",
  epoch: new AbortController(),
}));
vi.mock("@/lib/session", async (orig) => ({
  ...(await orig<typeof import("@/lib/session")>()),
  useViewerIdentity: () => env.identity,
}));
vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<typeof import("@/lib/api")>()),
  getIdentityEpochSignal: () => env.epoch.signal,
}));
vi.mock("@/lib/circleDirectory", async (orig) => ({
  ...(await orig<typeof import("@/lib/circleDirectory")>()),
  useDirectory: () => ({ members: env.members }),
}));
function copy(source: string, id: string): Copy {
  return {
    source,
    libraryTitle: "Library",
    mode: "direct",
    item: { id, title: id, libraryID: "a", mediaClass: "audio" },
  };
}
beforeEach(() => {
  env.epoch = new AbortController();
  env.identity = "viewer";
  env.members = [local, "Production"].map((source) => ({
    source,
    id: "a",
    title: "Library",
    pluginID: "music",
    mode: "direct",
  }));
});
it("keeps exact copies through inserts, append, previous, revocation and epoch changes", () => {
  const { result, rerender } = renderHook(useSourceQueue, { wrapper: SourceQueue });
  act(() => result.current!.start([copy("Production", "same"), copy(local, "same")]));
  act(() => result.current!.insert(copy(local, "middle"), true));
  act(() => result.current!.insert(copy("Production", "last"), false));
  expect(result.current!.nextTitle).toBe("middle");
  act(() => result.current!.onNext!());
  expect(result.current!.current?.source).toBe(local);
  act(() => result.current!.onNext!());
  expect(result.current!.nextTitle).toBe("last");
  act(() => result.current!.onPrevious!());
  expect(result.current!.current?.item.id).toBe("middle");
  env.members[1].mode = "browse";
  rerender();
  expect(result.current!.onPrevious).toBeUndefined();
  act(() => env.epoch.abort());
  expect(result.current).toBeNull();
  env.epoch = new AbortController();
  rerender();
  expect(result.current!.current).toBeUndefined();
});
it("drops the queue on profile changes and ignores a browse-only selection", () => {
  const { result, rerender } = renderHook(useSourceQueue, { wrapper: SourceQueue });
  act(() => result.current!.start([{ ...copy("Production", "b"), mode: "browse" }]));
  expect(result.current!.current).toBeUndefined();
  act(() => result.current!.start([copy("Production", "a")]));
  env.identity = "another";
  rerender();
  expect(result.current!.current).toBeUndefined();
});
it("does not infer personal identity from a title, local row ID or plugin mismatch", () => {
  const a = copy(local, "same"),
    b = copy("Production", "same");
  expect(personalKey("music", a)).not.toEqual(personalKey("music", b));
  a.item.id = b.item.id = "media-sha256-1234567890abcdef";
  expect(personalKey("music", a)).toEqual(personalKey("music", b));
  expect(personalKey("music", a)).not.toEqual(personalKey("audiobook", b));
});

it("adopts a local queue without replacing a running stream on linked insert", () => {
  const { result } = renderHook(useSourceQueue, { wrapper: SourceQueue });
  result.current!.native.current = {
    id: "playing",
    copies: [copy(local, "playing"), copy(local, "remaining")],
  };
  act(() => result.current!.insert(copy("Production", "linked"), true));
  expect(result.current!.adopted).toBe(true);
  expect(result.current!.current?.item.id).toBe("playing");
  act(() => result.current!.onNext!());
  expect(result.current!.adopted).toBe(false);
  expect(result.current!.current?.item.id).toBe("linked");
  expect(result.current!.nextTitle).toBe("remaining");
  expect(
    result.current!.insert(
      {
        ...copy(local, "standalone"),
        item: { ...copy(local, "standalone").item, playsAlone: true },
      },
      true,
    ),
  ).toBe(false);
});

it("waits for a delayed page before the appended tail and rechecks its grant", async () => {
  const { result } = renderHook(useSourceQueue, { wrapper: SourceQueue });
  let finish!: (data: { items: Copy[] }) => void;
  const page = new Promise<{ items: Copy[] }>((resolve) => {
    finish = resolve;
  });
  act(() => result.current!.start([copy(local, "first")], () => page));
  act(() => result.current!.insert(copy(local, "last"), false));
  act(() => result.current!.onNext!());
  await act(async () => finish({ items: [copy("Production", "continued")] }));
  expect(result.current!.current?.item.id).toBe("continued");
  expect(result.current!.nextTitle).toBe("last");
});

it("skips revoked tracks when a delayed page supplies the next playable copy", async () => {
  const { result, rerender } = renderHook(useSourceQueue, { wrapper: SourceQueue });
  let finish!: (data: { items: Copy[] }) => void;
  const page = new Promise<{ items: Copy[] }>((resolve) => {
    finish = resolve;
  });
  act(() => result.current!.start([copy(local, "one"), copy("Production", "revoked")], () => page));
  env.members[1].mode = "browse";
  rerender();
  act(() => result.current!.onNext!());
  await act(async () => finish({ items: [copy(local, "three")] }));
  expect(result.current!.current?.item.id).toBe("three");
  expect(result.current!.previousTitle).toBe("one");
});

it("cancels a pending advance when the listener goes back", async () => {
  const { result } = renderHook(useSourceQueue, { wrapper: SourceQueue });
  let finish!: (data: { items: Copy[] }) => void;
  const page = new Promise<{ items: Copy[] }>((resolve) => {
    finish = resolve;
  });
  act(() => result.current!.start([copy(local, "one"), copy(local, "two")], () => page));
  act(() => result.current!.onNext!());
  act(() => result.current!.onNext!());
  act(() => result.current!.onPrevious!());
  await act(async () => finish({ items: [copy("Production", "more")] }));
  expect(result.current!.current?.item.id).toBe("one");
  expect(result.current!.nextTitle).toBe("two");
});

vi.mock("../pages/CirclesPage", () => ({
  Player: ({ expansion }: { expansion: { expanded: boolean } }) => (
    <span>{expansion.expanded ? "Expanded peer" : "Docked peer"}</span>
  ),
}));
vi.mock("./LazyPlayerPage", () => ({ LazyHostedPlayer: () => null }));
it("keeps adopted tracks when expanding the same native track, but clears on a new selection", () => {
  const { result } = renderHook(() => ({ host: usePlayerHost()!, queue: useSourceQueue()! }), {
    wrapper: ({ children }) => (
      <SourceQueue>
        <PlayerHost>{children}</PlayerHost>
      </SourceQueue>
    ),
  });
  const entry = { mediaId: "playing", state: null, search: "" };
  act(() => result.current.host.playDocked!(entry));
  result.current.queue.native.current = { id: "playing", copies: [copy(local, "playing")] };
  act(() => result.current.queue.insert(copy("Production", "linked"), true));
  act(() => result.current.host.attach(entry));
  expect(result.current.queue.adopted).toBe(true);
  expect(result.current.queue.nextTitle).toBe("linked");
  act(() => result.current.host.attach({ ...entry, mediaId: "other" }));
  expect(result.current.queue.current).toBeUndefined();
});

it("advances the expanded route and keeps the queue on attachment", async () => {
  const { result } = renderHook(
    () => ({
      host: usePlayerHost()!,
      queue: useSourceQueue()!,
      route: useLocation().pathname,
      state: useLocation().state,
      navigate: useNavigate(),
    }),
    {
      wrapper: ({ children }) => (
        <I18nProvider initialLocale="en">
          <MemoryRouter>
            <SourceQueue>
              <PlayerHost>
                <SourcePlayback />
                {children}
              </PlayerHost>
            </SourceQueue>
          </MemoryRouter>
        </I18nProvider>
      ),
    },
  );
  await act(async () =>
    result.current.queue.start(
      [copy(local, "first"), copy(local, "second"), copy("Production", "third")],
      undefined,
      undefined,
      { mediaID: "first", versionID: "lossless", audioIndex: 2 },
    ),
  );
  expect(result.current.route).toBe("/");
  act(() => {
    result.current.navigate("/watch/first");
    result.current.host.attach({ mediaId: "first", search: "", state: null });
  });
  act(() => result.current.queue.onNext!());
  await waitFor(() => expect(result.current.route).toBe("/watch/second"));
  expect(result.current.state.tracks).toBeUndefined();
  const start = result.current.state.startID;
  expect(start).toBeTruthy();
  act(() => result.current.queue.insert(copy(local, "second"), true));
  act(() => result.current.queue.onNext!());
  await waitFor(() => expect(result.current.state.startID).not.toBe(start));
  expect(result.current.route).toBe("/watch/second");
  act(() => result.current.queue.onPrevious!());
  await waitFor(() => expect(result.current.queue.selection).toBe(1));
  act(() => result.current.host.attach({ mediaId: "second", search: "", state: null }));
  expect(result.current.queue.current?.item.id).toBe("second");
  act(() => result.current.queue.onPrevious!());
  await waitFor(() => expect(result.current.route).toBe("/watch/first"));
  expect(result.current.state.tracks).toEqual({
    mediaID: "first",
    versionID: "lossless",
    audioIndex: 2,
  });
  act(() => result.current.queue.onNext!());
  await waitFor(() => expect(result.current.route).toBe("/watch/second"));
  act(() => result.current.queue.onNext!());
  await waitFor(() => expect(result.current.queue.selection).toBe(2));
  act(() => result.current.queue.onNext!());
  await waitFor(() => expect(result.current.route).toBe("/"));
  await waitFor(() => expect(document.body.textContent).toContain("Expanded peer"));
  act(() => result.current.queue.onPrevious!());
  await waitFor(() => expect(result.current.route).toBe("/watch/second"));
});

it("carries an explicit marker only on the selected peer track", () => {
  const { result } = renderHook(useSourceQueue, { wrapper: SourceQueue });
  act(() => result.current!.start([copy("Production", "book")], undefined, 75));
  expect(result.current?.current?.seek?.seconds).toBe(75);
  const token = result.current?.current?.seek?.token;
  act(() => result.current!.start([copy("Production", "book")], undefined, 0));
  expect(result.current?.current?.seek?.seconds).toBe(0);
  expect(result.current?.current?.seek?.token).not.toBe(token);
  act(() => result.current!.start([copy("Production", "book")]));
  expect(result.current?.current?.seek).toBeUndefined();
});

it("wraps and shuffles mixed tracks without replacing the current copy", () => {
  const { result } = renderHook(useSourceQueue, { wrapper: SourceQueue });
  try {
    act(() =>
      result.current!.start([copy(local, "one"), copy("Production", "two"), copy(local, "three")]),
    );
    const first = result.current!.current;
    act(() => result.current!.repeat!.onCycle());
    expect(result.current!.previousTitle).toBe("three");
    act(() => result.current!.onPrevious!());
    expect(result.current!.nextTitle).toBe("one");
    act(() => result.current!.onNext!());
    act(() => result.current!.shuffle!.onToggle());
    expect(result.current!.shuffle!.on).toBe(true);
    expect(result.current!.current).toBe(first);
    const seen = new Set();
    for (let i = 0; i < 3; i++) {
      seen.add(result.current!.current?.item.id);
      act(() => result.current!.onNext!());
    }
    expect(seen.size).toBe(3);
    expect(result.current!.current).toBe(first);
  } finally {
    localStorage.clear();
  }
});

it("preserves Always skip on both sides of a native queue after adding a peer", () => {
  const skippedIDs = new Set(["skip"]);
  const mock = vi.spyOn(skip, "useAlwaysSkipTracks").mockReturnValue({
    skippedIDs,
    isSkipped: (id) => skippedIDs.has(id),
    toggleAlwaysSkip: vi.fn(),
  });
  try {
    const { result } = renderHook(useSourceQueue, { wrapper: SourceQueue });
    result.current!.native.current = {
      id: "playing",
      copies: ["playing", "skip", "last"].map((id) => copy(local, id)),
    };
    act(() => result.current!.insert(copy("Production", "skip"), false));
    expect(result.current!.nextTitle).toBe("last");
    act(() => result.current!.onNext!());
    expect(result.current!.previousTitle).toBe("playing");
    expect(result.current!.nextTitle).toBe("skip");
  } finally {
    mock.mockRestore();
  }
});

it.each([true, false])(
  "preserves played and remaining native shuffle order on linked insert (next %s)",
  (next) => {
    const { result } = renderHook(useSourceQueue, { wrapper: SourceQueue });
    try {
      writePlayModes({ shuffle: true, seed: 33, anchor: "done", repeat: "off" });
      result.current!.native.current = {
        id: "current",
        copies: ["done", "current", "b", "a"].map((id) => copy(local, id)),
      };
      act(() => result.current!.insert(copy("Production", "peer"), next));
      expect(result.current!.previousTitle).toBe("done");
      for (const title of next ? ["peer", "b", "a"] : ["b", "a", "peer"]) {
        expect(result.current!.nextTitle).toBe(title);
        act(() => result.current!.onNext!());
      }
      expect(result.current!.onNext).toBeUndefined();
    } finally {
      localStorage.clear();
    }
  },
);

it("pins Play Next when adopting a shuffled native queue at its last slot", () => {
  const { result } = renderHook(useSourceQueue, { wrapper: SourceQueue });
  try {
    writePlayModes({ shuffle: true, seed: 33, anchor: "c", repeat: "off" });
    result.current!.native.current = {
      id: "c",
      copies: ["a", "b", "c"].map((id) => copy(local, id)),
    };
    act(() => result.current!.insert(copy("Production", "next"), true));
    expect(result.current!.nextTitle).toBe("next");
  } finally {
    localStorage.clear();
  }
});

it.each([true, false])("keeps unread native pages on linked insert (next %s)", async (next) => {
  const { result } = renderHook(useSourceQueue, { wrapper: SourceQueue });
  const more = vi.fn().mockResolvedValue({ items: [copy(local, "later")] });
  result.current!.native.current = {
    id: "playing",
    copies: [copy(local, "playing")],
    snapshot: () => ({ copies: [copy(local, "playing"), copy(local, "remaining")], more }),
  };
  await act(async () => {
    result.current!.insert(copy("Production", "linked"), next);
  });
  expect(more).toHaveBeenCalled();
  const titles = [];
  for (let i = 0; i < 3; i++) {
    act(() => result.current!.onNext!());
    titles.push(result.current!.current?.item.id);
  }
  expect(titles).toEqual(
    next ? ["linked", "remaining", "later"] : ["remaining", "later", "linked"],
  );
});
