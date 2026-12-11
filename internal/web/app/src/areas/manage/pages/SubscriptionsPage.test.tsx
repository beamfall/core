import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "@/lib/api";
import {
  acceptSubscriptionSeedFolder,
  addSubscription,
  fetchFeedSettings,
  fetchLibraryTypes,
  fetchSubscriptionSeedFolders,
  fetchSubscriptions,
  refreshSubscription,
  seedSubscriptionFolder,
  setFeedDirectoryCredential,
  setFeedSettings,
  setSubscriptionDownloadPolicy,
  setSubscriptionRetention,
  skipSubscriptionSeedFolder,
} from "@/lib/graphql";
import type {
  FeedSettingsInfo,
  LibraryTypeInfo,
  SeedFolderInfo,
  SubscriptionInfo,
} from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { SubscriptionsPage } from "./SubscriptionsPage";

vi.mock("@/lib/graphql", () => ({
  acceptSubscriptionSeedFolder: vi.fn(),
  addSubscription: vi.fn(),
  browseServerFolders: vi.fn(),
  fetchLibraryTypes: vi.fn(async () => []),
  fetchSubscriptionSeedFolders: vi.fn(async () => []),
  seedSubscriptionFolder: vi.fn(),
  skipSubscriptionSeedFolder: vi.fn(),
  fetchFeedSettings: vi.fn(),
  fetchSubscriptions: vi.fn(),
  refreshAllSubscriptions: vi.fn(),
  refreshSubscription: vi.fn(),
  removeSubscription: vi.fn(),
  setFeedDirectoryCredential: vi.fn(),
  setFeedSettings: vi.fn(),
  setSubscriptionDownloadPolicy: vi.fn(),
  setSubscriptionRetention: vi.fn(),
}));

vi.mock("@/lib/session", () => ({
  useSession: () => ({
    manifest: {
      libraries: [
        { id: "library-a", title: "Library A" },
        { id: "library-b", title: "Library B" },
      ],
    },
  }),
}));

const SETTINGS: FeedSettingsInfo = {
  viewerFollowAllowed: true,
  defaultDownloadPolicy: "new-only",
  defaultLatestN: 3,
  directoryCredentialSupported: true,
  directoryCredentialConfigured: false,
  directoryProvider: "Directory X",
};

function feed(overrides: Partial<SubscriptionInfo>): SubscriptionInfo {
  return {
    id: "sub-a",
    feedURL: "https://alpha.test/feed",
    title: "Alpha feed",
    root: "/media/a/Alpha feed",
    retentionKind: "keep-all",
    retentionN: null,
    downloadPolicy: "latest",
    downloadLatestN: 3,
    entryCount: 40,
    downloadedCount: 3,
    catalogBytes: 2_000_000_000,
    healthStatus: "ok",
    lastPolledAt: "2026-11-30T10:00:00Z",
    followers: 2,
    ...overrides,
  };
}

function renderPage(locale: "en" | "fr" = "en"): void {
  const wrap = (children: ReactNode) => (
    <MemoryRouter>
      <I18nProvider initialLocale={locale}>{children}</I18nProvider>
    </MemoryRouter>
  );
  render(wrap(<SubscriptionsPage />));
}

function mockFeeds(byLibrary: Record<string, SubscriptionInfo[]>): void {
  vi.mocked(fetchSubscriptions).mockImplementation(async (id) => byLibrary[id] ?? []);
}

