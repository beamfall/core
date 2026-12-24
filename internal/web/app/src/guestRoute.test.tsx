import "@testing-library/jest-dom/vitest";
import { act, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { isGuestLinkPath } from "./App";

// The whole app boots here (main.tsx), as nothing on a guest link may start a
// session, pair the browser or read preferences (CORE-5112).

vi.mock("@/lib/pwa", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/pwa")>()),
  registerServiceWorker: vi.fn(),
}));

afterEach(() => {
  vi.unstubAllGlobals();
  document.body.replaceChildren();
  window.history.replaceState(null, "", "/");
});

it("matches only a guest link's own address", () => {
  expect(isGuestLinkPath("/guest/abc")).toBe(true);
  expect(isGuestLinkPath("/guest")).toBe(false);
  expect(isGuestLinkPath("/guest/abc/more")).toBe(false);
  expect(isGuestLinkPath("/join/abc")).toBe(false);
});

it("boots a guest link without a single request", async () => {
  const fetched = vi.fn(async () => new Response(null, { status: 401 }));
  vi.stubGlobal("fetch", fetched);
  const base = import.meta.env.BASE_URL.replace(/\/$/, "");
  window.history.replaceState(null, "", `${base}/guest/abc`);
  const root = document.createElement("div");
  root.id = "root";
  document.body.append(root);

  await act(() => import("./main"));
  expect(await screen.findByLabelText("Password", {}, { timeout: 5000 })).toBeVisible();
  await act(() => new Promise((resolve) => setTimeout(resolve, 200)));
  expect(fetched).not.toHaveBeenCalled();
  const { registerServiceWorker } = await import("@/lib/pwa");
  expect(registerServiceWorker).not.toHaveBeenCalled();
});
