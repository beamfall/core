import { expect, it, vi } from "vitest";
import { graphql } from "@/lib/api";
import { appHandoff, publicOrigin, shareOrigin } from "./shareAddress";

vi.mock("@/lib/api", () => ({ graphql: vi.fn() }));
it("rejects embedded credentials on an otherwise public relay", () => {
  const relay = new URL("https://relay.test");
  expect(publicOrigin(relay.href)).toBe(relay.origin);
  relay.username = "user";
  relay.password = "pass";
  expect(publicOrigin(relay.href)).toBeNull();
});

it.each([
  "http://relay.test",
  "https://192.168.1.1",
  "https://[::1]",
  "https://x.lan",
  "https://localhost",
  "https://beamfall.local",
  "https://relay.test/?token=x",
  "https://relay.test/api/media/direct/token",
])("rejects %s", (address) => expect(publicOrigin(address)).toBeNull());
it("selects only discovered public origins, preferring a connected relay", async () => {
  const endpoints = [
    { kind: "lan", url: "https://home.test" },
    { kind: "direct", url: "https://direct.test/" },
    { kind: "self-hosted-relay", url: "https://relay.test:8443/" },
  ];
  vi.mocked(graphql).mockResolvedValue({ connectionEndpoints: { endpoints } });
  const signal = new AbortController().signal;
  expect(await shareOrigin(signal)).toBe("https://relay.test:8443");
  endpoints.pop();
  expect(await shareOrigin(signal)).toBe("https://direct.test");
  endpoints.pop();
  expect(await shareOrigin(signal)).toBeNull();
});
it("hands only the exact HTTPS destination to an app", () => {
  expect(appHandoff("https://home.example", "/watch/media-alpha?t=81")).toBe(
    "beamfall://watch?url=https%3A%2F%2Fhome.example%2Fweb%2Fwatch%2Fmedia-alpha%3Ft%3D81",
  );
  expect(appHandoff("https://home.example", "/watch/id?t=1&auth=x")).toBeNull();
  expect(appHandoff("https://home.example", "/n/library-local")).toBeNull();
});
