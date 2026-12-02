import { afterEach, describe, expect, it, vi } from "vitest";
import { joinParty } from "./partyGuest";

afterEach(() => {
  vi.unstubAllGlobals();
});

function refuse(status: number, body: unknown) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => new Response(JSON.stringify(body), { status })),
  );
}

describe("party guest refusals", () => {
  it("maps the closed reason words the server names", async () => {
    refuse(429, { error: "rate-limited" });
    await expect(joinParty("ABCD", "Sam")).rejects.toMatchObject({ kind: "rate-limited" });
    refuse(409, { error: "full" });
    await expect(joinParty("ABCD", "Sam")).rejects.toMatchObject({ kind: "full" });
  });

  it("falls back to the status for a reason that is only an Object.prototype name", async () => {
    refuse(429, { error: "constructor" });
    await expect(joinParty("ABCD", "Sam")).rejects.toMatchObject({ kind: "rate-limited" });
    refuse(409, { error: "toString" });
    await expect(joinParty("ABCD", "Sam")).rejects.toMatchObject({ kind: "full" });
  });
});
