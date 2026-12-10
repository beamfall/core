import { describe, expect, it } from "vitest";
import { isLiveSourcePlugin } from "@/lib/libraryTypes";
import {
  checkLiveSourceDraft,
  emptyLiveSourceDraft,
  type LiveSourceDraft,
  validLiveSourceAddress,
} from "./LiveSourceFields";

function draft(over: Partial<LiveSourceDraft>): LiveSourceDraft {
  return { ...emptyLiveSourceDraft(), ...over };
}

describe("live source checks (CORE-3984)", () => {
  it("recognises a plugin by its live-source capability", () => {
    expect(
      isLiveSourcePlugin({ id: "livetv", displayName: "Live TV", capabilities: ["live-source"] }),
    ).toBe(true);
    expect(isLiveSourcePlugin({ id: "filmtv", displayName: "Film & TV", capabilities: [] })).toBe(
      false,
    );
    expect(isLiveSourcePlugin({ id: "music", displayName: "Music" })).toBe(false);
    expect(isLiveSourcePlugin(undefined)).toBe(false);
  });

  it("accepts only http and https addresses without credentials", () => {
    expect(validLiveSourceAddress("http://lineup.example/list.m3u")).toBe(true);
    expect(validLiveSourceAddress("https://lineup.example/list.m3u")).toBe(true);
    expect(validLiveSourceAddress("https://lineup.example/list.m3u?group=news&keyword=x")).toBe(
      true,
    );
    for (const bad of [
      "file:///etc/passwd",
      "ftp://lineup.example/list.m3u",
      "javascript:alert(1)",
      "https://user:pass@lineup.example/list.m3u",
      "not an address",
      "https://lineup.example/list.m3u#frag",
      "https://lineup.example/list.m3u?apiKey=x",
      "https://lineup.example/list.m3u?access_token=x",
      "https://lineup.example/list.m3u?apitoken=x",
      "https://lineup.example/list.m3u?pwd=x",
      "https://lineup.example/my list.m3u",
      "https://lineup.example/list.m3u?a=1;b=2",
    ]) {
      expect(validLiveSourceAddress(bad), bad).toBe(false);
    }
  });

  it("asks for a playlist and rejects a bad guide", () => {
    expect(checkLiveSourceDraft(draft({})).errors).toEqual({
      playlistURL: "liveSourcePlaylistRequired",
    });
    expect(
      checkLiveSourceDraft(draft({ playlistURL: "file:///x.m3u", guideURL: "ftp://g" })).errors,
    ).toEqual({ playlistURL: "liveSourceAddressInvalid", guideURL: "liveSourceAddressInvalid" });
  });

  it("rejects header names that are not tokens, empty values, line breaks and duplicates", () => {
    const base = { playlistURL: "https://lineup.example/list.m3u" };
    for (const headers of [
      [{ key: 1, name: "Bad Name", value: "x" }],
      [{ key: 1, name: "Host", value: "x" }],
      [{ key: 1, name: "X-Forwarded-For", value: "x" }],
      [{ key: 1, name: "X-Token", value: "" }],
      [{ key: 1, name: "X-Token", value: "a\r\nInjected: 1" }],
      [{ key: 1, name: "X-Token", value: "   " }],
      [{ key: 1, name: "X-Token", value: "a\u0001b" }],
      [
        { key: 1, name: "X-Token", value: "1" },
        { key: 2, name: "x-token", value: "2" },
      ],
    ]) {
      expect(checkLiveSourceDraft(draft({ ...base, headers })).errors).toEqual({
        headers: "liveSourceHeaderInvalid",
      });
    }
  });

  it("builds the config, dropping blank header rows and repeated groups", () => {
    const checked = checkLiveSourceDraft(
      draft({
        playlistURL: " https://lineup.example/list.m3u ",
        guideURL: "https://lineup.example/guide.xml",
        headers: [
          { key: 1, name: "Authorization", value: "Bearer s3cret" },
          { key: 2, name: "", value: "" },
        ],
        groups: "News, Sport,News,, ",
      }),
    );
    expect(checked.errors).toBeUndefined();
    expect("config" in checked && checked.config).toEqual({
      playlistURL: "https://lineup.example/list.m3u",
      guideURL: "https://lineup.example/guide.xml",
      headers: [{ name: "Authorization", value: "Bearer s3cret" }],
      groups: ["News", "Sport"],
    });
  });
});