describe("SubscriptionsPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(fetchFeedSettings).mockResolvedValue(SETTINGS);
    vi.mocked(fetchLibraryTypes).mockResolvedValue([]);
  });
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("downloads the OPML response as a Blob using same-origin credentials", async () => {
    vi.mocked(fetchSubscriptions).mockResolvedValue([]);
    const blob = new Blob(['<opml version="2.0" />'], { type: "application/xml" });
    const fetchExport = vi.fn().mockResolvedValue({ ok: true, blob: async () => blob });
    vi.stubGlobal("fetch", fetchExport);
    const createObjectURL = vi.fn().mockReturnValue("blob:subscriptions");
    const revokeObjectURL = vi.fn();
    vi.stubGlobal("URL", Object.assign(class extends URL {}, { createObjectURL, revokeObjectURL }));
    const downloads: { href: string; filename: string }[] = [];
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (
      this: HTMLAnchorElement,
    ) {
      downloads.push({ href: this.href, filename: this.download });
    });
    const user = userEvent.setup();
    renderPage("fr");
    await user.click(
      screen.getByRole("button", { name: "Exporter les abonnements au format OPML" }),
    );
    expect(fetchExport).toHaveBeenCalledWith("/api/subscriptions/export.opml", {
      credentials: "same-origin",
    });
    expect(createObjectURL).toHaveBeenCalledWith(blob);
    expect(downloads).toEqual([{ href: "blob:subscriptions", filename: "subscriptions.opml" }]);
    expect(revokeObjectURL).toHaveBeenCalledWith("blob:subscriptions");
  });

  it.each([
    [401, "Votre session a expiré. Reconnectez-vous pour exporter les abonnements."],
    [500, "Impossible d’exporter les abonnements. Veuillez réessayer."],
    [undefined, "Impossible d’exporter les abonnements. Veuillez réessayer."],
  ])("shows a localized download error for status %s", async (status, message) => {
    vi.mocked(fetchSubscriptions).mockResolvedValue([]);
    const readBody = vi.fn();
    const fetchExport = vi.fn();
    if (status === undefined) fetchExport.mockRejectedValue(new Error("network failure"));
    else fetchExport.mockResolvedValue({ ok: false, status, blob: readBody });
    vi.stubGlobal("fetch", fetchExport);
    const user = userEvent.setup();
    renderPage("fr");
    const button = screen.getByRole("button", { name: "Exporter les abonnements au format OPML" });
    await user.click(button);
    expect(await screen.findByRole("alert")).toHaveTextContent(message);
    expect(button).toBeEnabled();
    expect(readBody).not.toHaveBeenCalled();
  });

  it("lists every library's feeds with library, size, policy and status", async () => {
    mockFeeds({
      "library-a": [feed({})],
      "library-b": [
        feed({
          id: "sub-b",
          title: "Beta feed",
          healthStatus: "failing",
          lastErrorClass: "dns",
          failingSince: "2026-11-28T08:00:00Z",
        }),
        feed({
          id: "sub-c",
          title: "Gamma feed",
          healthStatus: "retired",
          retiredAt: "2026-11-01T00:00:00Z",
        }),
      ],
    });
    renderPage();
    const alpha = (await screen.findByText("Alpha feed")).closest("tr") as HTMLElement;
    expect(within(alpha).getByText("Library A")).toBeInTheDocument();
    expect(within(alpha).getByText("3 on server · 40 in feed")).toBeInTheDocument();
    expect(within(alpha).getByText("OK")).toBeInTheDocument();
    const beta = screen.getByText("Beta feed").closest("tr") as HTMLElement;
    expect(within(beta).getByText("Library B")).toBeInTheDocument();
    expect(within(beta).getByText(/Failing since .* · Server not found/)).toBeInTheDocument();
    const gamma = screen.getByText("Gamma feed").closest("tr") as HTMLElement;
    expect(within(gamma).getByText("Retired")).toBeInTheDocument();
    expect(fetchSubscriptions).toHaveBeenCalledWith("library-a");
    expect(fetchSubscriptions).toHaveBeenCalledWith("library-b");
  });

  it("edits retention without touching the download policy", async () => {
    mockFeeds({ "library-a": [feed({})] });
    vi.mocked(setSubscriptionRetention).mockResolvedValue({
      id: "sub-a",
      retentionKind: "keep-last-n",
      retentionN: 25,
    });
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("button", { name: "Edit Alpha feed" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("combobox", { name: "Keep downloads" }));
    await user.click(await screen.findByRole("option", { name: "Keep only the newest" }));
    const count = within(dialog).getByRole("combobox", { name: "Downloads to keep" });
    expect(count).toHaveTextContent("10");
    await user.click(count);
    await user.click(await screen.findByRole("option", { name: "25" }));
    await user.click(within(dialog).getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(setSubscriptionRetention).toHaveBeenCalledWith("sub-a", "keep-last-n", 25),
    );
    expect(setSubscriptionDownloadPolicy).not.toHaveBeenCalled();
  });

  it("asks for an explicit confirmation before downloading everything", async () => {
    mockFeeds({ "library-a": [feed({})] });
    vi.mocked(setSubscriptionDownloadPolicy).mockResolvedValue({} as never);
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("button", { name: "Edit Alpha feed" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("combobox", { name: "Downloads" }));
    await user.click(await screen.findByRole("option", { name: "Everything" }));
    expect(
      within(dialog).getByText(/This downloads every entry of Alpha feed/),
    ).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Download everything" }));
    await waitFor(() =>
      expect(setSubscriptionDownloadPolicy).toHaveBeenCalledWith("sub-a", "everything", {
        latestN: undefined,
        confirmEverything: true,
      }),
    );
  });

  it("adds a feed with the household default policy and no folder", async () => {
    mockFeeds({});
    vi.mocked(addSubscription).mockResolvedValue({ id: "sub-new" });
    const user = userEvent.setup();
    renderPage();
    await screen.findByText("No feeds yet. Add one, or import a list from another app.");
    await user.click(screen.getByRole("button", { name: "Add feed" }));
    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByLabelText("Feed URL"), "https://new.test/feed");
    await user.click(within(dialog).getByRole("button", { name: "Add feed" }));
    await waitFor(() =>
      expect(addSubscription).toHaveBeenCalledWith({
        libraryID: "library-a",
        feedURL: "https://new.test/feed",
        root: null,
        authHeader: null,
        downloadPolicy: "new-only",
        latestN: null,
      }),
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("says when a row refresh is rate limited", async () => {
    mockFeeds({ "library-a": [feed({})] });
    vi.mocked(refreshSubscription).mockRejectedValue(new ApiError("throttled", 429));
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("button", { name: "Refresh Alpha feed" }));
    expect(
      await screen.findByText("Checked a moment ago. Try again in a few minutes."),
    ).toBeInTheDocument();
  });

  it("saves household settings and keeps the directory secret write-only", async () => {
    mockFeeds({});
    vi.mocked(setFeedSettings).mockResolvedValue({ ...SETTINGS, viewerFollowAllowed: false });
    vi.mocked(setFeedDirectoryCredential).mockResolvedValue({
      ...SETTINGS,
      viewerFollowAllowed: false,
      directoryCredentialConfigured: true,
    });
    const user = userEvent.setup();
    renderPage();
    const toggle = await screen.findByRole("switch", { name: "Let adults follow feeds" });
    expect(toggle).toBeChecked();
    await user.click(toggle);
    await waitFor(() =>
      expect(setFeedSettings).toHaveBeenCalledWith({ viewerFollowAllowed: false }),
    );
    expect(screen.getByText(/Search and trending use Directory X/)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Save key" }));
    expect(await screen.findByText("Enter both the key and the secret.")).toBeInTheDocument();
    expect(setFeedDirectoryCredential).not.toHaveBeenCalled();
    await user.type(screen.getByLabelText("API key"), "key-1");
    await user.type(screen.getByLabelText("API secret"), "secret-1");
    await user.click(screen.getByRole("button", { name: "Save key" }));
    await waitFor(() =>
      expect(setFeedDirectoryCredential).toHaveBeenCalledWith("key-1", "secret-1"),
    );
    expect(
      await screen.findByText("Key saved. The secret is never shown again."),
    ).toBeInTheDocument();
    expect(screen.queryByLabelText("API secret")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Remove key" })).toBeInTheDocument();
  });

  it("shows directory signup link and credential status chip from libraryTypes (CORE-4284)", async () => {
    mockFeeds({});
    const feedTypes: LibraryTypeInfo[] = [
      {
        pluginID: "podcasts",
        id: "podcasts",
        displayName: "Podcasts",
        setup: {
          kind: "feed",
          folders: { min: 0, max: 1 },
          fields: [
            {
              name: "dirKey",
              type: "secret",
              label: "Directory key",
              required: false,
              secret: true,
              advanced: false,
              credential: {
                ref: "podcasts:dir-key",
                scope: "server",
                signupURL: "https://directory.example/signup",
                signupLabel: { en: "Get a directory key" },
                configured: true,
                status: "configured",
              },
            },
            {
              name: "dirSecret",
              type: "secret",
              label: "Directory secret",
              required: false,
              secret: true,
              advanced: false,
              credential: {
                ref: "podcasts:dir-secret",
                scope: "server",
                configured: false,
                status: "missing",
              },
            },
          ],
        },
      },
    ];
    vi.mocked(fetchLibraryTypes).mockResolvedValue(feedTypes);
    renderPage();

    const link = await screen.findByRole("link", { name: "Get a directory key" });
    expect(link).toHaveAttribute("href", "https://directory.example/signup");
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
    expect(screen.getByText("Not set")).toBeVisible();
  });
});

describe("SubscriptionsPage CORE-0060 recovery", () => {
  it("offers Try again when subscriptions fails to load (CORE-0060)", async () => {
    vi.mocked(fetchSubscriptions).mockRejectedValueOnce(new Error("down"));
    const user = userEvent.setup();
    renderPage();
    expect(await screen.findByText("Subscriptions are unavailable right now.")).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() =>
      expect(
        screen.queryByText("Subscriptions are unavailable right now."),
      ).not.toBeInTheDocument(),
    );
    expect(vi.mocked(fetchSubscriptions).mock.calls.length).toBeGreaterThanOrEqual(2);
  });
});

describe("SubscriptionsPage seed from folder (CORE-2964)", () => {
  const seed = (overrides: Partial<SeedFolderInfo>): SeedFolderInfo => ({
    libraryID: "library-a",
    folder: "/media/a/Alpha",
    state: "pending",
    proposedFeedURL: "https://alpha.test/feed",
    proposedTitle: "Alpha",
    subscriptionID: "",
    fileCount: 10,
    matchedCount: 7,
    unmatchedCount: 3,
    duplicateCount: 0,
    ...overrides,
  });

  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(fetchFeedSettings).mockResolvedValue(SETTINGS);
    vi.mocked(fetchSubscriptions).mockResolvedValue([]);
  });

  it("queues a seed of the typed folder for the chosen Library", async () => {
    vi.mocked(seedSubscriptionFolder).mockResolvedValue({ id: "job-1", status: "queued" });
    const user = userEvent.setup();
    renderPage();
    expect(await screen.findByText("No folders checked yet.")).toBeVisible();
    const start = screen.getByRole("button", { name: "Check folder" });
    expect(start).toBeDisabled();
    await user.type(screen.getByLabelText("Folder"), "/media/a/old-downloads");
    await user.click(start);
    await waitFor(() =>
      expect(seedSubscriptionFolder).toHaveBeenCalledWith("library-a", "/media/a/old-downloads"),
    );
    expect(await screen.findByText(/Checking the folder\./)).toBeVisible();
  });

  it("shows matched and unmatched counts, follows one show and skips another", async () => {
    const alpha = seed({});
    const beta = seed({ folder: "/media/a/Beta", proposedTitle: "Beta", matchedCount: 1 });
    vi.mocked(fetchSubscriptionSeedFolders).mockResolvedValue([alpha, beta]);
    vi.mocked(acceptSubscriptionSeedFolder).mockResolvedValue({
      ...alpha,
      state: "accepted",
      subscriptionID: "sub-alpha",
    });
    vi.mocked(skipSubscriptionSeedFolder).mockResolvedValue({ ...beta, state: "skipped" });
    const user = userEvent.setup();
    renderPage();

    const alphaRow = (await screen.findByText("Alpha")).closest("tr") as HTMLElement;
    expect(within(alphaRow).getByText("7")).toBeVisible();
    expect(within(alphaRow).getByText("3")).toBeVisible();
    expect(within(alphaRow).getByText("Needs review")).toBeVisible();
    expect(screen.queryByText("https://alpha.test/feed")).not.toBeInTheDocument();
    const feedLoads = vi.mocked(fetchSubscriptions).mock.calls.length;

    await user.click(screen.getByRole("button", { name: "Follow Alpha" }));
    await waitFor(() =>
      expect(acceptSubscriptionSeedFolder).toHaveBeenCalledWith("library-a", "/media/a/Alpha"),
    );
    expect(await within(alphaRow).findByText("Following")).toBeVisible();
    expect(within(alphaRow).queryByRole("button")).not.toBeInTheDocument();
    await waitFor(() =>
      expect(vi.mocked(fetchSubscriptions).mock.calls.length).toBeGreaterThan(feedLoads),
    );

    await user.click(screen.getByRole("button", { name: "Skip Beta" }));
    await waitFor(() =>
      expect(skipSubscriptionSeedFolder).toHaveBeenCalledWith("library-a", "/media/a/Beta"),
    );
    expect(await screen.findByText("Skipped")).toBeVisible();
  });

  it("keeps the row pending with a fixed error when accepting fails", async () => {
    vi.mocked(fetchSubscriptionSeedFolders).mockResolvedValue([seed({})]);
    vi.mocked(acceptSubscriptionSeedFolder).mockRejectedValue(
      new Error("feed https://alpha.test/feed refused"),
    );
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("button", { name: "Follow Alpha" }));
    expect(await screen.findByText("Could not save that choice.")).toBeVisible();
    expect(screen.getByText("Needs review")).toBeVisible();
    expect(screen.queryByText(/alpha\.test/)).not.toBeInTheDocument();
  });
});
