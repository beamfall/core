import { fireEvent, render } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { CircleCover, chooseRoute, combine } from "./CirclesPage";

const item = { id: "media-sha256-123", title: "Sample" };
const catalog = { items: [item], libraries: {}, more: false };
const select = () =>
  chooseRoute(
    "/api/media/direct/test",
    "/circles/stream/test",
    "Production",
    new AbortController().signal,
  );
describe("Circles", () => {
  afterEach(() => vi.unstubAllGlobals());
  it("offers both sources for content IDs and separates provisional IDs", () => {
    expect(combine({ Production: catalog, Development: catalog })[0].map((i) => i.source)).toEqual([
      "Production",
      "Development",
    ]);
    const other = { ...catalog, items: [{ ...item, id: "media-prov-1" }] };
    expect(combine({ Production: other, Development: other })).toHaveLength(2);
  });
  it("keeps local grants on the browser's current server", async () => {
    const get = vi.fn().mockResolvedValue(new Response("x", { status: 206 }));
    vi.stubGlobal("fetch", get);
    const path = "/api/media/direct/test";
    const url = await chooseRoute(path, undefined, "Development", new AbortController().signal);
    expect(url).toBe(window.location.origin + path);
    expect(get.mock.calls[0][0].origin).toBe(window.location.origin);
  });
  it("prefers the owner without browser credentials", async () => {
    const get = vi.fn().mockResolvedValue(new Response("x", { status: 206 }));
    vi.stubGlobal("fetch", get);
    expect(await select()).toBe("http://127.0.0.1:18800/api/media/direct/test");
    expect(get.mock.calls[0][1].credentials).toBe("omit");
  });
  it("allows a fallback on network failure only when offered", async () => {
    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("unreachable")));
    expect(await select()).toBe("/circles/stream/test");
    await expect(
      chooseRoute("/api/media/direct/test", undefined, "Production", new AbortController().signal),
    ).rejects.toThrow();
  });
  it("refuses fallback on a policy response", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(null, { status: 403 })));
    await expect(select()).rejects.toThrow("refused");
  });
});

it("reveals a cover on load and resets it for another title", () => {
  const cover = (id: string) => <CircleCover source="Development" id={id} className="size-14" />;
  const { container, rerender } = render(cover("one"));
  const img = container.querySelector("img")!;
  expect(img.dataset.loaded).toBe("false");
  fireEvent.load(img);
  expect(img.dataset.loaded).toBe("true");
  rerender(cover("two"));
  expect(container.querySelector("img")?.dataset.loaded).toBe("false");
});
it("reveals cached artwork on mount", () => {
  const complete = vi.spyOn(HTMLImageElement.prototype, "complete", "get").mockReturnValue(true);
  const width = vi.spyOn(HTMLImageElement.prototype, "naturalWidth", "get").mockReturnValue(100);
  try {
    const { container } = render(<CircleCover source="Development" id="one" className="size-14" />);
    expect(container.querySelector("img")?.dataset.loaded).toBe("true");
  } finally {
    complete.mockRestore();
    width.mockRestore();
  }
});
