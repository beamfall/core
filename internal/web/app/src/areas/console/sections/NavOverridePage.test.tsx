import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  fetchManifest,
  fetchNavOverride,
  fetchNavOverrideHistory,
  resetNavOverride,
  restoreNavOverride,
  setNavOverride,
} from "@/lib/graphql";
import type {
  NavigationManifest,
  NavOverrideHistoryInfo,
  NavOverrideInfo,
} from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { NavOverridePage } from "./NavOverridePage";

vi.mock("@/lib/graphql", () => ({
  fetchManifest: vi.fn(),
  fetchNavOverride: vi.fn(),
  fetchNavOverrideHistory: vi.fn(),
  setNavOverride: vi.fn(),
  resetNavOverride: vi.fn(),
  restoreNavOverride: vi.fn(),
}));

const manifest = {
  profileID: "p1",
  revealed: false,
  generatedAt: "2026-06-19T00:00:00Z",
  libraries: [],
  navigation: [
    { id: "home", title: { en: "Home" }, view: "grid", layoutID: "browse" },
    { id: "ambient", title: { en: "Ambient" }, view: "grid", layoutID: "browse" },
    { id: "search", title: "Search", view: "search", layoutID: "browse" },
  ],
  layouts: [
    {
      id: "browse",
      sections: [
        { id: "continue", kind: "row", title: { en: "Continue" }, artworkSlot: "" },
        { id: "recent", kind: "row", title: { en: "Recently added" }, artworkSlot: "" },
      ],
    },
  ],
  theme: { accentColor: "#e6be68" },
} as unknown as NavigationManifest;

const emptyOverride: NavOverrideInfo = {
  hiddenNodeIDs: [],
  nodeOrder: [],
  nodeLabelOverrides: {},
  themeAccentColor: "",
  layoutSectionOverrides: {},
};

const history: NavOverrideHistoryInfo[] = [
  {
    id: 7,
    scope: "server",
    createdAt: "2026-06-19T14:02:00Z",
    data: {
      ...emptyOverride,
      hiddenNodeIDs: ["ambient"],
      themeAccentColor: "#7A3CF0",
    },
  },
];

beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(fetchManifest).mockResolvedValue(manifest);
  vi.mocked(fetchNavOverride).mockResolvedValue(emptyOverride);
  vi.mocked(fetchNavOverrideHistory).mockResolvedValue(history);
  vi.mocked(setNavOverride).mockResolvedValue(emptyOverride);
  vi.mocked(resetNavOverride).mockResolvedValue(emptyOverride);
  vi.mocked(restoreNavOverride).mockResolvedValue(emptyOverride);
});

function renderPage() {
  return render(
    <I18nProvider>
      <NavOverridePage />
    </I18nProvider>,
  );
}

// The Theme panel renders before the asynchronous manifest load completes.
// Wait on manifest-backed navigation UI so assertions cannot race the load.
const ready = () => screen.findByRole("switch", { name: "Show Home" });

