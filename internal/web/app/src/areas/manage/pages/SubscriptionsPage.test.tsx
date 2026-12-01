import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  addSubscription,
  fetchSubscriptionSettings,
  fetchSubscriptions,
  refreshAllSubscriptions,
  refreshSubscription,
  setFeedDirectoryCredentials,
  setSubscriptionDownloadPolicy,
  setSubscriptionRetention,
  setSubscriptionSettings,
} from "@/lib/graphql";
import type { SubscriptionInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { SubscriptionsPage } from "./SubscriptionsPage";

vi.mock("@/lib/graphql", () => ({
  addSubscription: vi.fn(),
  fetchSubscriptions: vi.fn(),
  fetchSubscriptionSettings: vi.fn(),
  refreshAllSubscriptions: vi.fn(),
  refreshSubscription: vi.fn(),
  removeSubscription: vi.fn(),
  setFeedDirectoryCredentials: vi.fn(),
  setSubscriptionDownloadPolicy: vi.fn(),
  setSubscriptionRetention: vi.fn(),
  setSubscriptionSettings: vi.fn(),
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

describe("SubscriptionsPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    if (typeof globalThis.ResizeObserver === "undefined") {
      vi.stubGlobal(
        "ResizeObserver",
        class {
          observe() {}
          unobserve() {}
          disconnect() {}
        },
      );
    }
    vi.mocked(fetchSubscriptionSettings).mockResolvedValue({
      defaultDownloadPolicy: "latest",
      defaultDownloadLatestN: 3,
      viewerFollowAllowed: true,
      directoryCredentialsConfigured: false,
    });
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
    render(
      <I18nProvider initialLocale="fr">
        <SubscriptionsPage />
      </I18nProvider>,
    );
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
    render(
      <I18nProvider initialLocale="fr">
        <SubscriptionsPage />
      </I18nProvider>,
    );
    const button = screen.getByRole("button", { name: "Exporter les abonnements au format OPML" });
    await user.click(button);
    expect(await screen.findByRole("alert")).toHaveTextContent(message);
    expect(button).toBeEnabled();
    expect(readBody).not.toHaveBeenCalled();
  });

  it("does not let an older library response replace the current library", async () => {
    let resolveA: ((value: SubscriptionInfo[]) => void) | undefined;
    vi.mocked(fetchSubscriptions).mockImplementation((libraryID) => {
      if (libraryID === "library-a") {
        return new Promise((resolve) => {
          resolveA = resolve;
        }) as ReturnType<typeof fetchSubscriptions>;
      }
      return Promise.resolve([
        {
          id: "sub-b",
          title: "Beta feed",
          feedURL: "https://b.test/feed",
          root: "",
          retentionKind: "keep-all",
          retentionN: null,
        },
      ]) as ReturnType<typeof fetchSubscriptions>;
    });
    const user = userEvent.setup();
    render(
      <I18nProvider>
        <SubscriptionsPage />
      </I18nProvider>,
    );
    await waitFor(() => expect(fetchSubscriptions).toHaveBeenCalledWith("library-a"));

    await user.click(screen.getByRole("combobox", { name: "Library" }));
    await user.click(await screen.findByRole("option", { name: "Library B" }));
    expect(await screen.findByText("Beta feed")).toBeInTheDocument();

    resolveA?.([
      {
        id: "sub-a",
        title: "Alpha feed",
        feedURL: "https://a.test/feed",
        root: "",
        retentionKind: "keep-all",
        retentionN: null,
      },
    ]);
    await waitFor(() => expect(screen.queryByText("Alpha feed")).not.toBeInTheDocument());
    expect(screen.getByText("Beta feed")).toBeInTheDocument();
  });

  it("does not refresh or commit an add result after switching libraries", async () => {
    vi.mocked(fetchSubscriptions).mockImplementation((libraryID) =>
      Promise.resolve([
        {
          id: `sub-${libraryID}`,
          title: libraryID === "library-a" ? "Alpha feed" : "Beta feed",
          feedURL: `https://${libraryID}.test/feed`,
          root: "",
          retentionKind: "keep-all",
          retentionN: null,
        },
      ]),
    );
    let resolveAdd: (() => void) | undefined;
    vi.mocked(addSubscription).mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveAdd = () => resolve({ id: "new-subscription" });
        }),
    );
    const user = userEvent.setup();
    render(
      <I18nProvider>
        <SubscriptionsPage />
      </I18nProvider>,
    );
    expect(await screen.findByText("Alpha feed")).toBeInTheDocument();
    const feedURL = screen.getByLabelText("Feed URL");
    await user.type(feedURL, "https://new.test/feed");
    await user.click(screen.getByRole("button", { name: "Add Subscription" }));
    await waitFor(() => expect(addSubscription).toHaveBeenCalledOnce());

    await user.click(screen.getByRole("combobox", { name: "Library" }));
    await user.click(await screen.findByRole("option", { name: "Library B" }));
    expect(await screen.findByText("Beta feed")).toBeInTheDocument();
    resolveAdd?.();

    await waitFor(() =>
      expect(vi.mocked(fetchSubscriptions).mock.calls.map(([id]) => id)).toEqual([
        "library-a",
        "library-b",
      ]),
    );
    expect(feedURL).toHaveValue("https://new.test/feed");
    expect(screen.getByText("Beta feed")).toBeInTheDocument();
  });
  it("offers download counts for Keep only the newest, defaulting to 10", async () => {
    vi.mocked(fetchSubscriptions).mockResolvedValue([
      {
        id: "sub-a",
        title: "Alpha feed",
        feedURL: "https://a.test/feed",
        root: "",
        retentionKind: "keep-all",
        retentionN: null,
      },
    ]);
    vi.mocked(setSubscriptionRetention).mockResolvedValue(undefined as never);
    const user = userEvent.setup();
    render(
      <I18nProvider>
        <SubscriptionsPage />
      </I18nProvider>,
    );
    expect(await screen.findByText("Alpha feed")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Help: Keep downloads" })).toBeInTheDocument();

    await user.click(screen.getByRole("combobox", { name: "Keep downloads" }));
    await user.click(await screen.findByRole("option", { name: "Keep only the newest" }));
    const count = screen.getByRole("combobox", { name: "Downloads to keep" });
    expect(count).toHaveTextContent("10");

    await user.click(count);
    await user.click(await screen.findByRole("option", { name: "25" }));
    await user.click(screen.getAllByRole("button", { name: "Save" })[0]);
    await waitFor(() =>
      expect(setSubscriptionRetention).toHaveBeenCalledWith("sub-a", "keep-last-n", 25),
    );
  });

  it("keeps a saved download count that is not one of the choices", async () => {
    vi.mocked(fetchSubscriptions).mockResolvedValue([
      {
        id: "sub-a",
        title: "Alpha feed",
        feedURL: "https://a.test/feed",
        root: "",
        retentionKind: "keep-last-n",
        retentionN: 7,
      },
    ]);
    render(
      <I18nProvider>
        <SubscriptionsPage />
      </I18nProvider>,
    );
    expect(await screen.findByRole("combobox", { name: "Downloads to keep" })).toHaveTextContent(
      "7",
    );
  });

  it("renders operational columns and uses amber status badges only for failing or moved feeds", async () => {
    vi.mocked(fetchSubscriptions).mockResolvedValue([
      {
        id: "sub-ok",
        libraryID: "library-a",
        title: "Healthy Feed",
        feedURL: "https://ok.test/feed",
        root: "/media/healthy",
        retentionKind: "keep-all",
        retentionN: null,
        followerCount: 2,
        entryCount: 12,
        downloadedCount: 3,
        catalogBytes: 15 * 1024 * 1024,
        downloadPolicy: "latest",
        downloadLatestN: 3,
        healthStatus: "ok",
      },
      {
        id: "sub-failing",
        libraryID: "library-a",
        title: "Failing Feed",
        feedURL: "https://fail.test/feed",
        root: "/media/failing",
        retentionKind: "keep-all",
        retentionN: null,
        followerCount: 1,
        entryCount: 5,
        downloadedCount: 1,
        catalogBytes: 0,
        downloadPolicy: "new-only",
        downloadLatestN: 0,
        healthStatus: "warning",
        lastErrorClass: "http-4xx",
        failingSince: "2026-11-14T10:00:00Z",
      },
      {
        id: "sub-moved",
        libraryID: "library-a",
        title: "Moved Feed",
        feedURL: "https://moved.test/feed",
        root: "/media/moved",
        retentionKind: "keep-all",
        retentionN: null,
        followerCount: 0,
        entryCount: 4,
        downloadedCount: 4,
        catalogBytes: 2048,
        downloadPolicy: "stream-only",
        downloadLatestN: 0,
        healthStatus: "ok",
        movedAt: "2026-11-20T10:00:00Z",
      },
      {
        id: "sub-retired",
        libraryID: "library-a",
        title: "Retired Feed",
        feedURL: "https://retired.test/feed",
        root: "/media/retired",
        retentionKind: "keep-all",
        retentionN: null,
        followerCount: 0,
        entryCount: 1,
        downloadedCount: 0,
        catalogBytes: 0,
        downloadPolicy: "new-only",
        downloadLatestN: 0,
        healthStatus: "retired",
        retiredAt: "2026-11-10T10:00:00Z",
      },
    ]);

    render(
      <I18nProvider>
        <SubscriptionsPage />
      </I18nProvider>,
    );

    expect(await screen.findByText("Healthy Feed")).toBeInTheDocument();
    expect(screen.getByText("3 / 12")).toBeInTheDocument();
    expect(screen.getByText("15.0 MB")).toBeInTheDocument();

    const okBadge = screen.getByText("OK");
    const retiredBadge = screen.getByText("Retired");
    const movedBadge = screen.getByText("Moved");
    const failingBadge = screen.getByText(/Failing since/i);

    expect(okBadge).not.toHaveClass("is-amber");
    expect(retiredBadge).not.toHaveClass("is-amber");
    expect(movedBadge).toHaveClass("is-amber");
    expect(failingBadge).toHaveClass("is-amber");
  });

  it("runs Refresh all and single-row Refresh", async () => {
    vi.mocked(fetchSubscriptions).mockResolvedValue([
      {
        id: "sub-a",
        libraryID: "library-a",
        title: "Alpha feed",
        feedURL: "https://a.test/feed",
        root: "",
        retentionKind: "keep-all",
        retentionN: null,
        healthStatus: "ok",
      },
    ]);
    vi.mocked(refreshAllSubscriptions).mockResolvedValue({ refreshed: 2 });
    vi.mocked(refreshSubscription).mockResolvedValue({
      id: "sub-a",
      title: "Alpha feed",
      healthStatus: "ok",
    });
    const user = userEvent.setup();
    render(
      <I18nProvider>
        <SubscriptionsPage />
      </I18nProvider>,
    );
    expect(await screen.findByText("Alpha feed")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Refresh all" }));
    await waitFor(() => expect(refreshAllSubscriptions).toHaveBeenCalledOnce());
    expect(await screen.findByText("Queued refresh for 2 subscriptions.")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Refresh Alpha feed" }));
    await waitFor(() => expect(refreshSubscription).toHaveBeenCalledWith("sub-a"));
  });

  it("saves household defaults, viewer-follow toggle, and write-only directory credentials", async () => {
    vi.mocked(fetchSubscriptions).mockResolvedValue([]);
    vi.mocked(setSubscriptionSettings).mockResolvedValue({
      defaultDownloadPolicy: "latest",
      defaultDownloadLatestN: 3,
      viewerFollowAllowed: false,
      directoryCredentialsConfigured: false,
    });
    vi.mocked(setFeedDirectoryCredentials).mockResolvedValue({
      defaultDownloadPolicy: "latest",
      defaultDownloadLatestN: 3,
      viewerFollowAllowed: false,
      directoryCredentialsConfigured: true,
    });

    const user = userEvent.setup();
    render(
      <I18nProvider>
        <SubscriptionsPage />
      </I18nProvider>,
    );

    const toggle = await screen.findByRole("switch", {
      name: "Allow adult viewers to follow public feeds",
    });
    await user.click(toggle);
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(setSubscriptionSettings).toHaveBeenCalledWith({
        defaultDownloadPolicy: "latest",
        defaultDownloadLatestN: 3,
        viewerFollowAllowed: false,
      }),
    );

    const keyInput = screen.getByLabelText("API key");
    const secretInput = screen.getByLabelText("API secret");
    await user.type(keyInput, "my-pi-key");
    await user.type(secretInput, "my-pi-secret");
    await user.click(screen.getByRole("button", { name: "Save credentials" }));

    await waitFor(() =>
      expect(setFeedDirectoryCredentials).toHaveBeenCalledWith({
        apiKey: "my-pi-key",
        apiSecret: "my-pi-secret",
      }),
    );
    expect(keyInput).toHaveValue("");
    expect(secretInput).toHaveValue("");
    expect(await screen.findByText("Configured in secure store")).toBeInTheDocument();
    expect(screen.queryByText("my-pi-secret")).not.toBeInTheDocument();
    expect(setSubscriptionDownloadPolicy).not.toHaveBeenCalled();
  });
});
