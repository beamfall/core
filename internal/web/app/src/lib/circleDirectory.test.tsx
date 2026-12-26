import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { expect, it, vi } from "vitest";
import { CircleDirectory, useDirectory } from "./circleDirectory";

vi.hoisted(() => {
  vi.stubEnv("VITE_CIRCLE_CONSOLE", "/console");
  vi.stubEnv(
    "VITE_CIRCLE_PEERS",
    JSON.stringify(
      ["First", "Second"].map((name) => ({ name, serverID: name, prefix: "/" + name })),
    ),
  );
});
vi.mock("./session", () => ({ useSession: () => ({}) }));
vi.mock("./circleBindings", () => ({ useProfileBindings: () => ({ bindingState: "ready" }) }));

it("publishes each directory, retaining it on network failure but dropping it on refusal", async () => {
  let slow!: (response: Response) => void;
  const libraries = () =>
    Response.json({ libraries: { lib: { id: "lib", title: "Library", pluginID: "demo" } } });
  const read = vi
    .fn()
    .mockReturnValueOnce(
      new Promise<Response>((resolve) => {
        slow = resolve;
      }),
    )
    .mockResolvedValueOnce(libraries());
  vi.stubGlobal("fetch", read);
  const { result, unmount } = renderHook(useDirectory, {
    wrapper: ({ children }: { children: ReactNode }) => (
      <CircleDirectory profile="guest">{children}</CircleDirectory>
    ),
  });
  const names = () => result.current.members.map((m) => m.source);
  try {
    await waitFor(() => expect(names()).toEqual(["Second"]));
    slow(libraries());
    await waitFor(() => expect(names()).toEqual(["First", "Second"]));
    read
      .mockRejectedValueOnce(new TypeError("offline"))
      .mockResolvedValueOnce(new Response(null, { status: 403 }));
    act(() => result.current.refresh());
    await waitFor(() => expect(result.current.offline).toHaveLength(2));
    expect(names()).toEqual(["First"]);
    read.mockResolvedValueOnce(Response.json({ libraries: {} })).mockResolvedValueOnce(libraries());
    act(() => result.current.refresh());
    await waitFor(() => expect(names()).toEqual(["Second"]));
  } finally {
    unmount();
    vi.unstubAllGlobals();
    vi.unstubAllEnvs();
  }
});
