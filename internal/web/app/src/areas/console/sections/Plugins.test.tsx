import "@testing-library/jest-dom/vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setAdvancedSettings } from "@/lib/advancedSettings";
import { graphql } from "@/lib/api";
import {
  applyStagedPlugins,
  disableScraperCredential,
  fetchConsoleConfig,
  fetchLibraries,
  fetchPluginCatalog,
  fetchPluginConfig,
  fetchPluginRegistries,
  fetchPluginRegistryKeys,
  fetchProfilesAdmin,
  installPluginFromCatalog,
  pluginDiagnostics,
  removeInstalledPlugin,
  rollbackPlugin,
  setPluginActive,
  setPluginConfig,
  setPluginRegistries,
  setScraperCredential,
  sideloadPlugin,
  uninstallPluginData,
} from "@/lib/graphql";
import type { ConsoleConfigInfo, PluginActivationInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { setAdminEpochSignal } from "../adminEpoch";
import { PluginStore } from "./PluginStore";
import { bytesToBase64, Plugins } from "./Plugins";

vi.mock("@/lib/graphql", () => ({
  applyStagedPlugins: vi.fn(),
  fetchConsoleConfig: vi.fn(),
  fetchLibraries: vi.fn(),
  fetchPluginCatalog: vi.fn(),
  fetchPluginConfig: vi.fn(),
  fetchPluginRegistries: vi.fn(),
  fetchPluginRegistryKeys: vi.fn(),
  fetchProfilesAdmin: vi.fn(),
  installPluginFromCatalog: vi.fn(),
  pluginDiagnostics: vi.fn(),
  removeInstalledPlugin: vi.fn(),
  rollbackPlugin: vi.fn(),
  setPluginActive: vi.fn(),
  setPluginConfig: vi.fn(),
  setPluginRegistries: vi.fn(),
  sideloadPlugin: vi.fn(),
  uninstallPluginData: vi.fn(),
  setScraperCredential: vi.fn(),
  validateScraperCredential: vi.fn(),
  disableScraperCredential: vi.fn(),
}));

vi.mock("@/lib/api", () => ({
  graphql: vi.fn(),
}));

type PluginStandingFixture = PluginActivationInfo & {
  provenance: string;
  trustState: string;
};

type ConsoleConfigFixture = Omit<ConsoleConfigInfo, "plugins"> & {
  plugins: PluginStandingFixture[];
};

const activePlugin: PluginStandingFixture = {
  id: "studio-meta",
  displayName: "Studio Metadata",
  provenance: "Third-Party",
  trustState: "Trusted",
  active: true,
  controlPolicy: "managed",
  config: [
    {
      name: "baseURL",
      type: "url",
      label: "Base URL",
      required: true,
      value: "https://meta.example.org",
      configured: true,
    },
    {
      name: "fetchArtwork",
      type: "flag",
      label: "Fetch artwork",
      required: false,
      value: "1",
      configured: true,
    },
  ],
  permissions: [
    {
      kind: "net.outbound",
      label: "Outbound network",
      description: "Reach metadata endpoints.",
      highRisk: false,
    },
    {
      kind: "media.write",
      label: "Write metadata",
      highRisk: true,
    },
  ],
  status: [
    { id: "endpoint", label: "Endpoint", state: "ok", detail: "Reachable." },
    { id: "lastRun", label: "Last run", state: "degraded", detail: "3 skipped." },
  ],
  actions: [
    {
      id: "refresh",
      label: "Refresh catalog",
      risk: "info",
      requiredPermissions: ["net.outbound"],
    },
    {
      id: "purge",
      label: "Purge cached metadata",
      risk: "high",
      requiredPermissions: ["media.write"],
      confirmation: "Drop all cached metadata?",
    },
  ],
  scrapers: [],
};

const config: ConsoleConfigFixture = {
  backgroundWorkers: 2,
  updateCheckEnabled: false,
  updateCheckChannel: "stable",
  remoteEnrollmentEnabled: true,
  eventsRetentionDays: 180,
  plugins: [activePlugin],
};

function withoutStanding(nextConfig: ConsoleConfigFixture): ConsoleConfigInfo {
  return {
    ...nextConfig,
    plugins: nextConfig.plugins.map((plugin) => {
      const { provenance: _provenance, trustState: _trustState, ...basePlugin } = plugin;
      return basePlugin;
    }),
  };
}

function mockConsoleConfig(nextConfig: ConsoleConfigFixture) {
  const baseConfig = withoutStanding(nextConfig);
  vi.mocked(fetchConsoleConfig).mockResolvedValue(baseConfig);
  vi.mocked(graphql).mockResolvedValue({
    consoleConfig: {
      plugins: nextConfig.plugins.map(({ id, provenance, trustState }) => ({
        id,
        provenance,
        trustState,
      })),
    },
    runPluginLifecycleAction: { pluginID: "studio-meta" },
  });
  vi.mocked(setPluginActive).mockResolvedValue(baseConfig);
  vi.mocked(setPluginConfig).mockResolvedValue(baseConfig);
  vi.mocked(uninstallPluginData).mockResolvedValue(baseConfig);
}

function standingPlugin(
  id: string,
  displayName: string,
  provenance: string,
  trustState: string,
): PluginStandingFixture {
  return {
    ...activePlugin,
    id,
    displayName,
    provenance,
    trustState,
    config: [],
    permissions: [],
    status: [],
    actions: [],
  };
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((res) => {
    resolve = res;
  });
  return { promise, resolve };
}

beforeEach(() => {
  // Most cases cover the full plugin surface; the Normal view has its own block below.
  setAdvancedSettings(true);
  setAdminEpochSignal();
  vi.mocked(fetchConsoleConfig).mockReset();
  vi.mocked(graphql).mockReset();
  vi.mocked(setPluginActive).mockReset();
  vi.mocked(fetchPluginConfig).mockReset();
  vi.mocked(setPluginConfig).mockReset();
  vi.mocked(uninstallPluginData).mockReset();
  vi.mocked(fetchPluginRegistries).mockReset();
  vi.mocked(fetchPluginRegistryKeys).mockReset();
  vi.mocked(fetchProfilesAdmin).mockReset();
  vi.mocked(fetchPluginCatalog).mockReset();
  vi.mocked(setPluginRegistries).mockReset();
  vi.mocked(installPluginFromCatalog).mockReset();
  vi.mocked(sideloadPlugin).mockReset();
  vi.mocked(removeInstalledPlugin).mockReset();
  vi.mocked(rollbackPlugin).mockReset();
  vi.mocked(applyStagedPlugins).mockReset();
  vi.mocked(pluginDiagnostics).mockReset();
  vi.mocked(fetchProfilesAdmin).mockResolvedValue([]);
  vi.mocked(fetchPluginRegistryKeys).mockResolvedValue([]);
  vi.mocked(fetchPluginRegistries).mockResolvedValue({
    offlineMode: false,
    registries: [],
    historyCount: 0,
    pendingRestart: false,
  });
  vi.mocked(fetchPluginCatalog).mockResolvedValue({
    stale: false,
    offlineMode: false,
    entries: [],
  });
  vi.mocked(setPluginRegistries).mockResolvedValue({
    offlineMode: false,
    registries: [],
    historyCount: 0,
    pendingRestart: false,
  });
  const emptyInstallResult = {
    pluginID: "",
    version: "",
    artifactSHA256: "",
    origin: "",
    provenance: "",
    trustState: "",
    pendingRestart: true,
    historyCount: 1,
  };
  vi.mocked(installPluginFromCatalog).mockResolvedValue(emptyInstallResult);
  vi.mocked(sideloadPlugin).mockResolvedValue(emptyInstallResult);
  vi.mocked(removeInstalledPlugin).mockResolvedValue(emptyInstallResult);
  vi.mocked(rollbackPlugin).mockResolvedValue({ ...emptyInstallResult, historyCount: 0 });
  vi.mocked(applyStagedPlugins).mockResolvedValue({
    applied: false,
    loaded: [],
    unloaded: [],
    reloaded: [],
    pendingRestart: false,
  });
  vi.mocked(pluginDiagnostics).mockResolvedValue([]);
  mockConsoleConfig(config);
  // A Library uses the keyed fixture plugin, so its keys are a setup step.
  mockLibraryPlugins(["catalog"]);
});

function mockLibraryPlugins(pluginIDs: string[]) {
  vi.mocked(fetchLibraries).mockResolvedValue(
    pluginIDs.map((pluginID) => ({ pluginID })) as Awaited<ReturnType<typeof fetchLibraries>>,
  );
}

afterEach(() => {
  delete window.beamfallHost;
  setAdminEpochSignal();
  localStorage.clear();
  setAdvancedSettings(false);
});

function renderPanel() {
  return render(
    <MemoryRouter>
      <I18nProvider>
        <Plugins />
      </I18nProvider>
    </MemoryRouter>,
  );
}

function renderStore() {
  return render(
    <MemoryRouter>
      <I18nProvider>
        <PluginStore appStoreHost={false} />
      </I18nProvider>
    </MemoryRouter>,
  );
}

async function openDetails(name = "Studio Metadata") {
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: `Details for ${name}` }));
}

const keyedPlugin: PluginStandingFixture = {
  ...standingPlugin("catalog", "Catalog Metadata", "First-Party", "Trusted"),
  scrapers: [
    {
      pluginID: "catalog",
      scraperID: "catalog-movies",
      displayName: "Example (Movies)",
      kind: "metadata",
      endpoint: "https://api.example.org/3",
      authRef: "example-api-key",
      authStyle: "query",
      credentialRequired: true,
      credentialConfigured: false,
      credentialStatus: "missing",
    },
    {
      pluginID: "catalog",
      scraperID: "catalog-tv",
      displayName: "Example (TV)",
      kind: "metadata",
      endpoint: "https://api.example.org/3",
      authRef: "example-api-key",
      authStyle: "query",
      credentialRequired: true,
      credentialConfigured: false,
      credentialStatus: "missing",
    },
  ],
};

