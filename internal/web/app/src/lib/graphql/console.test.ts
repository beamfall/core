import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setAdminEpochSignal, withAdminEpoch } from "@/areas/console/adminEpoch";
import { ACTIVITY_PAGE_SIZE, fetchActivityRecords } from "./activity";
import {
  cancelJob,
  checkRemoteAccessReachability,
  createJellyfinCompatKey,
  createProfile,
  createRetentionRule,
  deleteRetentionRule,
  deleteWebhook,
  disableProfile,
  evictPlaybackRenditionCache,
  fetchAccessSchedule,
  fetchAPIKeys,
  fetchAPITokens,
  fetchCapabilityStates,
  fetchConsoleConfig,
  fetchDevices,
  fetchEnforcedFilters,
  fetchHostMetrics,
  fetchItemReports,
  fetchJellyfinCompat,
  fetchJellyfinCompatKeys,
  fetchLiveSessions,
  fetchPlaybackCache,
  fetchPlaybackStallAnalysis,
  fetchPlaybackStalls,
  fetchPlayHistory,
  fetchPlayStats,
  fetchPluginRegistryKeys,
  fetchProfilesAdmin,
  fetchQBittorrentIngest,
  fetchRemoteAccess,
  fetchRetentionRules,
  fetchServerLogs,
  fetchTranscodeConfig,
  fetchUpdateStatus,
  fetchWebhookDeliveries,
  fetchWebhookSettings,
  fetchWebhooks,
  precomputePlaybackRenditions,
  retryJob,
  revokeAllDevices,
  revokeDevice,
  revokeJellyfinCompatKey,
  runEventsCompaction,
  saveWebhook,
  setConsoleConfig,
  setDeviceRole,
  setExtensionPreauthorization,
  setJellyfinCompat,
  setProfileEntryPin,
  setProfileIntegrationSignIn,
  setProfileLibraries,
  setProfileRemoteBitrateCap,
  setProfileStreamCap,
  setRemoteAccessPortMapping,
  setRetentionCandidateHold,
  setWebhookSettings,
  testWebhook,
  updateProfile,
  updateRetentionRule,
} from "./console";

interface Recorded {
  query: string;
  variables: Record<string, unknown>;
}

const recorded: Recorded[] = [];
const recordedSignals: (AbortSignal | null | undefined)[] = [];

// A single permissive data payload: each function dereferences exactly one
// top-level field, so supplying all of them keeps the graphql() helper from
// throwing on a missing `data.<field>` while these tests assert only the
// outgoing request (operation name + variables) at the choke-point.
const DATA = {
  jellyfinCompat: {
    enabled: false,
    allowedCIDRs: [],
    trustedProxyCIDRs: [],
    libraries: [],
    profiles: [],
  },
  setJellyfinCompat: {
    enabled: true,
    allowedCIDRs: [],
    trustedProxyCIDRs: [],
    libraries: [],
    profiles: [],
  },
  setProfileIntegrationSignIn: { id: "p-1", name: "Alex", integrationSignIn: true },
  jellyfinCompatKeys: [],
  createJellyfinCompatKey: {
    token: "bfj_x",
    key: {
      id: "key-1",
      profileID: "p-1",
      profileName: "Alex",
      name: "Seerr",
      scopes: [],
      createdAt: "",
    },
  },
  revokeJellyfinCompatKey: {
    id: "key-1",
    profileID: "p-1",
    profileName: "Alex",
    name: "Seerr",
    scopes: [],
    createdAt: "",
  },
  setConsoleConfig: { backgroundWorkers: 2, viewerPairingCodesDisabled: true, plugins: [] },
  remoteAccess: { directHTTPS: null, relay: null, plainHTTPPublicWarning: false, endpoints: [] },
  setRemoteAccessPortMapping: {
    directHTTPS: null,
    relay: null,
    plainHTTPPublicWarning: false,
    endpoints: [],
  },
  checkRemoteAccessReachability: {
    directHTTPS: null,
    relay: null,
    plainHTTPPublicWarning: false,
    endpoints: [],
  },
  jobCancel: { id: "job-1", status: "cancelling" },
  jobRetry: { id: "job-1", status: "queued" },
  runEventsCompaction: { id: "job-2", kind: "events-compaction", status: "queued" },
  revokeDevice: { deviceID: "dev-1", transcodesAborted: 0 },
  setDeviceRole: { deviceID: "dev-1", name: "TV", role: "manager", revoked: false, current: false },
  revokeAllDevices: { revokedCount: 0, transcodesAborted: 0 },
  precomputePlaybackRenditions: { affected: 1 },
  evictPlaybackRenditionCache: { affected: 0 },
  createProfile: { id: "p-1", name: "Kids", kind: "managed", libraryIDs: ["library-local"] },
  updateProfile: {
    id: "p-1",
    disabled: true,
    maxConcurrentStreams: 2,
    libraryIDs: ["library-local"],
  },
  setProfileLibraries: { id: "p-1", libraryIDs: ["library-local"] },
  setExtensionPreauthorization: { profileID: "p-1", enabled: true },
  createRetentionRule: { id: "r-1", name: "Rule" },
  updateRetentionRule: { id: "r-1", name: "Rule" },
  deleteRetentionRule: { id: "r-1", name: "Rule" },
  setRetentionCandidateHold: { ruleID: "r-1", mediaID: "m-1", hold: true },
  saveWebhook: { id: "hook-1", name: "Alerts", format: "ntfy" },
  deleteWebhook: true,
  testWebhook: { ok: true, statusClass: "2xx", diagnostic: "", durationMs: 40 },
  setWebhookSettings: { publicBaseURL: "https://media.example.net", formats: [], eventKinds: [] },
  serverLogs: { available: true, capacity: 2000, lines: [] },
  fetchPluginRegistryKeys: [{ kid: "k1", publicKey: "pub1" }],
};