describe("NavOverridePage", () => {
  it("renders the live manifest nodes and layout sections", async () => {
    renderPage();
    await ready();
    expect(screen.getByText("Home")).toBeInTheDocument();
    expect(screen.getByText("Ambient")).toBeInTheDocument();
    // The browse Layout's sections render in the Sections panel.
    expect(screen.getByText("Continue")).toBeInTheDocument();
    expect(screen.getByText("Recently added")).toBeInTheDocument();
  });

  it("hides a node via the visibility switch", async () => {
    const user = userEvent.setup();
    renderPage();
    await ready();

    await user.click(screen.getByRole("switch", { name: "Show Home" }));
    expect(setNavOverride).toHaveBeenCalledWith({ hiddenNodeIDs: ["home"] });
  });

  it("relabels a node (en) through the inline editor", async () => {
    const user = userEvent.setup();
    renderPage();
    await ready();

    // Open the relabel editor on the first node row.
    await user.click(screen.getAllByRole("button", { name: "Relabel" })[0]);
    const input = screen.getByLabelText("Node label");
    await user.type(input, "Front Page");
    await user.click(screen.getByRole("button", { name: "Save label" }));

    expect(setNavOverride).toHaveBeenCalledWith({
      nodeLabelOverrides: { home: { en: "Front Page" } },
    });
  });

  it("applies a theme accent override", async () => {
    const user = userEvent.setup();
    renderPage();
    await ready();

    const accent = screen.getByLabelText("Accent color");
    await user.type(accent, "#7A3CF0");
    await user.click(screen.getByRole("button", { name: "Apply" }));

    expect(setNavOverride).toHaveBeenCalledWith({ themeAccentColor: "#7A3CF0" });
  });

  it("fills the accent field from the color picker", async () => {
    const user = userEvent.setup();
    renderPage();
    await ready();

    expect(screen.getByText(/apply to everyone on this server/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Help: Accent color" })).toBeInTheDocument();
    const picker = screen.getByLabelText("Pick accent color");
    expect(picker).toHaveValue("#e6be68");
    fireEvent.change(picker, { target: { value: "#7a3cf0" } });
    expect(screen.getByLabelText("Accent color")).toHaveValue("#7a3cf0");
    await user.click(screen.getByRole("button", { name: "Apply" }));

    expect(setNavOverride).toHaveBeenCalledWith({ themeAccentColor: "#7a3cf0" });
  });

  it("shows the brand accent as the default when no accent is set", async () => {
    renderPage();
    await ready();

    const accent = screen.getByLabelText("Accent color");
    expect(accent).toHaveValue("");
    expect(accent).toHaveAttribute("placeholder", "#e6be68");
  });

  it("keeps an explicitly chosen accent, even the retired default", async () => {
    vi.mocked(fetchNavOverride).mockResolvedValue({
      ...emptyOverride,
      themeAccentColor: "#2F7DFF",
    });
    renderPage();
    await ready();

    expect(await screen.findByDisplayValue("#2F7DFF")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Use default" })).toBeEnabled();
  });

  it("hides a Section within the selected Layout", async () => {
    const user = userEvent.setup();
    renderPage();
    await ready();

    await user.click(screen.getByRole("switch", { name: "Show Continue" }));
    expect(setNavOverride).toHaveBeenCalledWith({
      layoutSectionOverrides: { browse: { hiddenSectionIDs: ["continue"], sectionOrder: [] } },
    });
  });

  it("restores a history snapshot", async () => {
    const user = userEvent.setup();
    renderPage();
    await ready();

    // The history table row carries its own Restore button, which first shows
    // what the restore changes against the live override (CORE-2223).
    const row = screen.getByText("1 hidden · Custom accent").closest("tr");
    expect(row).not.toBeNull();
    await user.click(within(row as HTMLElement).getByRole("button", { name: "Restore" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText("Hide Ambient")).toBeVisible();
    expect(within(dialog).getByText("Set the accent color to #7A3CF0")).toBeVisible();
    expect(restoreNavOverride).not.toHaveBeenCalled();
    await user.click(within(dialog).getByRole("button", { name: "Restore" }));
    expect(restoreNavOverride).toHaveBeenCalledWith(7);
  });

  it("lists every kind of change a restore makes against the live override", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchNavOverride).mockResolvedValue({
      ...emptyOverride,
      hiddenNodeIDs: ["home"],
      nodeLabelOverrides: { ambient: { en: "Mood" } },
      themeAccentColor: "#112233",
    });
    vi.mocked(fetchNavOverrideHistory).mockResolvedValue([
      {
        id: 9,
        scope: "server",
        createdAt: "2026-06-19T15:00:00Z",
        data: {
          ...emptyOverride,
          nodeOrder: ["search", "home", "ambient"],
          nodeLabelOverrides: { home: { en: "Start" } },
          layoutSectionOverrides: {
            browse: { hiddenSectionIDs: ["recent"], sectionOrder: [] },
          },
        },
      },
    ]);
    renderPage();
    await ready();

    const row = screen.getByText("reordered · 1 relabeled · 1 layouts").closest("tr");
    await user.click(within(row as HTMLElement).getByRole("button", { name: "Restore" }));
    const dialog = await screen.findByRole("alertdialog");
    const lines = within(dialog)
      .getAllByRole("listitem")
      .map((li) => li.textContent);
    expect(lines).toEqual([
      "Show Home",
      "Change the navigation order",
      "Use the default name for Ambient",
      "Rename Home to Start",
      "Use the default accent color",
      "Change the sections of Layout browse",
    ]);
  });

  it("marks a snapshot that matches the live override and disables its Restore", async () => {
    vi.mocked(fetchNavOverride).mockResolvedValue({
      ...emptyOverride,
      hiddenNodeIDs: ["search", "ambient"],
      nodeLabelOverrides: { home: { fr: "Accueil", en: "Start" } },
    });
    vi.mocked(fetchNavOverrideHistory).mockResolvedValue([
      {
        id: 11,
        scope: "server",
        createdAt: "2026-06-19T16:00:00Z",
        // Same state, different list and key order from the server.
        data: {
          ...emptyOverride,
          hiddenNodeIDs: ["ambient", "search"],
          nodeLabelOverrides: { home: { en: "Start", fr: "Accueil" } },
        },
      },
    ]);
    renderPage();
    await ready();

    const row = (await screen.findByText(/Same as now/)).closest("tr");
    expect(within(row as HTMLElement).getByRole("button", { name: "Restore" })).toBeDisabled();
  });

  it("resets all overrides", async () => {
    const user = userEvent.setup();
    // With an active override the Reset button is enabled.
    vi.mocked(fetchNavOverride).mockResolvedValue({
      ...emptyOverride,
      hiddenNodeIDs: ["ambient"],
    });
    renderPage();
    await ready();

    await user.click(screen.getByRole("button", { name: "Reset all" }));
    const dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Reset all" }));
    expect(resetNavOverride).toHaveBeenCalled();
  });
});

describe("NavOverridePage CORE-0060 recovery", () => {
  it("offers Try again when the override fails to load (CORE-0060)", async () => {
    vi.mocked(fetchNavOverride).mockRejectedValueOnce(new Error("down"));
    const user = userEvent.setup();
    renderPage();
    expect(
      await screen.findByText("Navigation overrides are unavailable right now."),
    ).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() =>
      expect(
        screen.queryByText("Navigation overrides are unavailable right now."),
      ).not.toBeInTheDocument(),
    );
    expect(vi.mocked(fetchNavOverride).mock.calls.length).toBeGreaterThanOrEqual(2);
  });
});