describe("Plugins", () => {
  it("keeps plugin details collapsed until asked", async () => {
    renderPanel();
    const toggle = await screen.findByRole("button", { name: "Details for Studio Metadata" });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(screen.getByLabelText("Base URL")).not.toBeVisible();
    await openDetails();
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByLabelText("Base URL")).toBeVisible();
  });

  it("keeps an unsaved config draft when Details are closed and reopened", async () => {
    const user = userEvent.setup();
    renderPanel();
    await openDetails();
    const input = screen.getByLabelText("Base URL");
    await user.clear(input);
    await user.type(input, "https://draft.example.org");

    await openDetails();
    expect(screen.getByLabelText("Base URL")).not.toBeVisible();
    await openDetails();

    expect(screen.getByLabelText("Base URL")).toBeVisible();
    expect(screen.getByLabelText("Base URL")).toHaveValue("https://draft.example.org");
    expect(screen.getByRole("button", { name: "Save configuration" })).toBeEnabled();
  });

  it("keeps other cards' drafts and key inputs through a provider-key refresh", async () => {
    const user = userEvent.setup();
    const secondKeyed: PluginStandingFixture = {
      ...standingPlugin("lyrics", "Lyrics Metadata", "First-Party", "Trusted"),
      scrapers: [
        {
          ...keyedPlugin.scrapers[0],
          pluginID: "lyrics",
          scraperID: "lyrics-main",
          displayName: "Sample",
          authRef: "sample-api-key",
        },
      ],
    };
    mockConsoleConfig({ ...config, plugins: [activePlugin, keyedPlugin, secondKeyed] });
    vi.mocked(setScraperCredential).mockResolvedValue({
      authRef: "example-api-key",
      credentialConfigured: true,
      credentialStatus: "configured",
      scraperIDs: ["catalog-movies", "catalog-tv"],
    });
    renderPanel();
    await openDetails();
    const draft = screen.getByLabelText("Base URL");
    await user.clear(draft);
    await user.type(draft, "https://draft.example.org");
    const otherKey = within(
      screen.getByRole("article", { name: "Lyrics Metadata" }),
    ).getByLabelText("Sample API key");
    await user.type(otherKey, "other-key-draft");

    // Hold the refresh the key save triggers, so the loading state is observable.
    const refreshed = deferred<ConsoleConfigInfo>();
    vi.mocked(fetchConsoleConfig).mockReturnValueOnce(refreshed.promise);
    const card = screen.getByRole("article", { name: "Catalog Metadata" });
    await user.type(within(card).getByLabelText("Example API key"), "test-key-value");
    await user.click(within(card).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(fetchConsoleConfig).toHaveBeenCalledTimes(2));

    // Still the same mounted fields while the refresh is in flight.
    expect(draft).toBeInTheDocument();
    expect(draft).toHaveValue("https://draft.example.org");
    expect(otherKey).toBeInTheDocument();
    expect(otherKey).toHaveValue("other-key-draft");

    await act(async () => {
      refreshed.resolve(
        withoutStanding({ ...config, plugins: [activePlugin, keyedPlugin, secondKeyed] }),
      );
    });
    await waitFor(() => expect(within(card).getByLabelText("Example API key")).toHaveValue(""));
    expect(draft).toBeInTheDocument();
    expect(draft).toHaveValue("https://draft.example.org");
    expect(otherKey).toHaveValue("other-key-draft");
  });

  it("does not nag for a key when no Library uses the plugin (CORE-2311)", async () => {
    mockConsoleConfig({ ...config, plugins: [keyedPlugin] });
    mockLibraryPlugins([]);
    renderPanel();

    const card = await screen.findByRole("article", { name: "Catalog Metadata" });
    await waitFor(() => expect(fetchLibraries).toHaveBeenCalled());
    await waitFor(() => expect(within(card).queryByText("Key needed")).not.toBeInTheDocument());
  });

  it("keeps an unused plugin's keys folded while the Libraries are still loading (CORE-5036)", async () => {
    mockConsoleConfig({ ...config, plugins: [keyedPlugin] });
    const libraries = deferred<Awaited<ReturnType<typeof fetchLibraries>>>();
    vi.mocked(fetchLibraries).mockReturnValue(libraries.promise);
    renderPanel();

    const card = await screen.findByRole("article", { name: "Catalog Metadata" });
    const keys = within(card).getByRole("heading", { name: /^Provider keys/ });
    expect(keys.closest("details")).not.toHaveAttribute("open");
    await act(async () => libraries.resolve([]));
    expect(keys.closest("details")).not.toHaveAttribute("open");
  });

  it("labels a key the plugin can match without as optional (CORE-2311)", async () => {
    const optional = {
      ...keyedPlugin,
      scrapers: (keyedPlugin.scrapers ?? []).map((scraper) => ({
        ...scraper,
        credentialRequired: false,
      })),
    };
    mockConsoleConfig({ ...config, plugins: [optional] });
    renderPanel();

    const card = await screen.findByRole("article", { name: "Catalog Metadata" });
    await openDetails("Catalog Metadata");
    // Nothing is missing, so the keys stay folded behind their count (CORE-5036).
    expect(within(card).getByText(/^Keys set: \d+ of 1$/)).toBeVisible();
    expect(within(card).getByText("Optional")).not.toBeVisible();
    await userEvent.setup().click(within(card).getByText(/^Keys set:/));
    expect(within(card).getByText("Optional")).toBeVisible();
    expect(within(card).queryByText("Missing")).not.toBeInTheDocument();
    expect(within(card).queryByText("Key needed")).not.toBeInTheDocument();
  });

  it("tells a provider's personal key apart from its main key (CORE-5036)", async () => {
    mockConsoleConfig({
      ...config,
      plugins: [
        {
          ...keyedPlugin,
          scrapers: (keyedPlugin.scrapers ?? []).map((scraper) => ({
            ...scraper,
            clientAuth: {
              authRef: "example-client-key",
              authStyle: "header",
              credentialConfigured: false,
              credentialStatus: "missing",
            },
          })),
        },
      ],
    });
    renderPanel();

    const card = await screen.findByRole("article", { name: "Catalog Metadata" });
    expect(within(card).getByText("Example")).toBeVisible();
    expect(within(card).getAllByText("Example personal key").length).toBeGreaterThan(0);
    expect(within(card).getByLabelText("Example personal key")).toBeVisible();
  });

  it("shows a missing provider key in the card with a human label", async () => {
    const user = userEvent.setup();
    mockConsoleConfig({ ...config, plugins: [keyedPlugin] });
    vi.mocked(setScraperCredential).mockResolvedValue({
      authRef: "example-api-key",
      credentialConfigured: true,
      credentialStatus: "configured",
      scraperIDs: ["catalog-movies", "catalog-tv"],
    });
    renderPanel();

    const card = await screen.findByRole("article", { name: "Catalog Metadata" });
    expect(within(card).getByText("Key needed")).toBeVisible();
    expect(within(card).getByText("Example")).toBeVisible();
    expect(within(card).getByText("Sent only to api.example.org")).toBeVisible();
    // One field per AuthRef, not per scraper.
    const field = within(card).getByLabelText("Example API key");
    expect(field).toHaveAttribute("type", "password");
    await user.type(field, "test-key-value");
    await user.click(within(card).getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(setScraperCredential).toHaveBeenCalledWith("example-api-key", "test-key-value"),
    );
    await waitFor(() => expect(field).toHaveValue(""));
  });

  it("names a plugin-declared credential and links where to get it", async () => {
    // CORE-1127: the plugin labels its credential (a subscriber PIN here) and
    // links its sign-up page; the field stays write-only like any other key.
    const help = {
      label: { en: "Example subscriber PIN" },
      helpURL: "https://subscribe.example.org",
      helpLabel: { en: "Subscribe at example.org" },
    };
    mockConsoleConfig({
      ...config,
      plugins: [
        {
          ...keyedPlugin,
          scrapers: keyedPlugin.scrapers.map((row) => ({ ...row, credentialHelp: help })),
        },
      ],
    });
    renderPanel();

    const card = await screen.findByRole("article", { name: "Catalog Metadata" });
    const field = within(card).getByLabelText("Example subscriber PIN");
    expect(field).toHaveAttribute("type", "password");
    expect(field).toHaveValue("");
    const link = within(card).getByRole("link", { name: "Subscribe at example.org" });
    expect(link).toHaveAttribute("href", "https://subscribe.example.org");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
  });

  it("does not link a credential help page that is not https", async () => {
    mockConsoleConfig({
      ...config,
      plugins: [
        {
          ...keyedPlugin,
          scrapers: keyedPlugin.scrapers.map((row) => ({
            ...row,
            credentialHelp: {
              label: "Example subscriber PIN",
              helpURL: "javascript:alert(1)",
              helpLabel: "Subscribe",
            },
          })),
        },
      ],
    });
    renderPanel();

    const card = await screen.findByRole("article", { name: "Catalog Metadata" });
    expect(within(card).getByLabelText("Example subscriber PIN")).toBeVisible();
    expect(within(card).queryByRole("link", { name: "Subscribe" })).toBeNull();
  });

  it("renders a separate https signupURL link when it differs from helpURL (CORE-4284)", async () => {
    mockConsoleConfig({
      ...config,
      plugins: [
        {
          ...keyedPlugin,
          scrapers: keyedPlugin.scrapers.map((row) => ({
            ...row,
            credentialHelp: {
              label: "Example API key",
              helpURL: "https://docs.example.org/keys",
              helpLabel: "Read key docs",
              signupURL: "https://signup.example.org/keys",
            },
          })),
        },
      ],
    });
    renderPanel();

    const card = await screen.findByRole("article", { name: "Catalog Metadata" });
    expect(within(card).getByRole("link", { name: "Read key docs" })).toHaveAttribute(
      "href",
      "https://docs.example.org/keys",
    );
    const signup = within(card).getByRole("link", { name: "Get a key" });
    expect(signup).toHaveAttribute("href", "https://signup.example.org/keys");
    expect(signup).toHaveAttribute("target", "_blank");
    expect(signup).toHaveAttribute("rel", "noopener noreferrer");
  });

  it("says Disable stops a built-in key and shows the disabled state", async () => {
    // CORE-1540: an official build answers this AuthRef with a built-in key, so
    // the row reads configured with no owner key saved. Disable must say it
    // stops the provider rather than falling back to that key.
    const user = userEvent.setup();
    const withStatus = (credentialStatus: string): PluginStandingFixture => ({
      ...keyedPlugin,
      scrapers: (keyedPlugin.scrapers ?? []).map((row) => ({
        ...row,
        credentialConfigured: credentialStatus === "configured",
        credentialStatus,
      })),
    });
    mockConsoleConfig({ ...config, plugins: [withStatus("configured")] });
    vi.mocked(disableScraperCredential).mockResolvedValue({
      authRef: "example-api-key",
      credentialConfigured: false,
      credentialStatus: "disabled",
      scraperIDs: ["catalog-movies", "catalog-tv"],
    });
    renderPanel();

    const card = await screen.findByRole("article", { name: "Catalog Metadata" });
    // Keys fold once they are all set (CORE-5036).
    await user.click(within(card).getByRole("heading", { name: /^Provider keys/ }));
    const disable = within(card).getByRole("button", { name: "Disable" });
    expect(disable).toHaveAccessibleDescription(
      "Disable stops all requests to this provider. It does not fall back to a key built into the server.",
    );

    mockConsoleConfig({ ...config, plugins: [withStatus("disabled")] });
    await user.click(disable);
    await waitFor(() => expect(disableScraperCredential).toHaveBeenCalledWith("example-api-key"));
    expect(await within(card).findByText("Disabled")).toBeVisible();
    expect(
      within(card).getByText(
        "Disabled: no requests go to this provider, even with a key built into the server. Save a key to turn it back on.",
      ),
    ).toBeVisible();
    expect(within(card).queryByRole("button", { name: "Disable" })).not.toBeInTheDocument();
    expect(within(card).queryByText("Key needed")).not.toBeInTheDocument();
    // Saving an owner key is still the way back.
    expect(within(card).getByLabelText("Example API key")).toBeEnabled();
  });

  it("renders typed config, permissions, status, and action descriptors", async () => {
    renderPanel();
    await openDetails();

    expect(await screen.findAllByText("Studio Metadata")).not.toHaveLength(0);
    // Config field labels.
    expect(screen.getByLabelText("Fetch artwork")).toBeVisible();
    // Permission inventory with the high-risk chip.
    expect(screen.getByText("net.outbound")).toBeVisible();
    expect(screen.getByText("High risk")).toBeVisible();
    // Status row state, localized from the server-provided state string.
    expect(screen.getByText("Degraded")).toBeVisible();
    // Action descriptors with risk labels.
    expect(screen.getByText("Refresh catalog")).toBeVisible();
    expect(screen.getByText("Purge cached metadata")).toBeVisible();
    expect(screen.getByText("High")).toBeVisible();
  });

  it("renders a provenance chip and trust badge for each provenance class", async () => {
    const user = userEvent.setup();
    const cases = [
      {
        name: "Beamfall Plugin",
        plugin: standingPlugin("beamfall-plugin", "Beamfall Plugin", "First-Party", "Trusted"),
        provenance: "First-party",
        trust: "Trusted",
      },
      {
        name: "Registry Plugin",
        plugin: standingPlugin("registry-plugin", "Registry Plugin", "Third-Party", "Revoked"),
        provenance: "Third-party",
        trust: "Verification failed",
      },
      {
        name: "Local Plugin",
        plugin: standingPlugin("local-plugin", "Local Plugin", "Sideloaded", "Unsigned"),
        provenance: "Sideloaded",
        trust: "Unsigned",
      },
    ];
    mockConsoleConfig({ ...config, plugins: cases.map(({ plugin }) => plugin) });
    renderPanel();

    for (const expected of cases) {
      const toggle = await screen.findByRole("switch", { name: expected.name });
      const row = toggle.closest<HTMLElement>(".console-control-row");
      if (!row) throw new Error("Plugin row missing.");
      expect(within(row).getByText(expected.provenance)).toBeVisible();
      expect(within(row).getByText(expected.trust)).toBeVisible();
    }
    const signal = vi.mocked(fetchConsoleConfig).mock.calls[0]?.[0];
    expect(signal).toBeInstanceOf(AbortSignal);
    expect(graphql).toHaveBeenCalledWith(
      expect.stringContaining("provenance trustState"),
      {},
      signal,
    );

    const revokedToggle = screen.getByRole("switch", { name: "Registry Plugin" });
    const revokedRow = revokedToggle.closest<HTMLElement>(".console-control-row");
    if (!revokedRow) throw new Error("Revoked plugin row missing.");
    await user.click(within(revokedRow).getByText("Verification failed"));
    expect(within(revokedRow).getByText("Key revoked")).toBeVisible();
  });

  it("shows tamper detail and consolidates unrecognized trust into one banner", async () => {
    const user = userEvent.setup();
    mockConsoleConfig({
      ...config,
      plugins: [
        standingPlugin("tampered-plugin", "Tampered Plugin", "Sideloaded", "Tampered"),
        standingPlugin("unknown-plugin", "Unknown Plugin", "Sideloaded", "Unrecognized"),
        standingPlugin("unknown-plugin-2", "Unknown Plugin 2", "Sideloaded", "Unrecognized"),
      ],
    });
    renderPanel();

    const tamperedToggle = await screen.findByRole("switch", { name: "Tampered Plugin" });
    const tamperedRow = tamperedToggle.closest<HTMLElement>(".console-control-row");
    if (!tamperedRow) throw new Error("Tampered plugin row missing.");
    await user.click(within(tamperedRow).getByText("Verification failed"));
    expect(within(tamperedRow).getByText("Signature invalid")).toBeVisible();

    const unknownToggle = screen.getByRole("switch", { name: "Unknown Plugin" });
    const unknownRow = unknownToggle.closest<HTMLElement>(".console-control-row");
    if (!unknownRow) throw new Error("Unrecognized plugin row missing.");
    expect(within(unknownRow).getByText("Sideloaded")).toBeVisible();
    expect(within(unknownRow).queryByText("Verification failed")).not.toBeInTheDocument();
    expect(within(unknownRow).queryByText("Unrecognized")).not.toBeInTheDocument();
    const unknownToggle2 = screen.getByRole("switch", { name: "Unknown Plugin 2" });
    const unknownRow2 = unknownToggle2.closest<HTMLElement>(".console-control-row");
    if (!unknownRow2) throw new Error("Second unrecognized plugin row missing.");
    expect(within(unknownRow2).queryByText("Unrecognized")).not.toBeInTheDocument();
    expect(screen.getAllByText("Update your server to refresh plugin trust.")).toHaveLength(1);
    expect(screen.getAllByRole("status")).toHaveLength(1);
  });

  it("warns when plugin standing cannot be loaded", async () => {
    vi.mocked(graphql).mockRejectedValue(new Error("standing unavailable"));
    renderPanel();

    expect(await screen.findAllByText("Studio Metadata")).not.toHaveLength(0);
    expect(screen.getByRole("alert")).toHaveTextContent("Plugin trust information is unavailable.");
    expect(screen.queryByText("Third-party")).not.toBeInTheDocument();
  });

  it("warns when plugin standing is incomplete", async () => {
    const first = standingPlugin("first-plugin", "First Plugin", "First-Party", "Trusted");
    const second = standingPlugin("second-plugin", "Second Plugin", "Third-Party", "Trusted");
    mockConsoleConfig({ ...config, plugins: [first, second] });
    vi.mocked(graphql).mockResolvedValue({
      consoleConfig: {
        plugins: [{ id: first.id, provenance: first.provenance, trustState: first.trustState }],
      },
    });
    renderPanel();

    const firstToggle = await screen.findByRole("switch", { name: "First Plugin" });
    const firstRow = firstToggle.closest<HTMLElement>(".console-control-row");
    if (!firstRow) throw new Error("First plugin row missing.");
    expect(within(firstRow).getByText("First-party")).toBeVisible();
    expect(screen.getByRole("alert")).toHaveTextContent("Plugin trust information is unavailable.");
  });

  it("preserves prior standing and warns when an action cannot refresh it", async () => {
    const user = userEvent.setup();
    renderPanel();
    expect(await screen.findByText("Third-party")).toBeVisible();
    vi.mocked(graphql).mockRejectedValue(new Error("standing refresh unavailable"));

    await user.click(screen.getByRole("switch", { name: "Studio Metadata" }));

    await waitFor(() => expect(setPluginActive).toHaveBeenCalledWith("studio-meta", false));
    expect(screen.getByText("Third-party")).toBeVisible();
    expect(screen.getByRole("alert")).toHaveTextContent("Plugin trust information is unavailable.");
  });

  it("aborts and drops a post-mutation standing read from a departed Admin epoch", async () => {
    const admin = new AbortController();
    const replacement = new AbortController();
    const staleStanding = deferred<{
      consoleConfig: { plugins: Array<{ id: string; provenance: string; trustState: string }> };
    }>();
    setAdminEpochSignal(admin.signal);
    vi.mocked(graphql)
      .mockResolvedValueOnce({
        consoleConfig: {
          plugins: [
            {
              id: activePlugin.id,
              provenance: activePlugin.provenance,
              trustState: activePlugin.trustState,
            },
          ],
        },
      })
      .mockReturnValueOnce(staleStanding.promise)
      .mockResolvedValueOnce({ runPluginLifecycleAction: { pluginID: activePlugin.id } })
      .mockResolvedValueOnce({
        consoleConfig: {
          plugins: [
            {
              id: activePlugin.id,
              provenance: "Sideloaded",
              trustState: "Unsigned",
            },
          ],
        },
      });

    const user = userEvent.setup();
    renderPanel();
    expect(await screen.findByText("Third-party")).toBeVisible();
    await openDetails();

    await user.click(screen.getByRole("switch", { name: "Studio Metadata" }));
    await waitFor(() => expect(graphql).toHaveBeenCalledTimes(2));
    const standingSignal = vi.mocked(graphql).mock.calls[1]?.[2];

    admin.abort();
    setAdminEpochSignal(replacement.signal);
    await waitFor(() => expect(standingSignal?.aborted).toBe(true));

    await user.click(screen.getAllByRole("button", { name: "Run" })[0]);
    await waitFor(() => expect(graphql).toHaveBeenCalledTimes(4));
    const replacementSignal = vi.mocked(graphql).mock.calls[3]?.[2];
    expect(replacementSignal).toBeInstanceOf(AbortSignal);
    expect(replacementSignal?.aborted).toBe(false);
    expect(await screen.findByText("Sideloaded")).toBeVisible();
    expect(screen.getByText("Unsigned")).toBeVisible();

    await act(async () => {
      staleStanding.resolve({
        consoleConfig: {
          plugins: [
            {
              id: activePlugin.id,
              provenance: "First-Party",
              trustState: "Tampered",
            },
          ],
        },
      });
      await staleStanding.promise;
    });

    expect(screen.getByText("Sideloaded")).toBeVisible();
    expect(screen.getByText("Unsigned")).toBeVisible();
    expect(screen.queryByText("Third-party")).not.toBeInTheDocument();
    expect(screen.queryByText("First-party")).not.toBeInTheDocument();
    expect(screen.queryByText("Verification failed")).not.toBeInTheDocument();
  });

  it("saves edited config through setPluginConfig", async () => {
    const user = userEvent.setup();
    renderPanel();
    await openDetails();
    await screen.findByLabelText("Base URL");

    const input = screen.getByLabelText("Base URL");
    await user.clear(input);
    await user.type(input, "https://new.example.org");
    await user.click(screen.getByRole("button", { name: "Save configuration" }));

    await waitFor(() =>
      expect(setPluginConfig).toHaveBeenCalledWith(
        "studio-meta",
        { baseURL: "https://new.example.org" },
        [],
      ),
    );
  });

  it("preserves flag and number JSON scalar types when saving config", async () => {
    const user = userEvent.setup();
    mockConsoleConfig({
      ...config,
      plugins: [
        {
          ...activePlugin,
          config: [
            ...(activePlugin.config ?? []),
            {
              name: "limit",
              type: "number",
              label: "Result limit",
              required: true,
              value: "12",
              configured: true,
            },
          ],
        },
      ],
    });
    renderPanel();
    await openDetails();

    const flag = screen.getByRole("switch", { name: "Fetch artwork" });
    expect(flag).toBeChecked();
    await user.click(flag);
    const limit = screen.getByLabelText("Result limit");
    expect(limit).toHaveAttribute("type", "number");
    await user.clear(limit);
    await user.type(limit, "24.5");
    await user.click(screen.getByRole("button", { name: "Save configuration" }));

    await waitFor(() =>
      expect(setPluginConfig).toHaveBeenCalledWith(
        "studio-meta",
        { fetchArtwork: false, limit: 24.5 },
        [],
      ),
    );
  });

  it("keeps invalid required and non-finite values in the host editor", async () => {
    const user = userEvent.setup();
    mockConsoleConfig({
      ...config,
      plugins: [
        {
          ...activePlugin,
          config: [
            {
              name: "limit",
              type: "number",
              label: "Result limit",
              required: true,
              value: "12",
              configured: true,
            },
          ],
        },
      ],
    });
    renderPanel();
    await openDetails();

    const limit = screen.getByLabelText("Result limit");
    await user.clear(limit);
    await user.click(screen.getByRole("button", { name: "Save configuration" }));

    expect(setPluginConfig).not.toHaveBeenCalled();
    expect(screen.getByRole("status")).toHaveTextContent(
      "Could not save the plugin configuration.",
    );

    fireEvent.change(limit, { target: { value: "1e999" } });
    await user.click(screen.getByRole("button", { name: "Save configuration" }));
    expect(setPluginConfig).not.toHaveBeenCalled();
  });

  it("disables config editing for an inactive plugin", async () => {
    mockConsoleConfig({
      ...config,
      plugins: [{ ...activePlugin, active: false }],
    });
    renderPanel();
    await openDetails();

    expect(await screen.findByLabelText("Base URL")).toBeDisabled();
    expect(screen.getByRole("button", { name: "Save configuration" })).toBeDisabled();
  });

  it("runs action descriptors through runPluginAction", async () => {
    const user = userEvent.setup();
    renderPanel();
    await openDetails();
    await screen.findByText("Refresh catalog");

    // The info-risk action runs without a confirm dialog (first "Run" button).
    await user.click(screen.getAllByRole("button", { name: "Run" })[0]);

    await waitFor(() =>
      expect(graphql).toHaveBeenCalledWith(expect.stringContaining("runPluginLifecycleAction"), {
        pluginID: "studio-meta",
        actionID: "refresh",
      }),
    );
  });

  it("localizes Core's status states and shows a plugin's own state as sent (CORE-2222)", async () => {
    mockConsoleConfig({
      ...config,
      plugins: [
        {
          ...activePlugin,
          status: [
            { id: "activation", label: "Activation", state: "enabled" },
            { id: "credential-key", label: "Credential", state: "missing", detail: "API key" },
            { id: "endpoint-movies", label: "Movies", state: "declared" },
            { id: "warmup", label: "Warm-up", state: "warming" },
          ],
        },
      ],
    });
    renderPanel();
    await openDetails();

    expect(await screen.findByText("Enabled")).toBeVisible();
    expect(screen.getByText("Missing")).toBeVisible();
    expect(screen.getByText("Declared")).toBeVisible();
    expect(screen.getByText("warming")).toBeVisible();
    expect(screen.queryByText("enabled")).not.toBeInTheDocument();
  });

  it("names an action's required permissions by their declared labels (CORE-2222)", async () => {
    renderPanel();
    await openDetails();
    await screen.findByText("Refresh catalog");

    expect(screen.getByText("Requires Outbound network")).toBeVisible();
    expect(screen.queryByText("Requires net.outbound")).not.toBeInTheDocument();
  });

  it("confirms an action ran once Core accepts it (CORE-2222)", async () => {
    const user = userEvent.setup();
    renderPanel();
    await openDetails();
    await screen.findByText("Refresh catalog");
    expect(screen.queryByText("Action ran.")).not.toBeInTheDocument();

    await user.click(screen.getAllByRole("button", { name: "Run" })[0]);

    expect(await screen.findByText("Action ran.")).toBeVisible();
  });

  // feature:plugin-entity-lifecycle (ADR-0104: deactivate keeps data, uninstall purges after confirm)
  it("purges plugin data through uninstallPluginData after confirmation", async () => {
    const user = userEvent.setup();
    renderPanel();
    await openDetails();

    // The destructive Uninstall trigger opens a confirm dialog; only the
    // confirmed action calls the mutation (HARD invariant #6 / ADR-0104).
    const trigger = await screen.findByRole("button", {
      name: "Uninstall (purge data)",
    });
    await user.click(trigger);

    expect(await screen.findByText("Uninstall this plugin and purge its data?")).toBeVisible();
    expect(uninstallPluginData).not.toHaveBeenCalled();

    // The dialog's confirm action (the second matching button) runs the purge.
    const confirms = screen.getAllByRole("button", {
      name: "Uninstall (purge data)",
    });
    await user.click(confirms[confirms.length - 1]);

    await waitFor(() => expect(uninstallPluginData).toHaveBeenCalledWith("studio-meta"));
  });

  it("deactivates through the card switch without purging data", async () => {
    const user = userEvent.setup();
    renderPanel();

    await user.click(await screen.findByRole("switch", { name: "Studio Metadata" }));

    await waitFor(() => expect(setPluginActive).toHaveBeenCalledWith("studio-meta", false));
    expect(uninstallPluginData).not.toHaveBeenCalled();
  });

  it("allows toggling compiled first-party plugin controls", async () => {
    const user = userEvent.setup();
    mockConsoleConfig({
      ...config,
      plugins: [{ ...activePlugin, id: "filmtv", displayName: "Film and TV" }],
    });
    renderPanel();

    const toggle = await screen.findByRole("switch", { name: "Film and TV" });
    expect(toggle).toBeEnabled();

    await user.click(toggle);
    await waitFor(() => expect(setPluginActive).toHaveBeenCalledWith("filmtv", false));
  });

  it("keeps non-built-in plugin controls interactive", async () => {
    const user = userEvent.setup();
    renderPanel();

    await user.click(await screen.findByRole("switch", { name: "Studio Metadata" }));

    await waitFor(() => expect(setPluginActive).toHaveBeenCalledWith("studio-meta", false));
    await waitFor(() => expect(graphql).toHaveBeenCalledTimes(2));
    expect(screen.getByText("Third-party")).toBeVisible();
  });
});

