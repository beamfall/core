import { beforeEach, describe, expect, it, vi } from "vitest";

const graphql = vi.hoisted(() => vi.fn());
vi.mock("@/lib/api", async (original) => ({
  ...(await original<typeof import("@/lib/api")>()),
  graphql,
}));

import { fetchClientPrefs } from "./viewer";

describe("fetchClientPrefs", () => {
  beforeEach(() => graphql.mockReset());

  it("shares one round trip between concurrent callers, then reads afresh", async () => {
    graphql.mockResolvedValue({ clientPrefs: [{ key: "a", value: "1" }] });

    const [first, second] = await Promise.all([fetchClientPrefs(), fetchClientPrefs()]);
    expect(graphql).toHaveBeenCalledTimes(1);
    expect(second).toBe(first);

    await fetchClientPrefs();
    expect(graphql).toHaveBeenCalledTimes(2);
  });
});
