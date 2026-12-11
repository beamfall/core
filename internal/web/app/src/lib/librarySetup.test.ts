import { describe, expect, it } from "vitest";
import { ApiError } from "@/lib/api";
import { librarySetupRefusals } from "@/lib/graphql/manage";
import type { LibrarySetupFieldInfo, LibrarySetupInfo } from "@/lib/graphql/types";
import {
  checkSetupDraft,
  commitPendingItems,
  fieldVisible,
  initialSetupDraft,
  listItemProblem,
  safeArtworkURL,
  setupValues,
  withoutSecrets,
} from "./librarySetup";

function field(name: string, type: string, extra: Partial<LibrarySetupFieldInfo> = {}) {
  return {
    name,
    type,
    label: name,
    required: false,
    secret: false,
    advanced: false,
    ...extra,
  } satisfies LibrarySetupFieldInfo;
}

const SETUP: LibrarySetupInfo = {
  kind: "provider",
  folders: { min: 0, max: 0 },
  fields: [
    field("playlist", "url", { required: true, default: "https://default.example/a.m3u" }),
    field("token", "secret", { default: "leaked" }),
    field("mode", "select", {
      options: [
        { value: "a", label: "A" },
        { value: "b", label: "B" },
      ],
    }),
    field("guide", "toggle", { default: "true" }),
    field("guideURL", "url", { visibleWhen: { field: "guide", equals: "true" } }),
    field("feeds", "url-list", { maxItems: 2, default: "https://x.example/" }),
    field("headers", "header-list"),
  ],
};

describe("library setup drafts (CORE-4028)", () => {
  it("prefills declared defaults but never a secret or a list", () => {
    const draft = initialSetupDraft(SETUP);
    expect(draft.playlist.value).toBe("https://default.example/a.m3u");
    expect(draft.token.value).toBe("");
    expect(draft.guide.value).toBe("true");
    expect(draft.feeds.value).toBe("");
  });

  it("shows a field only while its controlling field has the value, and hides orphans", () => {
    const fields = SETUP.fields ?? [];
    const draft = initialSetupDraft(SETUP);
    const guideURL = fields[4];
    expect(fieldVisible(guideURL, fields, draft)).toBe(true);
    expect(
      fieldVisible(guideURL, fields, { ...draft, guide: { ...draft.guide, value: "false" } }),
    ).toBe(false);
    const orphan = field("x", "text", { visibleWhen: { field: "missing", equals: "1" } });
    expect(fieldVisible(orphan, fields, draft)).toBe(false);
    const loopA = field("a", "text", { visibleWhen: { field: "b", equals: "" } });
    const loopB = field("b", "text", { visibleWhen: { field: "a", equals: "" } });
    expect(fieldVisible(loopA, [loopA, loopB], {})).toBe(false);
  });

  it("reads a blank controlling field as its declared default, as the server does", () => {
    const mode = field("mode", "select", {
      default: "b",
      options: [
        { value: "a", label: "A" },
        { value: "b", label: "B" },
      ],
    });
    const forB = field("forB", "text", { visibleWhen: { field: "mode", equals: "b" } });
    const blank = { mode: { value: "", items: [], headers: [] } };
    expect(fieldVisible(forB, [mode, forB], blank)).toBe(true);
    expect(fieldVisible(forB, [mode, forB], { mode: { ...blank.mode, value: "a" } })).toBe(false);
  });

  it("refuses list entries the server would refuse", () => {
    const feeds = field("feeds", "url-list", { maxItems: 1 });
    expect(listItemProblem(feeds, [], "ftp://x.example/f")).toBe("invalid-url");
    expect(listItemProblem(feeds, [], "file:///etc/passwd")).toBe("invalid-url");
    expect(listItemProblem(feeds, [{ value: "https://a.example/" }], "https://b.example/")).toBe(
      "too-many",
    );
    const names = field("names", "text-list");
    expect(listItemProblem(names, [{ value: "a" }], "a")).toBe("duplicate");
    expect(listItemProblem(names, [], "  ")).toBe("shape");
  });

  it("checks required, URL and option values, and skips hidden fields", () => {
    const draft = initialSetupDraft(SETUP);
    draft.playlist.value = "";
    draft.mode.value = "c";
    draft.guideURL.value = "not a url";
    expect(checkSetupDraft(SETUP, draft)).toEqual({
      playlist: [{ index: -1, code: "required" }],
      mode: [{ index: -1, code: "option" }],
      guideURL: [{ index: -1, code: "invalid-url" }],
    });
    draft.guide.value = "false";
    expect(checkSetupDraft(SETUP, draft).guideURL).toBeUndefined();
  });

  it("adds a pasted entry still in the box and drops empty header rows before sending", () => {
    const draft = initialSetupDraft(SETUP);
    draft.feeds.value = " https://pod.example/rss ";
    draft.headers.headers = [
      { key: 1, name: "", value: "" },
      { key: 2, name: "X-Token", value: "s3cret" },
    ];
    const committed = commitPendingItems(SETUP, draft);
    expect(committed.problems).toEqual({});
    expect(setupValues(SETUP, committed.draft)).toEqual([
      { name: "playlist", value: "https://default.example/a.m3u" },
      { name: "guide", value: "true" },
      { name: "feeds", values: ["https://pod.example/rss"] },
      { name: "headers", headers: [{ name: "X-Token", value: "s3cret" }] },
    ]);
  });

  it("keeps no secret value once a submit has used it", () => {
    const draft = initialSetupDraft(SETUP);
    draft.token.value = "s3cret";
    draft.headers.headers = [{ key: 1, name: "X-Token", value: "s3cret" }];
    const kept = withoutSecrets(SETUP, draft);
    expect(kept.token.value).toBe("");
    expect(kept.headers.headers).toEqual([{ key: 1, name: "X-Token", value: "" }]);
    expect(kept.playlist.value).toBe("https://default.example/a.m3u");
  });

  it("loads only artwork this server serves", () => {
    expect(safeArtworkURL("/artwork/1.jpg")).toBe(`${window.location.origin}/artwork/1.jpg`);
    expect(safeArtworkURL("https://tracker.example/a.jpg")).toBeNull();
    expect(safeArtworkURL("javascript:alert(1)")).toBeNull();
    expect(safeArtworkURL("")).toBeNull();
  });
});