describe("Plugins in the Normal view (CORE-1117)", () => {
  beforeEach(() => setAdvancedSettings(false));

  it("keeps config and status but leaves permissions, actions and uninstall to Advanced", async () => {
    renderPanel();
    await openDetails();

    expect(screen.getByLabelText("Base URL")).toBeVisible();
    expect(screen.getByText("Endpoint")).toBeVisible();
    expect(screen.queryByText("net.outbound")).not.toBeInTheDocument();
    expect(screen.queryByText("Refresh catalog")).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Uninstall (purge data)" }),
    ).not.toBeInTheDocument();

    act(() => setAdvancedSettings(true));
    expect(screen.getByText("Refresh catalog")).toBeVisible();
    expect(screen.getByRole("button", { name: "Uninstall (purge data)" })).toBeVisible();
  });

  it("hides routine provenance and trust chips but always shows a trust warning", async () => {
    mockConsoleConfig({
      ...config,
      plugins: [
        standingPlugin("trusted", "Trusted Plugin", "First-Party", "Trusted"),
        standingPlugin("unsigned", "Unsigned Plugin", "Sideloaded", "Unsigned"),
      ],
    });
    renderPanel();
    await screen.findByText("Trusted Plugin");

    expect(screen.queryByText("First-party")).not.toBeInTheDocument();
    expect(screen.queryByText("Trusted")).not.toBeInTheDocument();
    expect(screen.getByText("Unsigned")).toBeVisible();
  });

  // CORE-2322: plugins built into the server have no artifact to sign; their
  // Unsigned standing is not a warning.
  it("shows no Unsigned warning on a First-Party plugin built into the server", async () => {
    mockConsoleConfig({
      ...config,
      plugins: [standingPlugin("filmtv", "Film & TV", "First-Party", "Unsigned")],
    });
    renderPanel();
    await screen.findByText("Film & TV");
    expect(screen.queryByText("Unsigned")).not.toBeInTheDocument();
  });

  it("drops the Details toggle when Normal would open an empty panel", async () => {
    mockConsoleConfig({
      ...config,
      plugins: [
        { ...standingPlugin("bare", "Bare Plugin", "First-Party", "Trusted"), controlPolicy: "" },
      ],
    });
    renderPanel();
    await screen.findByText("Bare Plugin");

    expect(
      screen.queryByRole("button", { name: "Details for Bare Plugin" }),
    ).not.toBeInTheDocument();
    act(() => setAdvancedSettings(true));
    expect(screen.getByRole("button", { name: "Details for Bare Plugin" })).toBeVisible();
  });

  it("manages integration worker grants, update source, apply-update, and confirmed disable", async () => {
    const user = userEvent.setup();
    act(() => setAdvancedSettings(true));

    const workerBase = {
      pluginID: "studio-meta",
      version: "1.2.0",
      artifactSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      state: "running",
      lastError: "last sync timed out",
      installed: true,
      grants: [
        {
          kind: "read-catalog",
          highRisk: true,
          approved: false,
          boundProfileID: "",
          allLibraries: false,
        },
      ],
      updateSource: {
        kind: "url",
        location: "https://plugins.example.invalid/studio-meta.tar.gz",
        pinKind: "hash",
        pin: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
      },
      lifecycleActions: ["apply-update", "disable"],
    };

    vi.mocked(graphql).mockImplementation(async (query: string, vars?: Record<string, unknown>) => {
      if (query.includes("ConsolePluginStanding")) {
        return {
          consoleConfig: {
            plugins: [{ id: "studio-meta", provenance: "Third-Party", trustState: "Trusted" }],
          },
        };
      }
      if (query.includes("pluginWorker(")) {
        return { pluginWorker: workerBase };
      }
      if (query.includes("approvePluginPermission(")) {
        return {
          approvePluginPermission: {
            ...workerBase,
            grants: [
              {
                kind: "read-catalog",
                highRisk: true,
                approved: Boolean(vars?.approved),
                boundProfileID: String(vars?.boundProfileID ?? ""),
                allLibraries: Boolean(vars?.allLibraries),
              },
            ],
          },
        };
      }
      if (query.includes("setPluginUpdateSource(")) {
        return {
          setPluginUpdateSource: {
            ...workerBase,
            updateSource: {
              kind: String(vars?.kind ?? ""),
              location: String(vars?.location ?? ""),
              pinKind: String(vars?.pinKind ?? ""),
              pin: String(vars?.pin ?? ""),
            },
          },
        };
      }
      if (query.includes("runPluginLifecycleAction(")) {
        return {
          runPluginLifecycleAction: {
            ...workerBase,
            state: vars?.action === "disable" ? "disabled" : "running",
          },
        };
      }
      return {};
    });

    renderPanel();
    await openDetails();
    await user.click(screen.getByRole("button", { name: "Manage worker" }));

    expect(await screen.findByText("Running")).toBeVisible();
    expect(screen.getByText("last sync timed out")).toBeVisible();

    await user.click(screen.getByRole("switch", { name: "read-catalog" }));
    await user.click(screen.getByRole("checkbox", { name: "All libraries" }));
    await user.click(screen.getByRole("button", { name: "Save grant" }));

    await waitFor(() =>
      expect(graphql).toHaveBeenCalledWith(
        expect.stringContaining("approvePluginPermission"),
        expect.objectContaining({
          pluginID: "studio-meta",
          kind: "read-catalog",
          approved: true,
          allLibraries: true,
          boundProfileID: "",
        }),
      ),
    );

    const locInput = screen.getByLabelText("Location");
    await user.clear(locInput);
    await user.type(locInput, "/srv/plugins/studio-meta");
    await user.selectOptions(screen.getByLabelText("Source type"), "folder");
    await user.click(screen.getByRole("button", { name: "Save source" }));

    await waitFor(() =>
      expect(graphql).toHaveBeenCalledWith(
        expect.stringContaining("setPluginUpdateSource"),
        expect.objectContaining({
          pluginID: "studio-meta",
          kind: "folder",
          location: "/srv/plugins/studio-meta",
          pinKind: "hash",
        }),
      ),
    );

    await user.click(screen.getByRole("button", { name: "Apply update" }));
    await waitFor(() =>
      expect(graphql).toHaveBeenCalledWith(
        expect.stringContaining("runPluginLifecycleAction"),
        expect.objectContaining({ pluginID: "studio-meta", action: "apply-update" }),
      ),
    );

    await user.click(screen.getByRole("button", { name: "Disable worker" }));
    const dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Disable worker" }));
    await waitFor(() =>
      expect(graphql).toHaveBeenCalledWith(
        expect.stringContaining("runPluginLifecycleAction"),
        expect.objectContaining({ pluginID: "studio-meta", action: "disable" }),
      ),
    );
  });
});