// The transport matrix: every Console READ the common fetch path
// (areas/console/useAsync) drives. Both transport assertions below run the
// whole matrix, so a reader that takes no signal fails on both counts.
const CONSOLE_READS: [string, (signal: AbortSignal) => Promise<unknown>][] = [
  ["fetchRemoteAccess", (s) => fetchRemoteAccess(s)],
  ["fetchConsoleConfig", (s) => fetchConsoleConfig(s)],
  ["fetchTranscodeConfig", (s) => fetchTranscodeConfig(s)],
  ["fetchLiveSessions", (s) => fetchLiveSessions(s)],
  ["fetchHostMetrics", (s) => fetchHostMetrics(s)],
  ["fetchPlaybackStalls", (s) => fetchPlaybackStalls(s)],
  ["fetchPlaybackStallAnalysis", (s) => fetchPlaybackStallAnalysis("stall-1", s)],
  ["fetchItemReports", (s) => fetchItemReports("open", s)],
  ["fetchPlayHistory", (s) => fetchPlayHistory({}, s)],
  ["fetchPlayStats", (s) => fetchPlayStats({ windowDays: 30 }, s)],
  ["fetchDevices", (s) => fetchDevices(s)],
  ["fetchPlaybackCache", (s) => fetchPlaybackCache(s)],
  ["fetchCapabilityStates", (s) => fetchCapabilityStates(s)],
  ["fetchAccessSchedule", (s) => fetchAccessSchedule("p-1", s)],
  ["fetchEnforcedFilters", (s) => fetchEnforcedFilters(s)],
  ["fetchQBittorrentIngest", (s) => fetchQBittorrentIngest(s)],
  ["fetchJellyfinCompat", (s) => fetchJellyfinCompat(s)],
  ["fetchAPITokens", (s) => fetchAPITokens(s)],
  ["fetchAPIKeys", (s) => fetchAPIKeys(s)],
  ["fetchActivityRecords", (s) => fetchActivityRecords(s)],
  ["fetchRetentionRules", (s) => fetchRetentionRules(s)],
  ["fetchUpdateStatus", (s) => fetchUpdateStatus(s)],
  ["fetchProfilesAdmin", (s) => fetchProfilesAdmin(s)],
  ["fetchWebhooks", (s) => fetchWebhooks(s)],
  ["fetchWebhookDeliveries", (s) => fetchWebhookDeliveries(s)],
  ["fetchWebhookSettings", (s) => fetchWebhookSettings(s)],
  ["fetchServerLogs", (s) => fetchServerLogs(undefined, s)],
  ["fetchPluginRegistryKeys", (s) => fetchPluginRegistryKeys("https://plugins.example.org", s)],
];

