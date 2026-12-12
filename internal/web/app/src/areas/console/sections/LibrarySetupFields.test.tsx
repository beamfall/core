import "@testing-library/jest-dom/vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { searchFeeds } from "@/lib/graphql";
import type { LibrarySetupFieldInfo, LibrarySetupInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import {
  initialSetupDraft,
  type SetupDraft,
  type SetupProblems,
  setupValues,
} from "@/lib/librarySetup";
import { LibrarySetupFields } from "./LibrarySetupFields";

vi.mock("@/lib/graphql", () => ({ searchFeeds: vi.fn() }));

// One renderer per declared field type (CORE-4028): each field is drawn from
// the library type's setup alone, with no per-type code in the host.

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

let latest: SetupDraft = {};

function Harness({
  setup,
  problems: given,
}: {
  setup: LibrarySetupInfo;
  problems?: SetupProblems;
}) {
  const [draft, setDraft] = useState<SetupDraft>(() => initialSetupDraft(setup));
  const [problems, setProblems] = useState<SetupProblems>(given ?? {});
  latest = draft;
  return (
    <LibrarySetupFields
      idPrefix="t"
      setup={setup}
      draft={draft}
      problems={problems}
      disabled={false}
      onChange={(name, entry, fieldProblems = []) => {
        setDraft((current) => ({ ...current, [name]: entry }));
        setProblems(({ [name]: _cleared, ...rest }) =>
          fieldProblems.length > 0 ? { ...rest, [name]: fieldProblems } : rest,
        );
      }}
    />
  );
}

function renderFields(fields: LibrarySetupFieldInfo[], problems?: SetupProblems) {
  const setup: LibrarySetupInfo = { kind: "provider", folders: { min: 0, max: 0 }, fields };
  render(
    <I18nProvider>
      <Harness setup={setup} problems={problems} />
    </I18nProvider>,
  );
  return { values: () => setupValues(setup, latest) };
}

describe("LibrarySetupFields (CORE-4028)", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    latest = {};
  });

  it("renders a text field with its default, description and refusal", () => {
    const { values } = renderFields(
      [
        field("region", "text", {
          label: "Region",
          description: "Where you watch.",
          default: "uk",
        }),
      ],
      { region: [{ index: -1, code: "pattern" }] },
    );
    const box = screen.getByLabelText("Region");
    expect(box).toHaveValue("uk");
    expect(box).toHaveAttribute("type", "text");
    expect(box).toHaveAttribute("aria-invalid", "true");
    expect(box).toHaveAccessibleDescription("Where you watch. This is not in the expected form.");
    expect(values()).toEqual([{ name: "region", value: "uk" }]);
  });

  it("renders a url field as a URL box", async () => {
    const user = userEvent.setup();
    const { values } = renderFields([field("playlist", "url", { label: "Playlist address" })]);
    const box = screen.getByLabelText("Playlist address");
    expect(box).toHaveAttribute("type", "url");
    await user.type(box, "https://lineup.example/a.m3u");
    expect(values()).toEqual([{ name: "playlist", value: "https://lineup.example/a.m3u" }]);
  });

  it("renders a secret field typed blind, never prefilled and never autofilled", () => {
    renderFields([field("token", "secret", { label: "API key", default: "leaked" })]);
    const box = screen.getByLabelText("API key");
    expect(box).toHaveAttribute("type", "password");
    expect(box).toHaveAttribute("autocomplete", "off");
    expect(box).toHaveValue("");
  });

  it("renders a select field with its options", async () => {
    const user = userEvent.setup();
    const { values } = renderFields([
      field("quality", "select", {
        label: "Quality",
        options: [
          { value: "sd", label: "Standard" },
          { value: "hd", label: { en: "High", fr: "Haute" } },
        ],
      }),
    ]);
    const select = screen.getByLabelText("Quality");
    expect(within(select).getByRole("option", { name: "Choose…" })).toBeInTheDocument();
    await user.selectOptions(select, "High");
    expect(values()).toEqual([{ name: "quality", value: "hd" }]);
  });

  it("renders a toggle as a switch and shows the fields it controls", async () => {
    const user = userEvent.setup();
    const { values } = renderFields([
      field("guide", "toggle", { label: "Use a guide" }),
      field("guideURL", "url", {
        label: "Guide address",
        visibleWhen: { field: "guide", equals: "true" },
      }),
    ]);
    const toggle = screen.getByRole("switch", { name: "Use a guide" });
    expect(toggle).not.toBeChecked();
    expect(screen.queryByLabelText("Guide address")).not.toBeInTheDocument();
    await user.click(toggle);
    expect(toggle).toBeChecked();
    expect(screen.getByLabelText("Guide address")).toBeInTheDocument();
    expect(values()).toEqual([{ name: "guide", value: "true" }]);
  });

  it("renders a text list that adds with Enter or Add and removes entries", async () => {
    const user = userEvent.setup();
    const { values } = renderFields([field("tags", "text-list", { label: "Tags" })]);
    expect(screen.getByText("Nothing added yet.")).toBeInTheDocument();
    const box = screen.getByLabelText("Tags");
    await user.type(box, "news{Enter}");
    await user.type(box, "sport");
    await user.click(screen.getByRole("button", { name: "Add" }));
    expect(box).toHaveValue("");
    expect(values()).toEqual([{ name: "tags", values: ["news", "sport"] }]);
    await user.click(screen.getByRole("button", { name: "Remove news" }));
    expect(values()).toEqual([{ name: "tags", values: ["sport"] }]);
  });

  it("types a secret url list blind, never searches it and never shows an entry back", async () => {
    const user = userEvent.setup();
    const { values } = renderFields([
      field("private", "url-list", { label: "Private feeds", secret: true, search: "podcasts" }),
    ]);
    const box = screen.getByLabelText("Private feeds");
    expect(box).toHaveAttribute("type", "password");
    expect(box).toHaveAttribute("autocomplete", "off");
    await user.type(box, "https://feeds.example/token-123{Enter}");
    expect(values()).toEqual([{ name: "private", values: ["https://feeds.example/token-123"] }]);
    expect(screen.queryByText(/token-123/)).not.toBeInTheDocument();
    expect(screen.getByText("Hidden address 1")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Search" })).not.toBeInTheDocument();
  });

  it("refuses a non-web address in a url list on the box, keeping focus there", async () => {
    const user = userEvent.setup();
    const { values } = renderFields([field("feeds", "url-list", { label: "Feeds" })]);
    const box = screen.getByLabelText("Feeds");
    await user.type(box, "ftp://x.example/f{Enter}");
    expect(box).toHaveFocus();
    expect(box).toHaveAttribute("aria-invalid", "true");
    expect(box).toHaveAccessibleDescription("Enter an http or https address.");
    expect(values()).toEqual([]);
    await user.clear(box);
    expect(box).not.toHaveAttribute("aria-invalid");
  });

  it("stops a url list at its declared most entries", async () => {
    const user = userEvent.setup();
    renderFields([field("feeds", "url-list", { label: "Feeds", maxItems: 1 })]);
    const box = screen.getByLabelText("Feeds");
    await user.type(box, "https://a.example/rss{Enter}");
    expect(box).toBeDisabled();
    expect(box).toHaveAccessibleDescription("This list takes at most 1.");
  });

  it("searches by name in a url list that declares a search, and adds a result", async () => {
    const user = userEvent.setup();
    vi.mocked(searchFeeds).mockResolvedValue([
      {
        title: "Ocean Hour",
        feedURL: "https://ocean.example/feed.xml",
        artworkURL: "https://tracker.example/a.jpg",
      } as Awaited<ReturnType<typeof searchFeeds>>[number],
    ]);
    const { values } = renderFields([
      field("feeds", "url-list", { label: "Feeds", search: "opml" }),
    ]);
    const box = screen.getByLabelText("Feeds");
    await user.type(box, "ocean");
    await user.click(screen.getByRole("button", { name: "Search" }));
    expect(searchFeeds).toHaveBeenCalledWith("ocean");
    await user.click(await screen.findByRole("button", { name: "Add Ocean Hour" }));
    expect(values()).toEqual([{ name: "feeds", values: ["https://ocean.example/feed.xml"] }]);
    expect(screen.getByRole("button", { name: "Add Ocean Hour" })).toBeDisabled();
    // A remote image would tell a third party who is browsing.
    expect(document.querySelector("img")).toBeNull();
  });

  it("renders a header list with blind values", async () => {
    const user = userEvent.setup();
    const { values } = renderFields([field("headers", "header-list", { label: "Headers" })]);
    await user.click(screen.getByRole("button", { name: "Add a header" }));
    expect(screen.getByLabelText("Header 1 name")).toHaveFocus();
    await user.type(screen.getByLabelText("Header 1 name"), "X-Token");
    const value = screen.getByLabelText("Header 1 value");
    expect(value).toHaveAttribute("type", "password");
    expect(value).toHaveAttribute("autocomplete", "off");
    await user.type(value, "s3cret");
    expect(values()).toEqual([
      { name: "headers", headers: [{ name: "X-Token", value: "s3cret" }] },
    ]);
  });

  it("folds advanced fields away and opens them when one has a problem", () => {
    const fields = [
      field("name", "text"),
      field("agent", "text", { label: "User agent", advanced: true }),
    ];
    renderFields(fields);
    const summary = screen.getByText("Advanced settings");
    expect(summary.closest("details")).not.toHaveAttribute("open");
  });

  it("opens the advanced fields when one of them was refused", () => {
    renderFields(
      [field("name", "text"), field("agent", "text", { label: "User agent", advanced: true })],
      { agent: [{ index: -1, code: "too-long" }] },
    );
    expect(screen.getByText("Advanced settings").closest("details")).toHaveAttribute("open");
    expect(screen.getByLabelText("User agent")).toHaveAccessibleDescription("This is too long.");
  });

  it("renders a type a newer server adds as a text box", () => {
    renderFields([field("future", "colour", { label: "Colour" })]);
    expect(screen.getByLabelText("Colour")).toHaveAttribute("type", "text");
  });

  it("gives a header list and a full list a focusable box for a refusal to land on (CORE-4047)", async () => {
    const user = userEvent.setup();
    renderFields([
      field("headers", "header-list", { label: "Headers" }),
      field("feeds", "url-list", { label: "Feeds", maxItems: 1 }),
    ]);
    const headerBox = document.getElementById("t-field-headers-box");
    expect(headerBox).toHaveAttribute("tabindex", "-1");
    // A full list disables its own input, so the box is what takes focus.
    await user.type(screen.getByLabelText("Feeds"), "https://example.com/feed.xml{Enter}");
    expect(screen.getByLabelText("Feeds")).toBeDisabled();
    const feedBox = document.getElementById("t-field-feeds-box");
    feedBox?.focus();
    expect(feedBox).toHaveFocus();
  });
});