describe("Dynamic addon system controls", () => {
  it("submits ActionRow inputFields with localized confirmation copy", async () => {
    const user = userEvent.setup();
    mockConsoleConfig({
      ...config,
      plugins: [
        {
          ...activePlugin,
          actions: [
            {
              id: "sync-item",
              label: "Sync item",
              risk: "medium",
              inputFields: [
                {
                  name: "targetID",
                  type: "text",
                  label: "Target ID",
                  required: true,
                  configured: false,
                },
              ],
              confirmation: "Confirm target sync?",
            },
          ],
        },
      ],
    });
    renderPanel();
    await openDetails();

    await user.type(await screen.findByLabelText("Target ID"), "item-42");
    await user.click(screen.getByRole("button", { name: "Run" }));

    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText("Confirm plugin action")).toBeVisible();
    expect(within(dialog).getByText("Confirm target sync?")).toBeVisible();
    await user.click(within(dialog).getByRole("button", { name: "Run" }));

    await waitFor(() =>
      expect(graphql).toHaveBeenCalledWith(expect.stringContaining("runPluginLifecycleAction"), {
        pluginID: "studio-meta",
        actionID: "sync-item",
        inputs: { targetID: "item-42" },
      }),
    );
  });

  it("displays purged count banner after uninstallPluginData", async () => {
    const user = userEvent.setup();
    vi.mocked(uninstallPluginData).mockResolvedValue({
      ...withoutStanding(config),
      purged: 4,
    });
    renderPanel();
    await openDetails();

    await user.click(await screen.findByRole("button", { name: "Uninstall (purge data)" }));
    const confirms = await screen.findAllByRole("button", { name: "Uninstall (purge data)" });
    await user.click(confirms[confirms.length - 1]);

    expect(await screen.findByText("Uninstalled studio-meta (4 purged).")).toBeVisible();
  });

  it("manages worker outbound origins, signing-key source, and uninstalled worker setup", async () => {
    const user = userEvent.setup();
    const installedWorker = {
      pluginID: "studio-meta",
      version: "1.2.0",
      artifactSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      state: "running",
      lastError: "",
      installed: true,
      grants: [],
      outboundOrigins: [{ origin: "https://api.example.com", approved: false }],
      updateSource: {
        kind: "url",
        location: "https://plugins.example.invalid/studio-meta.tar.gz",
        pinKind: "hash",
        pin: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
      },
      lifecycleActions: [
        "check-update",
        "stage-update",
        "apply-update",
        "restart-worker",
        "test-connection",
        "disable",
      ],
    };

    vi.mocked(graphql).mockImplementation(async (query: string, vars?: Record<string, unknown>) => {
      if (query.includes("ConsolePluginStanding")) {
        return {
          consoleConfig: {
            plugins: [{ id: "studio-meta", provenance: "Third-Party", trustState: "Trusted" }],
          },
        };
      }
      if (query.includes("pluginWorker(")) {
        return { pluginWorker: installedWorker };
      }
      if (query.includes("setPluginOutboundOrigin(")) {
        return {
          setPluginOutboundOrigin: {
            ...installedWorker,
            outboundOrigins: [
              { origin: String(vars?.origin ?? ""), approved: Boolean(vars?.approved) },
            ],
          },
        };
      }
      if (query.includes("setPluginUpdateSource(")) {
        return {
          setPluginUpdateSource: {
            ...installedWorker,
            updateSource: {
              kind: String(vars?.kind ?? ""),
              location: String(vars?.location ?? ""),
              pinKind: String(vars?.pinKind ?? ""),
              pin: String(vars?.pin ?? ""),
            },
          },
        };
      }
      return { runPluginLifecycleAction: installedWorker };
    });

    renderPanel();
    await openDetails();
    await user.click(screen.getByRole("button", { name: "Manage worker" }));

    const originSwitch = await screen.findByRole("switch", { name: "https://api.example.com" });
    await user.click(originSwitch);
    await waitFor(() =>
      expect(graphql).toHaveBeenCalledWith(expect.stringContaining("setPluginOutboundOrigin"), {
        pluginID: "studio-meta",
        origin: "https://api.example.com",
        approved: true,
      }),
    );

    await user.selectOptions(screen.getByLabelText("Pin type"), "signing-key");
    const locInput = screen.getByLabelText("Location");
    await user.clear(locInput);
    await user.type(locInput, "https://plugins.example.invalid/signed.tar.gz");
    const pinInput = screen.getByLabelText("Pin value");
    await user.clear(pinInput);
    await user.type(pinInput, "key-1");
    await user.type(screen.getByLabelText("Signing public key"), "pub-hex");
    await user.type(screen.getByLabelText("Signature"), "sig-hex");
    await user.click(screen.getByRole("button", { name: "Save source" }));

    await waitFor(() =>
      expect(graphql).toHaveBeenCalledWith(
        expect.stringContaining("setPluginUpdateSource"),
        expect.objectContaining({
          pluginID: "studio-meta",
          pinKind: "signing-key",
          pin: "key-1",
          signingKey: "pub-hex",
          signature: "sig-hex",
        }),
      ),
    );
  });

  it("renders update source form when worker is not yet installed", async () => {
    const user = userEvent.setup();
    vi.mocked(graphql).mockImplementation(async (query: string) => {
      if (query.includes("ConsolePluginStanding")) {
        return {
          consoleConfig: {
            plugins: [{ id: "studio-meta", provenance: "Third-Party", trustState: "Trusted" }],
          },
        };
      }
      return {
        pluginWorker: {
          pluginID: "studio-meta",
          state: "not-installed",
          installed: false,
          grants: [],
          outboundOrigins: [],
          lifecycleActions: ["check-update", "stage-update", "apply-update", "disable"],
        },
      };
    });

    renderPanel();
    await openDetails();
    await user.click(screen.getByRole("button", { name: "Manage worker" }));

    expect(await screen.findByLabelText("Location")).toBeVisible();
    expect(screen.getByRole("button", { name: "Check update" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "Disable worker" })).not.toBeInTheDocument();
  });

  it("drives offline mode, catalog install, sideload, remove, and rollback in PluginAddonCatalogPanel", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchPluginRegistries).mockResolvedValue({
      offlineMode: false,
      pendingRestart: true,
      historyCount: 2,
      registries: [
        {
          id: "official",
          name: "Official",
          baseURL: "https://plugins.beamfall.org",
          publicKeys: [{ kid: "k1", publicKey: "abc" }],
          allowThirdParty: false,
          enabled: true,
        },
      ],
    });
    vi.mocked(fetchPluginCatalog).mockResolvedValue({
      stale: false,
      offlineMode: false,
      entries: [
        {
          registryID: "official",
          pluginID: "tmdb-addon",
          version: "1.0.0",
          sdkFloor: "1.0.0",
          sdkCeiling: "2.0.0",
          deliveryRef: "bundle.tar.gz",
          artifactSHA256: "deadbeef",
          license: "AGPL-3.0",
          installed: false,
          staged: false,
          stale: false,
        },
        {
          registryID: "official",
          pluginID: "existing-addon",
          version: "2.1.0",
          sdkFloor: "1.0.0",
          sdkCeiling: "2.0.0",
          deliveryRef: "bundle2.tar.gz",
          artifactSHA256: "cafebabe",
          license: "MIT",
          installed: true,
          installedVersion: "2.1.0",
          staged: false,
          stale: false,
        },
      ],
    });

    renderStore();
    expect(await screen.findByText("tmdb-addon")).toBeVisible();
    expect(
      screen.getByText(
        "Some plugin changes are waiting. Press Apply now, or they apply when the server next restarts.",
      ),
    ).toBeVisible();

    await user.click(screen.getByRole("switch", { name: "Offline mode" }));
    await waitFor(() => expect(setPluginRegistries).toHaveBeenCalledWith({ offlineMode: true }));

    await user.click(screen.getByRole("button", { name: "Install" }));
    await waitFor(() =>
      expect(installPluginFromCatalog).toHaveBeenCalledWith("tmdb-addon", {
        registryID: "official",
        version: "1.0.0",
      }),
    );

    await user.type(
      screen.getByLabelText("Or paste bundle JSON or base64"),
      "eyJpZCI6ImRlbW8ifQ==",
    );
    await user.type(screen.getByLabelText("Signature envelope (optional)"), "eyJzaWciOiJhIn0=");
    await user.click(screen.getByRole("button", { name: "Install file" }));
    let dialog = await screen.findByRole("alertdialog");
    expect(
      within(dialog).getByRole("heading", { name: "Install this plugin file?" }),
    ).toBeVisible();
    await user.click(within(dialog).getByRole("button", { name: "Install file" }));
    await waitFor(() =>
      expect(sideloadPlugin).toHaveBeenCalledWith("eyJpZCI6ImRlbW8ifQ==", true, "eyJzaWciOiJhIn0="),
    );

    await user.click(screen.getByRole("button", { name: "Remove" }));
    dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Remove" }));
    await waitFor(() => expect(removeInstalledPlugin).toHaveBeenCalledWith("existing-addon", true));

    await user.click(screen.getByRole("button", { name: "Undo last change (2)" }));
    dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Undo last change (2)" }));
    await waitFor(() => expect(rollbackPlugin).toHaveBeenCalledWith(true));
  });

  it("supports non-official registries with author keys, unsigned flag, mobile notice, and confirm install", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchPluginRegistries).mockResolvedValue({
      offlineMode: false,
      pendingRestart: false,
      historyCount: 0,
      registries: [
        {
          id: "community",
          name: "Community",
          baseURL: "https://addons.example.org",
          publicKeys: [{ kid: "comm-k1", publicKey: "regpub" }],
          authorKeys: [{ kid: "auth-1", publicKey: "authpub" }],
          allowThirdParty: true,
          allowUnsigned: true,
          official: false,
          enabled: true,
        },
      ],
    });
    vi.mocked(fetchPluginCatalog).mockResolvedValue({
      stale: false,
      offlineMode: false,
      entries: [
        {
          registryID: "community",
          pluginID: "community-comics",
          version: "1.2.0",
          sdkFloor: "1.0.0",
          sdkCeiling: "2.0.0",
          deliveryRef: "comics.bfp",
          artifactSHA256: "abc123",
          license: "MIT",
          official: false,
          installed: false,
          staged: false,
          stale: false,
        },
      ],
    });

    renderStore();
    expect(await screen.findByText("community-comics")).toBeVisible();
    expect(
      screen.getByText(
        "Third-party plugins work in the web app and on the server. The mobile apps run official plugins only.",
      ),
    ).toBeVisible();
    expect(screen.getAllByText("Third-party").length).toBeGreaterThanOrEqual(2);

    // Name and ID fields appear once a source URL is entered.
    expect(screen.queryByLabelText("Short name (ID)")).toBeNull();
    await user.type(screen.getByLabelText("Source URL"), "https://hb.example.org");
    await user.type(screen.getByLabelText("Short name (ID)"), "homebrew");
    await user.type(screen.getByLabelText("Display name"), "Homebrew");
    await user.click(screen.getByText("More options"));
    await user.type(screen.getByLabelText("Signing keys (one KID=KEY per line)"), "k2=pub2");
    await user.type(screen.getByLabelText("Developer keys (KID=KEY, optional)"), "a1=apub1");
    await user.click(screen.getByLabelText("Allow plugins from other developers"));
    await user.click(screen.getByLabelText("Allow unsigned plugins"));
    await user.click(screen.getByRole("button", { name: "Add source" }));
    await waitFor(() =>
      expect(setPluginRegistries).toHaveBeenCalledWith({
        registries: expect.arrayContaining([
          expect.objectContaining({
            id: "homebrew",
            allowThirdParty: true,
            allowUnsigned: true,
            publicKeys: [{ kid: "k2", publicKey: "pub2" }],
            authorKeys: [{ kid: "a1", publicKey: "apub1" }],
          }),
        ]),
      }),
    );

    await user.click(screen.getByRole("button", { name: "Install" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(
      within(dialog).getByRole("heading", {
        name: "Install a third-party plugin?",
      }),
    ).toBeVisible();
    await user.click(within(dialog).getByRole("button", { name: "Install" }));
    await waitFor(() =>
      expect(installPluginFromCatalog).toHaveBeenCalledWith("community-comics", {
        registryID: "community",
        version: "1.2.0",
        confirm: true,
      }),
    );
  });

  it("supports scoped config switching, conditional visibility, and override reset", async () => {
    const user = userEvent.setup();
    const scopedPlugin: PluginStandingFixture = {
      ...activePlugin,
      config: [
        {
          name: "mode",
          type: "text",
          label: "Mode",
          required: false,
          default: "auto",
          value: "auto",
          configured: false,
          scopes: ["server", "library"],
        },
        {
          name: "customTag",
          type: "text",
          label: "Custom tag",
          required: false,
          default: "",
          value: "",
          configured: false,
          scopes: ["server", "library"],
          visibleWhen: { field: "mode", equals: "custom" },
          advanced: true,
        },
      ],
    };
    mockConsoleConfig({
      ...config,
      plugins: [scopedPlugin],
    });
    vi.mocked(fetchLibraries).mockResolvedValue([
      {
        id: "lib-1",
        title: "Home Archive",
        pluginID: "studio-meta",
        previewClips: false,
        restricted: false,
      },
    ]);
    vi.mocked(fetchPluginConfig).mockResolvedValue({
      pluginID: "studio-meta",
      scope: "library",
      scopeID: "lib-1",
      fields: [
        {
          name: "mode",
          type: "text",
          label: "Mode",
          required: false,
          default: "auto",
          value: "custom",
          configured: true,
          scopes: ["server", "library"],
          effectiveSource: "library",
          inheritedValue: "auto",
          overridden: true,
        },
        {
          name: "customTag",
          type: "text",
          label: "Custom tag",
          required: false,
          default: "",
          value: "vip",
          configured: true,
          scopes: ["server", "library"],
          visibleWhen: { field: "mode", equals: "custom" },
          advanced: true,
          effectiveSource: "library",
          overridden: true,
        },
      ],
    });

    renderPanel();
    await openDetails();
    expect(screen.queryByLabelText("Custom tag")).not.toBeInTheDocument();

    const scopeTrigger = await screen.findByLabelText("Scope");
    await user.click(scopeTrigger);
    await user.click(await screen.findByRole("option", { name: "Home Archive" }));

    await waitFor(() =>
      expect(fetchPluginConfig).toHaveBeenCalledWith(
        "studio-meta",
        "library",
        "lib-1",
        expect.any(AbortSignal),
      ),
    );
    expect(await screen.findByLabelText("Custom tag")).toBeInTheDocument();
  });

  it("supports profile-scoped config switching, filtering, saving, and override reset", async () => {
    const user = userEvent.setup();
    const profileScopedPlugin: PluginStandingFixture = {
      ...activePlugin,
      config: [
        {
          name: "serverOnly",
          type: "text",
          label: "Server only",
          required: false,
          value: "srv",
          configured: true,
          scopes: ["server"],
        },
        {
          name: "subtitleStyle",
          type: "text",
          label: "Subtitle style",
          required: true,
          value: "clean",
          configured: true,
          scopes: ["server", "profile"],
        },
      ],
    };
    mockConsoleConfig({
      ...config,
      plugins: [profileScopedPlugin],
    });
    vi.mocked(fetchProfilesAdmin).mockResolvedValue([
      {
        id: "prof-1",
        name: "Alex",
        kind: "adult",
        libraryIDs: [],
        disabled: false,
      },
    ]);
    vi.mocked(fetchPluginConfig).mockResolvedValue({
      pluginID: "studio-meta",
      scope: "profile",
      scopeID: "prof-1",
      fields: [
        {
          name: "serverOnly",
          type: "text",
          label: "Server only",
          required: false,
          value: "srv",
          configured: true,
          scopes: ["server"],
        },
        {
          name: "subtitleStyle",
          type: "text",
          label: "Subtitle style",
          required: true,
          value: "bold",
          configured: true,
          scopes: ["server", "profile"],
          effectiveSource: "profile",
          inheritedValue: "clean",
          overridden: true,
        },
      ],
    });

    renderPanel();
    await openDetails();
    expect(screen.getByLabelText("Server only")).toBeVisible();

    const scopeTrigger = await screen.findByLabelText("Scope");
    await user.click(scopeTrigger);
    await user.click(await screen.findByRole("option", { name: "Alex" }));

    await waitFor(() =>
      expect(fetchPluginConfig).toHaveBeenCalledWith(
        "studio-meta",
        "profile",
        "prof-1",
        expect.any(AbortSignal),
      ),
    );
    expect(screen.queryByLabelText("Server only")).not.toBeInTheDocument();
    const styleInput = await screen.findByLabelText("Subtitle style");
    expect(styleInput).toHaveValue("bold");
    expect(screen.getByText("Overridden")).toBeVisible();

    await user.clear(styleInput);
    await user.type(styleInput, "large");
    await user.click(screen.getByRole("button", { name: "Save configuration" }));

    await waitFor(() =>
      expect(setPluginConfig).toHaveBeenCalledWith(
        "studio-meta",
        { subtitleStyle: "large" },
        [],
        "profile",
        "prof-1",
      ),
    );

    await user.click(screen.getByRole("button", { name: "Reset" }));
    await waitFor(() =>
      expect(setPluginConfig).toHaveBeenCalledWith(
        "studio-meta",
        {},
        ["subtitleStyle"],
        "profile",
        "prof-1",
      ),
    );
  });

  it("discovers registry signing keys via Fetch keys (TOFU) and reports errors inline", async () => {
    const user = userEvent.setup();
    renderStore();

    const fetchButton = await screen.findByRole("button", { name: "Fetch keys" });
    expect(fetchButton).toBeDisabled();

    const urlInput = screen.getByLabelText("Source URL");
    await user.type(urlInput, "https://registry.example.org");
    expect(fetchButton).toBeEnabled();

    vi.mocked(fetchPluginRegistryKeys).mockRejectedValueOnce(new Error("tls failure"));
    await user.click(fetchButton);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Could not fetch signing keys from that registry URL.",
    );

    vi.mocked(fetchPluginRegistryKeys).mockResolvedValueOnce([
      { kid: "k1", publicKey: "pub1" },
      { kid: "k2", publicKey: "pub2" },
    ]);
    await user.click(fetchButton);

    await waitFor(() =>
      expect(fetchPluginRegistryKeys).toHaveBeenCalledWith("https://registry.example.org"),
    );
    expect(screen.getByLabelText("Signing keys (one KID=KEY per line)")).toHaveValue(
      "k1=pub1\nk2=pub2",
    );

    // Fetch keys shows what it found and pre-fills the names from the URL.
    expect(screen.getByRole("status")).toHaveTextContent("Signing keys found: k1, k2.");
    expect(screen.getByLabelText("Display name")).toHaveValue("registry.example.org");
    const idInput = screen.getByLabelText("Short name (ID)");
    expect(idInput).toHaveValue("registry-example-org");
    await user.clear(idInput);
    await user.type(idInput, "community");
    await user.click(screen.getByRole("button", { name: "Add source" }));
    await waitFor(() =>
      expect(setPluginRegistries).toHaveBeenCalledWith({
        registries: [
          expect.objectContaining({
            id: "community",
            baseURL: "https://registry.example.org",
            publicKeys: [
              { kid: "k1", publicKey: "pub1" },
              { kid: "k2", publicKey: "pub2" },
            ],
          }),
        ],
      }),
    );
  });

  it("reads .bfp ZIP archives as base64 and .json files as UTF-8 text in Sideload", async () => {
    const user = userEvent.setup();
    renderStore();

    const fileInput = await screen.findByLabelText("Choose .bfp or JSON file");
    // Installing from a file is a developer option, folded away by default.
    await user.click(screen.getByText("Developer options"));
    expect(fileInput).toHaveAttribute("accept", ".bfp,.json,application/zip,application/json");

    // Binary .bfp archive larger than a 32 KiB chunk to verify stack-safe base64 encoding.
    const zipBytes = new Uint8Array(40_000);
    zipBytes.set([0x50, 0x4b, 0x03, 0x04, 0x14, 0x00], 0);
    const bfpFile = new File([zipBytes], "addon.bfp", { type: "application/zip" });
    await user.upload(fileInput, bfpFile);

    const artifactInput = screen.getByLabelText("Or paste bundle JSON or base64");
    await waitFor(() =>
      expect((artifactInput as HTMLInputElement).value.startsWith("UEsDBBQA")).toBe(true),
    );
    expect((artifactInput as HTMLInputElement).value).toHaveLength(53_336);
    expect(screen.getByText("Selected: addon.bfp (39.1 KB)")).toBeVisible();

    await user.click(screen.getByRole("button", { name: "Install file" }));
    const dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Install file" }));
    await waitFor(() =>
      expect(sideloadPlugin).toHaveBeenCalledWith(
        expect.stringMatching(/^UEsDBBQA/),
        true,
        undefined,
      ),
    );

    const jsonFile = new File(['{"id":"json-addon"}'], "addon.json", {
      type: "application/json",
    });
    await user.upload(fileInput, jsonFile);
    await waitFor(() => expect(artifactInput).toHaveValue('{"id":"json-addon"}'));
    expect(screen.getByText("Selected: addon.json (19 B)")).toBeVisible();
  });

  it("shows an error banner, disables saving, and avoids falling back to server fields when scoped config load fails", async () => {
    const user = userEvent.setup();
    const scopedPlugin: PluginStandingFixture = {
      ...activePlugin,
      config: [
        {
          name: "baseURL",
          type: "url",
          label: "Base URL",
          required: true,
          value: "https://meta.example.org",
          configured: true,
          scopes: ["server", "library"],
        },
      ],
    };
    mockConsoleConfig({
      ...config,
      plugins: [scopedPlugin],
    });
    vi.mocked(fetchLibraries).mockResolvedValue([
      {
        id: "lib-1",
        title: "Home Archive",
        pluginID: "studio-meta",
        previewClips: false,
        restricted: false,
      },
    ]);
    vi.mocked(fetchPluginConfig).mockRejectedValueOnce(new Error("scope read failed"));

    renderPanel();
    await openDetails();
    expect(await screen.findByLabelText("Base URL")).toHaveValue("https://meta.example.org");

    await user.click(await screen.findByLabelText("Scope"));
    await user.click(await screen.findByRole("option", { name: "Home Archive" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Could not load the configuration for this scope.",
    );
    expect(screen.queryByLabelText("Base URL")).toBeNull();
    expect(screen.getByRole("button", { name: "Save configuration" })).toBeDisabled();
    expect(setPluginConfig).not.toHaveBeenCalled();

    await user.click(screen.getByLabelText("Scope"));
    await user.click(await screen.findByRole("option", { name: "Server defaults" }));
    expect(await screen.findByLabelText("Base URL")).toHaveValue("https://meta.example.org");
  });

  it("validates required ActionRow inputFields before opening the confirmation dialog", async () => {
    const user = userEvent.setup();
    mockConsoleConfig({
      ...config,
      plugins: [
        {
          ...activePlugin,
          actions: [
            {
              id: "sync-item",
              label: "Sync item",
              risk: "medium",
              inputFields: [
                {
                  name: "targetID",
                  type: "text",
                  label: "Target ID",
                  required: true,
                  configured: false,
                },
                {
                  name: "limit",
                  type: "number",
                  label: "Item limit",
                  required: true,
                  min: 1,
                  configured: false,
                },
              ],
              confirmation: "Confirm target sync?",
            },
          ],
        },
      ],
    });
    renderPanel();
    await openDetails();

    await user.click(await screen.findByRole("button", { name: "Run" }));

    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Fill in all required fields with valid values before running this action.",
    );
    expect(graphql).not.toHaveBeenCalledWith(
      expect.stringContaining("runPluginLifecycleAction"),
      expect.anything(),
    );

    await user.type(screen.getByLabelText("Target ID"), "item-42");
    await user.type(screen.getByLabelText("Item limit"), "0");
    await user.click(screen.getByRole("button", { name: "Run" }));

    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Fill in all required fields with valid values before running this action.",
    );

    const limitInput = screen.getByLabelText("Item limit");
    await user.clear(limitInput);
    await user.type(limitInput, "2");
    await user.click(screen.getByRole("button", { name: "Run" }));

    const dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Run" }));
    await waitFor(() =>
      expect(graphql).toHaveBeenCalledWith(expect.stringContaining("runPluginLifecycleAction"), {
        pluginID: "studio-meta",
        actionID: "sync-item",
        inputs: { targetID: "item-42", limit: 2 },
      }),
    );
  });

  it("rejects empty .bfp uploads, rejects invalid UTF-8 bundles, and encodes multi-MB .bfp buffers safely", async () => {
    const user = userEvent.setup();
    renderStore();

    const fileInput = await screen.findByLabelText("Choose .bfp or JSON file");
    const artifactInput = screen.getByLabelText("Or paste bundle JSON or base64");

    const emptyBfp = new File([], "empty.bfp", { type: "application/zip" });
    await user.upload(fileInput, emptyBfp);

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "The selected bundle file is empty.",
    );
    expect(artifactInput).toHaveValue("");
    expect(screen.getByRole("button", { name: "Install file" })).toBeDisabled();
    expect(sideloadPlugin).not.toHaveBeenCalled();

    const badUtf8 = new File([new Uint8Array([0xff, 0xfe, 0x7b])], "bad.json", {
      type: "application/json",
    });
    await user.upload(fileInput, badUtf8);

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Could not read the selected bundle file.",
    );
    expect(artifactInput).toHaveValue("");

    const multiMb = new Uint8Array(4 * 1024 * 1024 + 2);
    multiMb.set([0x50, 0x4b, 0x03, 0x04], 0);
    const encoded = bytesToBase64(multiMb);
    expect(encoded.startsWith("UEsDBA")).toBe(true);
    expect(encoded).toHaveLength(Math.ceil(multiMb.length / 3) * 4);
  });

  it("applies staged plugin changes live via Apply Now (Hot Reload) and refreshes state", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchPluginRegistries)
      .mockResolvedValueOnce({
        offlineMode: false,
        registries: [],
        historyCount: 1,
        pendingRestart: true,
      })
      .mockResolvedValueOnce({
        offlineMode: false,
        registries: [],
        historyCount: 1,
        pendingRestart: false,
      });
    vi.mocked(applyStagedPlugins).mockResolvedValueOnce({
      applied: true,
      loaded: ["hello-wasm"],
      unloaded: [],
      reloaded: ["updater"],
      pendingRestart: false,
    });

    renderStore();

    expect(
      await screen.findByText(
        "Some plugin changes are waiting. Press Apply now, or they apply when the server next restarts.",
      ),
    ).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Apply now" }));

    await waitFor(() => expect(applyStagedPlugins).toHaveBeenCalledTimes(1));
    expect(await screen.findByText("Changes applied.")).toBeVisible();
    expect(screen.getByText("Started: hello-wasm")).toBeVisible();
    expect(screen.getByText("Restarted: updater")).toBeVisible();
    await waitFor(() =>
      expect(
        screen.queryByText(
          "Some plugin changes are waiting. Press Apply now, or they apply when the server next restarts.",
        ),
      ).toBeNull(),
    );
  });

  it("renders Live Diagnostics & Logs metrics, host ops, errors, and recent logs and refreshes", async () => {
    const user = userEvent.setup();
    vi.mocked(pluginDiagnostics)
      .mockResolvedValueOnce([
        {
          pluginID: "hello-wasm",
          runtime: "wasm",
          version: "1.2.3",
          capabilities: ["outbound", "state"],
          callCount: 12,
          errorCount: 1,
          lastError: "upstream timeout",
          avgLatencyMS: 4.2,
          p95LatencyMS: 18,
          lastLatencyMS: 5,
          outboundCalls: 7,
          stateOps: 3,
          extensionCalls: 1,
          catalogOps: 2,
          playbackOps: 4,
          recentLogs: [
            {
              timestamp: "2026-12-07T12:00:00Z",
              level: "warn",
              message: "cache miss",
            },
          ],
        },
      ])
      .mockResolvedValueOnce([]);

    renderPanel();

    const section = await screen.findByRole("region", { name: "Live Diagnostics & Logs" });
    expect(within(section).getByText("hello-wasm")).toBeVisible();
    expect(within(section).getByText("wasm")).toBeVisible();
    expect(within(section).getByText("1.2.3")).toBeVisible();
    expect(within(section).getByText("outbound")).toBeVisible();
    expect(within(section).getByText("state")).toBeVisible();
    expect(within(section).getByText("12")).toBeVisible();
    expect(within(section).getByText("1")).toBeVisible();
    expect(within(section).getByText("4.2 ms / 18 ms")).toBeVisible();
    expect(within(section).getByText("17")).toBeVisible();
    expect(within(section).getByText("outbound: 7")).toBeVisible();
    expect(within(section).getByText("state: 3")).toBeVisible();
    expect(within(section).getByText("extension: 1")).toBeVisible();
    expect(within(section).getByText("catalog: 2")).toBeVisible();
    expect(within(section).getByText("playback: 4")).toBeVisible();
    expect(within(section).getByText("upstream timeout")).toBeVisible();
    expect(within(section).getByText("2026-12-07T12:00:00Z")).toBeVisible();
    expect(within(section).getByText("warn")).toBeVisible();
    expect(within(section).getByText("cache miss")).toBeVisible();

    await user.click(within(section).getByRole("button", { name: "Refresh diagnostics" }));

    await waitFor(() => expect(pluginDiagnostics).toHaveBeenCalledTimes(2));
    expect(
      await within(section).findByText("No active sandboxed plugins reporting diagnostics."),
    ).toBeVisible();
  });
});

