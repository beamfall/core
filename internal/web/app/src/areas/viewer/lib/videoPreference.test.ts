import { expect, it } from "vitest";
import { distance, preferNearby, qualityKey } from "./videoPreference";

const peers = [
  ["lan", "http://192.168.2.4"],
  ["far", "https://media.example"],
  ["ipv6", "https://[fd12::1]"],
  ["dns", "http://studio.local"],
  ["far2", "https://172.32.1.1"],
].map(([name, direct]) => ({ name, direct, serverID: name, prefix: name }));
const version = {
  id: "id",
  label: "test",
  resolution: "1080p",
  videoCodec: "h264",
  audioTracks: [{ streamIndex: 1, codec: "aac", channels: 2 }],
  captionTracks: [],
};
it("orders equivalent video sources by distance and preserves equally near choices", () => {
  const order = preferNearby(
    ["far", "lan", "Development", "ipv6", "dns", "far2"],
    () => qualityKey([version]),
    (s) => distance(s, peers),
  );
  expect(order).toEqual(["Development", "lan", "ipv6", "dns", "far", "far2"]);
  expect(distance("lan", [{ ...peers[0], proximity: "remote" }])).toBe(2);
});
it("preserves distinct formats and unknown versions, only reordering matching slots", () => {
  const original = qualityKey([version]);
  const other = qualityKey([{ ...version, resolution: "4K" }]);
  expect(original).not.toBe(other);
  expect(qualityKey([{ ...version, hdr: "hdr10" }])).not.toBe(original);
  expect(qualityKey([{ ...version, audioTracks: [] }])).toBeUndefined();
  expect(qualityKey([version, version])).toBeUndefined();
  const keys: Record<string, string | undefined> = {
    far: original,
    lan: other,
    Development: original,
  };
  expect(
    preferNearby(
      ["far", "lan", "unknown", "Development"],
      (s) => keys[s],
      (s) => distance(s, peers),
    ),
  ).toEqual(["Development", "lan", "unknown", "far"]);
});
