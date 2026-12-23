import { expect, it } from "vitest";
import { productionPeers } from "./circleDirectory";

const peer = {
  serverID: "studio",
  name: "Studio",
  prefix: "/circles-studio",
  direct: "https://studio.example",
};
it("requires explicit opt-in and a complete public directory", () => {
  const raw = JSON.stringify([peer]);
  expect(productionPeers(undefined, raw)).toEqual([]);
  expect(productionPeers("0", raw)).toEqual([]);
  expect(productionPeers("1")).toEqual([]);
  expect(productionPeers("1", "invalid")).toEqual([]);
  expect(productionPeers("1", raw)).toEqual([peer]);
});
it.each([
  { prefix: "/api" },
  { prefix: "//host" },
  { direct: "http://remote" },
  { direct: "https://user@remote" },
  { name: "Development" },
  { serverID: "local" },
  { console: "javascript:invalid" },
])("fails closed for invalid peer %j", (patch) => {
  expect(productionPeers("1", JSON.stringify([{ ...peer, ...patch }]))).toEqual([]);
});
it("rejects ambiguous routes and profile keys", () => {
  for (const patch of [{ prefix: peer.prefix }, { serverID: peer.serverID }, { name: peer.name }]) {
    const second = { ...peer, prefix: "/circles", name: "Second", serverID: "second", ...patch };
    expect(productionPeers("1", JSON.stringify([peer, second]))).toEqual([]);
  }
});