describe("Plugin store page (CORE-3966)", () => {
  it("says the registries are empty when a registry is set up but lists nothing", async () => {
    vi.mocked(fetchPluginRegistries).mockResolvedValue({
      offlineMode: false,
      pendingRestart: false,
      historyCount: 0,
      registries: [
        {
          id: "test",
          name: "Test registry",
          baseURL: "http://127.0.0.1:8099",
          publicKeys: [{ kid: "k1", publicKey: "abc" }],
          allowThirdParty: true,
          enabled: true,
        },
      ],
    });
    vi.mocked(fetchPluginCatalog).mockResolvedValue({
      stale: false,
      offlineMode: false,
      entries: [],
    });

    renderStore();

    expect(
      await screen.findByText(
        "No plugins are available from your sources yet. Press Refresh list to check again.",
      ),
    ).toBeVisible();
    // A source with nothing cached is fetched on first load, not left empty until Refresh.
    expect(fetchPluginCatalog).toHaveBeenCalledWith({ refresh: true }, expect.anything());
  });

  it("updates the displayed official version in place and lets the owner retry a failure", async () => {
    const user = userEvent.setup();
    const entry = {
      registryID: "official",
      pluginID: "example",
      version: "0.1.10",
      sdkFloor: "0.7.1",
      sdkCeiling: "0.7.1",
      deliveryRef: "example.bfp",
      artifactSHA256: "cafebabe",
      license: "MIT",
      official: true,
      installed: true,
      installedVersion: "0.1.9",
      updateAvailable: true,
      staged: false,
      stale: false,
    };
    const catalog = { stale: false, offlineMode: false, entries: [entry] };
    vi.mocked(fetchPluginCatalog).mockResolvedValue(catalog);
    vi.mocked(installPluginFromCatalog).mockRejectedValueOnce(new Error("verification failed"));
    renderStore();
    await user.click(await screen.findByRole("button", { name: "Update" }));
    expect(await screen.findByText("That plugin action didn't work. Try again.")).toBeVisible();
    expect(screen.getByText("Installed (0.1.9)")).toBeVisible();
    expect(installPluginFromCatalog).toHaveBeenCalledWith("example", {
      registryID: "official",
      version: "0.1.10",
    });
    vi.mocked(fetchPluginCatalog).mockRejectedValueOnce(new Error("reload failed"));
    await user.click(screen.getByRole("button", { name: "Update" }));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Update" })).toBeNull());
    expect(installPluginFromCatalog).toHaveBeenCalledTimes(2);
    vi.mocked(fetchPluginCatalog).mockResolvedValue({
      ...catalog,
      entries: [{ ...entry, staged: true, updateAvailable: false }],
    });
    await user.click(screen.getByRole("button", { name: "Refresh list" }));
    expect(await screen.findByText("Waiting to apply")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Update" })).toBeNull();
    expect(removeInstalledPlugin).not.toHaveBeenCalled();
  });

  it("shows the catalog, an empty state and a link back to installed plugins", async () => {
    renderStore();

    expect(await screen.findByRole("heading", { name: "Plugin store" })).toBeVisible();
    expect(await screen.findByText("Plugin sources")).toBeVisible();
    expect(
      await screen.findByText(
        "No plugin sources yet. Paste a source URL above and press Fetch keys.",
      ),
    ).toBeVisible();
    expect(screen.getByRole("link", { name: "Manage installed plugins" })).toHaveAttribute(
      "href",
      "/console/plugins",
    );
    expect(screen.queryByText("Live Diagnostics & Logs")).toBeNull();
  });
});

describe("Plugins App Store host firewall", () => {
  it("hides non-official plugins, addon catalog, worker panel, and actions when isBeamfallAppStoreHost() is true", async () => {
    window.beamfallHost = {
      kind: "apple-manager",
      platform: "ipad",
      clientClass: "ipad-manager-app-store",
    };
    const officialBuiltin: PluginStandingFixture = {
      ...activePlugin,
      id: "filmtv",
      displayName: "Film & TV",
      provenance: "First-Party",
      trustState: "Trusted",
    };
    const officialUnsignedBuiltin = standingPlugin("music", "Music", "First-Party", "Unsigned");
    const signedOfficialAddon = standingPlugin(
      "official-comics",
      "Official Comics",
      "First-Party",
      "Trusted",
    );
    const communityAddon = standingPlugin(
      "studio-meta",
      "Studio Metadata",
      "Third-Party",
      "Trusted",
    );
    const sideloadedAddon = standingPlugin(
      "community-sideload",
      "Community Sideload",
      "Sideloaded",
      "Unsigned",
    );
    const spoofedBuiltin = standingPlugin("podcasts", "Spoofed Podcasts", "Sideloaded", "Unsigned");
    const adultBuiltin = standingPlugin("adult", "Adult", "First-Party", "Trusted");
    const qbitBuiltin = standingPlugin("qbittorrent", "qBittorrent", "First-Party", "Trusted");

    mockConsoleConfig({
      ...config,
      plugins: [
        officialBuiltin,
        officialUnsignedBuiltin,
        signedOfficialAddon,
        communityAddon,
        sideloadedAddon,
        spoofedBuiltin,
        adultBuiltin,
        qbitBuiltin,
      ],
    });

    renderPanel();

    expect(await screen.findByText("Film & TV")).toBeVisible();
    expect(screen.getByText("Music")).toBeVisible();
    expect(screen.getByText("Official Comics")).toBeVisible();
    expect(screen.queryByText("Studio Metadata")).toBeNull();
    expect(screen.queryByText("Community Sideload")).toBeNull();
    expect(screen.queryByText("Spoofed Podcasts")).toBeNull();
    expect(screen.queryByText("Adult")).toBeNull();
    expect(screen.queryByText("qBittorrent")).toBeNull();
    expect(screen.queryByText("Plugin sources")).toBeNull();
    expect(screen.queryByText("Live Diagnostics & Logs")).toBeNull();
    expect(screen.queryByRole("link", { name: "Get plugins" })).toBeNull();
    expect(fetchPluginRegistries).not.toHaveBeenCalled();
    expect(fetchPluginCatalog).not.toHaveBeenCalled();
    expect(pluginDiagnostics).not.toHaveBeenCalled();
    expect(applyStagedPlugins).not.toHaveBeenCalled();

    await openDetails("Film & TV");
    expect(screen.getByLabelText("Base URL")).toBeInTheDocument();
    expect(screen.queryByText("Refresh catalog")).toBeNull();
    expect(screen.queryByText("Outbound origins")).toBeNull();
    expect(graphql).not.toHaveBeenCalledWith(
      expect.stringContaining("pluginWorker"),
      expect.anything(),
    );
  });

  it("keeps full plugin and addon surfaces on apple-manager-macos-direct hosts", async () => {
    window.beamfallHost = {
      kind: "apple-manager",
      platform: "macos",
      clientClass: "apple-manager-macos-direct",
    };
    mockConsoleConfig(config);

    renderPanel();

    expect(await screen.findByText("Studio Metadata")).toBeVisible();
    // The catalog lives on its own page now (CORE-3966); diagnostics stay under Advanced.
    expect(screen.getByRole("link", { name: "Get plugins" })).toHaveAttribute(
      "href",
      "/console/plugin-store",
    );
    expect(screen.queryByText("Plugin sources")).toBeNull();
    expect(await screen.findByText("Live Diagnostics & Logs")).toBeVisible();
  });

  it("never renders the plugin store on an App Store host (CORE-3966)", async () => {
    window.beamfallHost = {
      kind: "apple-manager",
      platform: "ipad",
      clientClass: "ipad-manager-app-store",
    };
    render(
      <MemoryRouter initialEntries={["/console/plugin-store"]}>
        <I18nProvider>
          <Routes>
            <Route path="/console/plugin-store" element={<PluginStore />} />
            <Route path="/console" element={<p>Console home</p>} />
          </Routes>
        </I18nProvider>
      </MemoryRouter>,
    );

    expect(await screen.findByText("Console home")).toBeVisible();
    expect(screen.queryByText("Plugin sources")).toBeNull();
    expect(fetchPluginRegistries).not.toHaveBeenCalled();
    expect(fetchPluginCatalog).not.toHaveBeenCalled();
  });
});