describe("library setup refusals (CORE-4028)", () => {
  it("reads each refused field and list item from the GraphQL error", () => {
    const error = new ApiError(
      "library setup refused: feeds[1]: invalid-url, name: required",
      200,
      {
        errors: [{ message: "library setup refused: feeds[1]: invalid-url, name: required" }],
      },
    );
    expect(librarySetupRefusals(error)).toEqual([
      { field: "feeds", index: 1, code: "invalid-url" },
      { field: "name", index: -1, code: "required" },
    ]);
  });

  it("finds the refusal among joined messages and ignores other errors", () => {
    expect(
      librarySetupRefusals(new Error("other; library setup refused: folders: folders-min")),
    ).toEqual([{ field: "folders", index: -1, code: "folders-min" }]);
    expect(librarySetupRefusals(new Error("folder is not readable"))).toBeNull();
    expect(librarySetupRefusals("nope")).toBeNull();
  });
});

describe("library setup credentials (CORE-4284)", () => {
  it("allows a blank configured server credential while requiring an unconfigured one", () => {
    const setup: LibrarySetupInfo = {
      kind: "feed",
      folders: { min: 0, max: 0 },
      fields: [
        field("configuredKey", "secret", {
          required: true,
          credential: {
            ref: "podcasts:configured",
            scope: "server",
            configured: true,
            status: "configured",
          },
        }),
        field("missingKey", "secret", {
          required: true,
          credential: {
            ref: "podcasts:missing",
            scope: "server",
            configured: false,
            status: "missing",
          },
        }),
        field("libraryKey", "text", {
          required: true,
          default: "never-prefilled",
          credential: {
            ref: "podcasts:library",
            scope: "library",
            configured: true,
            status: "not-required",
          },
        }),
      ],
    };
    const draft = initialSetupDraft(setup);
    expect(draft.libraryKey.value).toBe("");
    expect(checkSetupDraft(setup, draft)).toEqual({
      missingKey: [{ index: -1, code: "required" }],
      libraryKey: [{ index: -1, code: "required" }],
    });
  });
});