beforeEach(() => {
  recorded.length = 0;
  recordedSignals.length = 0;
  setAdminEpochSignal();
  vi.stubGlobal(
    "fetch",
    vi.fn((_url: string, init?: RequestInit) => {
      recordedSignals.push(init?.signal);
      const body = init?.body
        ? (JSON.parse(init.body as string) as Recorded)
        : { query: "", variables: {} };
      recorded.push(body);
      return Promise.resolve({
        ok: true,
        status: 200,
        json: () => Promise.resolve({ data: DATA }),
      } as Response);
    }),
  );
});

afterEach(() => {
  setAdminEpochSignal();
  vi.unstubAllGlobals();
});

describe("console GraphQL requests", () => {
  it("fetchPlaybackStallAnalysis asks for one incident by ID", async () => {
    await fetchPlaybackStallAnalysis("stall-1");
    expect(recorded[0].query).toContain("query PlaybackStallAnalysis");
    expect(recorded[0].query).toContain("evidence { key value } fixes");
    expect(recorded[0].variables).toEqual({ incidentID: "stall-1" });
  });

  it("fetchRemoteAccess requests endpoint connection classes", async () => {
    await fetchRemoteAccess();
    expect(recorded).toHaveLength(1);
    expect(recorded[0].query).toContain("query RemoteAccess");
    expect(recorded[0].query).toContain("plainHTTPPublicWarning");
    expect(recorded[0].query).toContain("endpoints { kind url }");
    expect(recorded[0].variables).toEqual({});
  });

  // Every Console READ the common fetch path (areas/console/useAsync) drives
  // must carry the caller's AbortSignal all the way to the transport. A fetcher
  // that accepts no signal, or accepts one and drops it, leaves the request
  // running after the Admin Session that authorized it has ended — the response
  // is dropped, but the work is not.
  it("threads the caller's AbortSignal to the transport for every Console read", async () => {
    for (const [name, read] of CONSOLE_READS) {
      recordedSignals.length = 0;
      const controller = new AbortController();
      await read(controller.signal);
      expect(recordedSignals, name).toHaveLength(1);
      expect(recordedSignals[0], name).toBeInstanceOf(AbortSignal);
      expect(recordedSignals[0], name).not.toBe(controller.signal);
      expect(recordedSignals[0]?.aborted, name).toBe(false);
      controller.abort();
      expect(recordedSignals[0]?.aborted, name).toBe(true);
    }
  });

  // The request-side half of the same contract. useAsync composes the caller's
  // own signal with the Admin-Session epoch (areas/console/adminEpoch) before
  // handing it to the fetcher, so the object the transport receives must be the
  // COMPOSED signal — one that reports aborted once the Admin Session expires
  // or the operator locks. A reader that drops the argument records no signal
  // at all here, so the in-flight request would outlive the Admin Session.
  it("aborts the in-flight request of every Console read when the Admin epoch ends", async () => {
    for (const [name, read] of CONSOLE_READS) {
      const adminEpoch = new AbortController();
      setAdminEpochSignal(adminEpoch.signal);
      const own = new AbortController();
      const composed = withAdminEpoch(own.signal);

      recordedSignals.length = 0;
      await read(composed);
      const sent = recordedSignals[0];
      expect(recordedSignals, name).toHaveLength(1);
      expect(sent, name).toBeInstanceOf(AbortSignal);
      expect(sent?.aborted, name).toBe(false);

      adminEpoch.abort();
      expect(sent?.aborted, name).toBe(true);
    }
  });

  it("reads and sets the Viewer pairing-code switch (CORE-0393)", async () => {
    await fetchConsoleConfig();
    expect(recorded[0].query).toContain("query ConsoleConfig");
    expect(recorded[0].query).toContain("viewerPairingCodesDisabled");

    await setConsoleConfig({ viewerPairingCodesDisabled: true });
    expect(recorded[1].query).toContain("$viewerPairingCodesDisabled: Boolean");
    expect(recorded[1].query).toContain("viewerPairingCodesDisabled: $viewerPairingCodesDisabled");
    expect(recorded[1].variables).toEqual({ viewerPairingCodesDisabled: true });
  });

  it("reads and sets the server-wide remote bitrate cap (CORE-1717)", async () => {
    await fetchConsoleConfig();
    expect(recorded[0].query).toContain("remoteMaxBitrate");

    await setConsoleConfig({ remoteMaxBitrate: 4_000_000 });
    expect(recorded[1].query).toContain("$remoteMaxBitrate: Int");
    expect(recorded[1].query).toContain("remoteMaxBitrate: $remoteMaxBitrate");
    expect(recorded[1].variables).toEqual({ remoteMaxBitrate: 4_000_000 });
  });

  it("pages the activity log through limit and offset variables (CORE-1208)", async () => {
    // The server reads limit and offset only from variables; an inline
    // argument would be ignored and every page would hold the default 50.
    await fetchActivityRecords(undefined, ACTIVITY_PAGE_SIZE);
    expect(recorded).toHaveLength(1);
    expect(recorded[0].query).toContain("activityLog(limit: $limit, offset: $offset)");
    expect(recorded[0].variables).toEqual({
      limit: ACTIVITY_PAGE_SIZE,
      offset: ACTIVITY_PAGE_SIZE,
    });
  });

  it("cancelJob sends JobCancel(id)", async () => {
    // feature:jobs-live
    await cancelJob("job-1");
    expect(recorded).toHaveLength(1);
    expect(recorded[0].query).toContain("mutation JobCancel");
    expect(recorded[0].query).toContain("jobCancel(id: $id)");
    expect(recorded[0].variables).toEqual({ id: "job-1" });
  });

  it("retryJob sends JobRetry(id)", async () => {
    // feature:jobs-live
    await retryJob("job-1");
    expect(recorded).toHaveLength(1);
    expect(recorded[0].query).toContain("mutation JobRetry");
    expect(recorded[0].query).toContain("jobRetry(id: $id)");
    expect(recorded[0].variables).toEqual({ id: "job-1" });
  });

  it("runEventsCompaction sends RunEventsCompaction with no variables", async () => {
    // feature:events-compaction
    await runEventsCompaction();
    expect(recorded).toHaveLength(1);
    expect(recorded[0].query).toContain("mutation RunEventsCompaction");
    expect(recorded[0].query).toContain("runEventsCompaction");
    expect(recorded[0].variables).toEqual({});
  });

  it("revokeDevice sends RevokeDevice(deviceID)", async () => {
    // feature:device-management
    await revokeDevice("dev-1");
    expect(recorded).toHaveLength(1);
    expect(recorded[0].query).toContain("mutation RevokeDevice");
    expect(recorded[0].query).toContain("revokeDevice(deviceID: $deviceID)");
    expect(recorded[0].variables).toEqual({ deviceID: "dev-1" });
  });

  it("revokeAllDevices sends RevokeAllDevices with no variables", async () => {
    // feature:device-management
    await revokeAllDevices();
    expect(recorded).toHaveLength(1);
    expect(recorded[0].query).toContain("mutation RevokeAllDevices");
    expect(recorded[0].query).toContain("revokeAllDevices");
    expect(recorded[0].variables).toEqual({});
  });

  it("setDeviceRole sends SetDeviceRole(deviceID, role)", async () => {
    // feature:device-management
    await setDeviceRole("dev-1", "manager");
    expect(recorded).toHaveLength(1);
    expect(recorded[0].query).toContain("mutation SetDeviceRole");
    expect(recorded[0].query).toContain("setDeviceRole(deviceID: $deviceID, role: $role)");
    expect(recorded[0].variables).toEqual({ deviceID: "dev-1", role: "manager" });
  });

  it("precomputePlaybackRenditions sends PrecomputePlaybackRenditions(mediaID)", async () => {
    // feature:playback-rendition-cache
    await precomputePlaybackRenditions("media-1");
    expect(recorded).toHaveLength(1);
    expect(recorded[0].query).toContain("mutation PrecomputePlaybackRenditions");
    expect(recorded[0].query).toContain("precomputePlaybackRenditions(mediaID: $mediaID)");
    expect(recorded[0].variables).toEqual({ mediaID: "media-1" });
  });

  it("evictPlaybackRenditionCache sends EvictPlaybackRenditionCache with no variables", async () => {
    // feature:playback-rendition-cache
    await evictPlaybackRenditionCache();
    expect(recorded).toHaveLength(1);
    expect(recorded[0].query).toContain("mutation EvictPlaybackRenditionCache");
    expect(recorded[0].query).toContain("evictPlaybackRenditionCache");
    expect(recorded[0].variables).toEqual({});
  });

  it("createProfile sends CreateProfile(name, kind)", async () => {
    // feature:profile-admin
    await createProfile("Kids", "managed");
    expect(recorded).toHaveLength(1);
    expect(recorded[0].query).toContain("mutation CreateProfile");
    expect(recorded[0].query).toContain("createProfile(name: $name, kind: $kind)");
    expect(recorded[0].variables).toEqual({ name: "Kids", kind: "managed" });
  });

  it("disableProfile sends UpdateProfile(profileID, disabled: true)", async () => {
    // feature:profile-admin
    await disableProfile("p-1");
    expect(recorded).toHaveLength(1);
    expect(recorded[0].query).toContain("mutation UpdateProfile");
    expect(recorded[0].query).toContain(
      "updateProfile(profileID: $profileID, disabled: $disabled)",
    );
    expect(recorded[0].variables).toEqual({ profileID: "p-1", disabled: true });
  });

  it("updateProfile sends UpdateProfile(profileID, name, kind)", async () => {
    // feature:profile-admin
    await updateProfile("p-1", "Kids", "managed");
    expect(recorded).toHaveLength(1);
    expect(recorded[0].query).toContain("mutation UpdateProfile");
    expect(recorded[0].query).toContain(
      "updateProfile(profileID: $profileID, name: $name, kind: $kind)",
    );
    expect(recorded[0].variables).toEqual({
      profileID: "p-1",
      name: "Kids",
      kind: "managed",
    });
  });

  it("sends the entry PIN as a string in a separate profile update", async () => {
    await setProfileEntryPin("p-1", "246824");
    expect(recorded).toHaveLength(1);
    expect(recorded[0].query).toContain(
      "updateProfile(profileID: $profileID, entryPIN: $entryPIN)",
    );
    expect(recorded[0].variables).toEqual({ profileID: "p-1", entryPIN: "246824" });
  });

  it("setProfileLibraries sends SetProfileLibraries(profileID, libraryIDs)", async () => {
    // feature:profile-admin
    await setProfileLibraries("p-1", ["library-local"]);
    expect(recorded).toHaveLength(1);
    expect(recorded[0].query).toContain("mutation SetProfileLibraries");
    expect(recorded[0].query).toContain(
      "setProfileLibraries(profileID: $profileID, libraryIDs: $libraryIDs)",
    );
    expect(recorded[0].variables).toEqual({
      profileID: "p-1",
      libraryIDs: ["library-local"],
    });
  });

  it("setProfileStreamCap sends UpdateProfile with an explicit cap value", async () => {
    // feature:managed-profile-policy
    await setProfileStreamCap("p-1", 3);
    expect(recorded).toHaveLength(1);
    expect(recorded[0].query).toContain("mutation UpdateProfile");
    expect(recorded[0].query).toContain(
      "updateProfile(profileID: $profileID, maxConcurrentStreams: $maxConcurrentStreams)",
    );
    expect(recorded[0].variables).toEqual({
      profileID: "p-1",
      maxConcurrentStreams: 3,
    });
  });

  it("setProfileStreamCap clears the cap by sending 0 for a non-positive max", async () => {
    // feature:managed-profile-policy
    await setProfileStreamCap("p-1", 0);
    expect(recorded[0].variables).toEqual({
      profileID: "p-1",
      maxConcurrentStreams: 0,
    });
  });

  it("setProfileRemoteBitrateCap sends UpdateProfile with the cap in bits per second", async () => {
    // feature:managed-profile-policy
    await setProfileRemoteBitrateCap("p-1", 8_000_000);
    expect(recorded[0].query).toContain(
      "updateProfile(profileID: $profileID, remoteMaxBitrate: $remoteMaxBitrate)",
    );
    expect(recorded[0].variables).toEqual({ profileID: "p-1", remoteMaxBitrate: 8_000_000 });

    await setProfileRemoteBitrateCap("p-1", -5);
    expect(recorded[1].variables).toEqual({ profileID: "p-1", remoteMaxBitrate: 0 });
  });

  it("port-mapping mutations send the opt-in and read back the whole remote-access status", async () => {
    await setRemoteAccessPortMapping(true);
    expect(recorded[0].query).toContain("mutation SetRemoteAccessPortMapping($enabled: Boolean!)");
    expect(recorded[0].query).toContain("setRemoteAccessPortMapping(enabled: $enabled)");
    expect(recorded[0].query).toContain("externalPort externalAddress");
    expect(recorded[0].variables).toEqual({ enabled: true });

    await checkRemoteAccessReachability();
    expect(recorded[1].query).toContain("mutation CheckRemoteAccessReachability");
    expect(recorded[1].query).toContain("verdicts { path reachable method reason }");
    expect(recorded[1].variables).toEqual({});
  });

  it("fetchRemoteAccess reads the port mapping and the last reachability report", async () => {
    await fetchRemoteAccess();
    expect(recorded[0].query).toContain("portMapping { enabled state protocol");
    expect(recorded[0].query).toContain("reachability { checkedAt verdicts");
  });

  it("setExtensionPreauthorization sends SetExtensionPreauthorization(profileID, enabled)", async () => {
    // feature:managed-profile-policy
    await setExtensionPreauthorization("p-1", true);
    expect(recorded).toHaveLength(1);
    expect(recorded[0].query).toContain("mutation SetExtensionPreauthorization");
    expect(recorded[0].query).toContain(
      "setExtensionPreauthorization(profileID: $profileID, enabled: $enabled)",
    );
    expect(recorded[0].variables).toEqual({ profileID: "p-1", enabled: true });
  });

  it("retention mutations bind their variables into GraphQL fields", async () => {
    await createRetentionRule({
      name: "Rule",
      sourceExpr: "collection:old",
      targetLibraryID: "library-archive",
      graceDays: 14,
      revealedAtAuthoring: true,
      enabled: true,
    });
    await updateRetentionRule({ id: "r-1", enabled: false });
    await deleteRetentionRule("r-1");
    await setRetentionCandidateHold("r-1", "m-1", true);

    expect(recorded[0].query).toContain(
      "createRetentionRule(name: $name, sourceExpr: $sourceExpr, targetLibraryID: $targetLibraryID, graceDays: $graceDays, revealedAtAuthoring: $revealedAtAuthoring, enabled: $enabled)",
    );
    expect(recorded[0].variables).toEqual({
      name: "Rule",
      sourceExpr: "collection:old",
      targetLibraryID: "library-archive",
      graceDays: 14,
      revealedAtAuthoring: true,
      enabled: true,
    });
    expect(recorded[1].query).toContain(
      "updateRetentionRule(id: $id, name: $name, sourceExpr: $sourceExpr, targetLibraryID: $targetLibraryID, graceDays: $graceDays, revealedAtAuthoring: $revealedAtAuthoring, enabled: $enabled)",
    );
    expect(recorded[1].variables).toEqual({ id: "r-1", enabled: false });
    expect(recorded[2].query).toContain("deleteRetentionRule(id: $id)");
    expect(recorded[2].variables).toEqual({ id: "r-1" });
    expect(recorded[3].query).toContain(
      "setRetentionCandidateHold(ruleID: $ruleID, mediaID: $mediaID, hold: $hold)",
    );
    expect(recorded[3].variables).toEqual({
      ruleID: "r-1",
      mediaID: "m-1",
      hold: true,
    });
  });

  it("webhook reads and mutations bind their variables into GraphQL fields (CORE-1697)", async () => {
    await fetchWebhooks();
    await fetchWebhookDeliveries();
    await fetchWebhookSettings();
    await saveWebhook({
      id: "hook-1",
      name: "Alerts",
      format: "ntfy",
      eventKinds: ["media.added"],
      secret: "token",
    });
    expect(await deleteWebhook("hook-1")).toBe(true);
    expect((await testWebhook("hook-1")).durationMs).toBe(40);
    await setWebhookSettings("https://media.example.net");

    expect(recorded[0].query).toContain("webhooks { id name format url eventKinds");
    expect(recorded[0].query).toContain("secretSet");
    expect(recorded[1].query).toContain("webhookDeliveries { endpointID eventKind outcome");
    expect(recorded[2].query).toContain("webhookSettings { publicBaseURL formats eventKinds }");
    expect(recorded[3].query).toContain(
      "saveWebhook(id: $id, name: $name, format: $format, url: $url, eventKinds: $eventKinds, disabled: $disabled, allowPrivateNetwork: $allowPrivateNetwork, secret: $secret, from: $from, to: $to, username: $username)",
    );
    // An omitted url keeps the saved one, so it must not be sent at all.
    expect(recorded[3].variables).toEqual({
      id: "hook-1",
      name: "Alerts",
      format: "ntfy",
      eventKinds: ["media.added"],
      secret: "token",
    });
    expect(recorded[4].query).toContain("deleteWebhook(id: $id)");
    expect(recorded[4].variables).toEqual({ id: "hook-1" });
    expect(recorded[5].query).toContain(
      "testWebhook(id: $id) { ok statusClass diagnostic durationMs }",
    );
    expect(recorded[5].variables).toEqual({ id: "hook-1" });
    expect(recorded[6].query).toContain("setWebhookSettings(publicBaseURL: $publicBaseURL)");
    expect(recorded[6].variables).toEqual({ publicBaseURL: "https://media.example.net" });
  });

  it("server log read binds its limit only when given (CORE-1716)", async () => {
    await fetchServerLogs();
    await fetchServerLogs(200);
    expect(recorded[0].query).toContain("serverLogs(limit: $limit) { available capacity lines }");
    expect(recorded[0].variables).toEqual({});
    expect(recorded[1].variables).toEqual({ limit: 200 });
  });

  it("Jellyfin compatibility reads and mutations send only the given fields (CORE-2683)", async () => {
    await fetchJellyfinCompat();
    await setJellyfinCompat({ enabled: true });
    await setJellyfinCompat({ allowedCIDRs: ["10.0.0.0/8"], trustedProxyCIDRs: [] });
    await setJellyfinCompat({ libraryIDs: ["lib-1"] });
    await setProfileIntegrationSignIn("p-1", false);

    expect(recorded[0].query).toContain(
      "jellyfinCompat { enabled allowedCIDRs trustedProxyCIDRs libraries { id title allowed } profiles { id name integrationSignIn } }",
    );
    expect(recorded[0].variables).toEqual({});
    expect(recorded[1].query).toContain(
      "setJellyfinCompat(enabled: $enabled, allowedCIDRs: $allowedCIDRs, trustedProxyCIDRs: $trustedProxyCIDRs, libraryIDs: $libraryIDs)",
    );
    expect(recorded[1].variables).toEqual({ enabled: true });
    expect(recorded[2].variables).toEqual({ allowedCIDRs: ["10.0.0.0/8"], trustedProxyCIDRs: [] });
    expect(recorded[3].variables).toEqual({ libraryIDs: ["lib-1"] });
    expect(recorded[4].query).toContain(
      "setProfileIntegrationSignIn(profileID: $profileID, enabled: $enabled) { id name integrationSignIn }",
    );
    expect(recorded[4].variables).toEqual({ profileID: "p-1", enabled: false });
  });

  it("Jellyfin integration key reads and mutations bind only their arguments (CORE-2725)", async () => {
    await fetchJellyfinCompatKeys();
    await createJellyfinCompatKey("p-1", "Seerr");
    await revokeJellyfinCompatKey("key-1");

    const fields = "{ id profileID profileName name scopes createdAt lastUsedAt revokedAt }";
    expect(recorded[0].query).toContain(`jellyfinCompatKeys ${fields}`);
    expect(recorded[0].variables).toEqual({});
    expect(recorded[1].query).toContain(
      `createJellyfinCompatKey(profileID: $profileID, name: $name) { token key ${fields} }`,
    );
    expect(recorded[1].variables).toEqual({ profileID: "p-1", name: "Seerr" });
    expect(recorded[2].query).toContain(`revokeJellyfinCompatKey(id: $id) ${fields}`);
    expect(recorded[2].variables).toEqual({ id: "key-1" });
  });

  it("fetchPluginRegistryKeys queries TOFU signing keys by registry URL", async () => {
    const keys = await fetchPluginRegistryKeys("https://plugins.example.org");
    expect(keys).toEqual([{ kid: "k1", publicKey: "pub1" }]);
    expect(recorded).toHaveLength(1);
    expect(recorded[0].query).toContain(
      "query FetchPluginRegistryKeys($url: String!) { fetchPluginRegistryKeys(url: $url) { kid publicKey } }",
    );
    expect(recorded[0].variables).toEqual({ url: "https://plugins.example.org" });
  });
});
