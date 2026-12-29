// Console (admin-gated) operator operations: remote-access status, server +
// transcode config, live sessions, access schedules, enforced certification
// filters, qBittorrent ingest, admin API tokens, scoped API keys, and the
// activity log (ADR-0007 v1 Console; ADR-0040 keys/tokens).
//
// Every query/mutation string is copied VERBATIM from internal/web/static/app.js
// (contract-tested server-side).

import {
  type GraphQLOptions,
  getExpectedProfile,
  graphql,
  noteProfileRefusal,
  profileHeaders,
} from "@/lib/api";
import {
  normalizePlayStats,
  PLAY_FIELDS,
  PLAY_STATS_FIELDS,
  playVariables,
  utcOffsetMinutes,
} from "./plays";
import type {
  AccessScheduleInfo,
  AccessWindowInput,
  APITokenInfo,
  CapabilityStateInfo,
  CertificationCeilingResult,
  ConsoleConfigInfo,
  CreatedAPITokenInfo,
  CreatedJellyfinCompatKeyInfo,
  CreatedScopedAPIKeyInfo,
  DeviceInfo,
  EnforcedFilterPlugin,
  EnforcedFilterProfile,
  GovernorStateInfo,
  HostMetricsInfo,
  ItemReportInfo,
  ItemReportStatus,
  JellyfinCompatInfo,
  JellyfinCompatKeyInfo,
  JellyfinCompatProfileInfo,
  JellyfinCompatUpdate,
  JobEventInfo,
  JobInfo,
  LiveSessionInfo,
  OperationsGovernorInfo,
  PlaybackCacheInfo,
  PlaybackCacheOpResult,
  PlaybackStallAnalysisInfo,
  PlaybackStallsInfo,
  PlayerControllersInfo,
  PlayHistoryFilter,
  PlayInfo,
  PlayStatsFilter,
  PlayStatsInfo,
  PluginCatalogResultInfo,
  PluginDiagnosticsInfo,
  PluginHotReloadResultInfo,
  PluginInstallResultInfo,
  PluginRegistryConfigInfo,
  PluginRegistryKeyInfo,
  PluginRegistrySourceInput,
  PluginScopedConfigInfo,
  PrePlayClipsInfo,
  ProfileAdminInfo,
  QBittorrentIngestInfo,
  RemoteAccessInfo,
  RetentionCandidateHoldResult,
  RetentionRuleInfo,
  RevokeAllDevicesResult,
  RevokeDeviceResult,
  ScopedAPIKeyInfo,
  ScraperCredentialInfo,
  ServerLogsInfo,
  TerminateSessionResult,
  TranscodeConfigInfo,
  TranscodeConfigUpdate,
  UninstallPluginDataResult,
  UpdateStatusInfo,
  WebhookDeliveryInfo,
  WebhookEndpointInfo,
  WebhookSettingsInfo,
  WebhookTestResultInfo,
} from "./types";

// --- Remote access (ADR-0012/0018/0025) -----------------------------------

const REMOTE_ACCESS_FIELDS =
  "directHTTPS { enabled domain certState } relay { enabled endpoint publicHost connectionState lastError } plainHTTPPublicWarning endpoints { kind url } portMapping { enabled state protocol internalPort externalPort externalAddress leaseSeconds expiresAt reason gatewayCode } reachability { checkedAt verdicts { path reachable method reason } }";

const REMOTE_ACCESS_QUERY = `query RemoteAccess { remoteAccess { ${REMOTE_ACCESS_FIELDS} } }`;

/** RemoteAccess — the direct-HTTPS/ACME + relay carrier status. */
export async function fetchRemoteAccess(signal?: AbortSignal): Promise<RemoteAccessInfo> {
  const data = await graphql<{ remoteAccess: RemoteAccessInfo }>(REMOTE_ACCESS_QUERY, {}, signal);
  return data.remoteAccess;
}

const SET_REMOTE_ACCESS_PORT_MAPPING_MUTATION = `mutation SetRemoteAccessPortMapping($enabled: Boolean!) { setRemoteAccessPortMapping(enabled: $enabled) { ${REMOTE_ACCESS_FIELDS} } }`;

/**
 * SetRemoteAccessPortMapping — opt in to (or out of) automatic router port
 * mapping over UPnP IGD or NAT-PMP (CORE-1969). The server persists the
 * choice, maps or unmaps, and reruns the reachability self-test. Admin-gated.
 */
export async function setRemoteAccessPortMapping(
  enabled: boolean,
  signal?: AbortSignal,
): Promise<RemoteAccessInfo> {
  const data = await graphql<{ setRemoteAccessPortMapping: RemoteAccessInfo }>(
    SET_REMOTE_ACCESS_PORT_MAPPING_MUTATION,
    { enabled },
    signal,
  );
  return data.setRemoteAccessPortMapping;
}

const CHECK_REMOTE_ACCESS_REACHABILITY_MUTATION = `mutation CheckRemoteAccessReachability { checkRemoteAccessReachability { ${REMOTE_ACCESS_FIELDS} } }`;

/**
 * CheckRemoteAccessReachability — rerun the external reachability self-test
 * (CORE-1969). The probe is a bare TLS ClientHello; no library data travels.
 */
export async function checkRemoteAccessReachability(
  signal?: AbortSignal,
): Promise<RemoteAccessInfo> {
  const data = await graphql<{ checkRemoteAccessReachability: RemoteAccessInfo }>(
    CHECK_REMOTE_ACCESS_REACHABILITY_MUTATION,
    {},
    signal,
  );
  return data.checkRemoteAccessReachability;
}

// --- Console config: workers + plugin activation (ADR-0013) ---------------

const PLUGIN_CONFIG_FIELD_SELECTION =
  "name type label required default value configured options { value label } description group scopes advanced min max pattern maxLength visibleWhen { field equals } effectiveSource inheritedValue overridden";

const CONSOLE_CONFIG_FIELDS = `backgroundWorkers updateCheckEnabled updateCheckChannel remoteEnrollmentEnabled remoteMaxBitrate viewerPairingCodesDisabled lanViewerAutoJoin lanViewerSetupUntil eventsRetentionDays sessionLifetimeDays adminSessionMinutes stripPhotoMetadata plugins { id displayName active controlPolicy config { ${PLUGIN_CONFIG_FIELD_SELECTION} } permissions { kind label description highRisk } status { id label state detail } actions { id label icon risk requiredPermissions inputFields { ${PLUGIN_CONFIG_FIELD_SELECTION} } confirmation } scrapers { pluginID scraperID displayName kind endpoint authRef authStyle credentialRequired credentialConfigured credentialStatus credentialError credentialHelp { label helpURL helpLabel signupURL } clientAuth { authRef authStyle credentialConfigured credentialStatus credentialHelp { label helpURL helpLabel signupURL } } } }`;

const DEVICE_CONFIG_QUERY = `query ConsoleConfig { consoleConfig { deviceExpiryDays ${CONSOLE_CONFIG_FIELDS} } }`;
const CONSOLE_CONFIG_QUERY = `query ConsoleConfig { consoleConfig { ${CONSOLE_CONFIG_FIELDS} } }`;

/** ConsoleConfig — background worker pool size + plugin activation states. */
export async function fetchConsoleConfig(signal?: AbortSignal): Promise<ConsoleConfigInfo> {
  const read = async (query: string) =>
    (await graphql<{ consoleConfig: ConsoleConfigInfo }>(query, {}, signal)).consoleConfig;
  try {
    return await read(DEVICE_CONFIG_QUERY);
  } catch (error) {
    // Retry only this read on servers predating the optional Devices setting.
    if (
      !(error instanceof Error) ||
      !error.message.includes('undeclared field "deviceExpiryDays" selected on "consoleConfig"')
    )
      throw error;
    return read(CONSOLE_CONFIG_QUERY);
  }
}

// --- Pre-play clips (CORE-1701) ---------------------------------------------

const PRE_PLAY_CLIP_FIELDS = "items { mediaID title durationSeconds role label }";
const PRE_PLAY_CLIPS_QUERY = `query PrePlayClips { prePlayClips { ${PRE_PLAY_CLIP_FIELDS} } }`;
const SET_PRE_PLAY_CLIPS_MUTATION = `mutation SetPrePlayClips($mediaIDs: [String!]!) { setPrePlayClips(mediaIDs: $mediaIDs) { ${PRE_PLAY_CLIP_FIELDS} } }`;

/** The most clips the server accepts (store.MaxPrePlayClips). */
export const MAX_PRE_PLAY_CLIPS = 10;

/** PrePlayClips — the Owner's clips that play before an eligible feature. */
export async function fetchPrePlayClips(signal?: AbortSignal): Promise<PrePlayClipsInfo> {
  const data = await graphql<{ prePlayClips: PrePlayClipsInfo }>(PRE_PLAY_CLIPS_QUERY, {}, signal);
  return data.prePlayClips;
}

/** SetPrePlayClips — replace the Owner's clip list, in play order. */
export async function setPrePlayClips(
  mediaIDs: string[],
  signal?: AbortSignal,
): Promise<PrePlayClipsInfo> {
  const data = await graphql<{ setPrePlayClips: PrePlayClipsInfo }>(
    SET_PRE_PLAY_CLIPS_MUTATION,
    { mediaIDs },
    signal,
  );
  return data.setPrePlayClips;
}

const SET_PLUGIN_ACTIVE_MUTATION = `mutation SetPluginActive($pluginID: String!, $active: Boolean!) { setPluginActive(pluginID: $pluginID, active: $active) { ${CONSOLE_CONFIG_FIELDS} } }`;

/** SetPluginActive — activate/deactivate a plugin (returns the full config). */
export async function setPluginActive(
  pluginID: string,
  active: boolean,

  signal?: AbortSignal,
): Promise<ConsoleConfigInfo> {
  const data = await graphql<{ setPluginActive: ConsoleConfigInfo }>(
    SET_PLUGIN_ACTIVE_MUTATION,
    {
      pluginID,
      active,
    },
    signal,
  );
  return data.setPluginActive;
}

const UNINSTALL_PLUGIN_DATA_MUTATION = `mutation UninstallPluginData($pluginID: String!, $confirm: Boolean!) { uninstallPluginData(pluginID: $pluginID, confirm: $confirm) { ${CONSOLE_CONFIG_FIELDS} purged } }`;

/**
 * UninstallPluginData — the explicit, Admin-Session-gated purge (ADR-0104).
 * Permanently removes the plugin's stored Entity data across its bound
 * Libraries and deactivates it. Irreversible (not Trash-routed); distinct from
 * Deactivate, which preserves data. Always called with `confirm: true`.
 */
export async function uninstallPluginData(
  pluginID: string,
  signal?: AbortSignal,
): Promise<UninstallPluginDataResult> {
  const data = await graphql<{ uninstallPluginData: UninstallPluginDataResult }>(
    UNINSTALL_PLUGIN_DATA_MUTATION,
    { pluginID, confirm: true },

    signal,
  );
  return data.uninstallPluginData;
}

const PLUGIN_CONFIG_QUERY = `query PluginConfig($pluginID: String!, $scope: String, $scopeID: String) { pluginConfig(pluginID: $pluginID, scope: $scope, scopeID: $scopeID) { pluginID scope scopeID fields { ${PLUGIN_CONFIG_FIELD_SELECTION} } } }`;

/** PluginConfig — resolve effective and override values for one plugin scope. */
export async function fetchPluginConfig(
  pluginID: string,
  scope?: string,
  scopeID?: string,
  signal?: AbortSignal,
): Promise<PluginScopedConfigInfo> {
  const data = await graphql<{ pluginConfig: PluginScopedConfigInfo }>(
    PLUGIN_CONFIG_QUERY,
    { pluginID, scope, scopeID },
    signal,
  );
  return data.pluginConfig;
}

const SET_PLUGIN_CONFIG_MUTATION = `mutation SetPluginConfig($pluginID: String!, $values: JSON, $clear: [String!], $scope: String, $scopeID: String) { setPluginConfig(pluginID: $pluginID, values: $values, clear: $clear, scope: $scope, scopeID: $scopeID) { ${CONSOLE_CONFIG_FIELDS} } }`;

/** SetPluginConfig — update non-secret typed plugin config values. */
export async function setPluginConfig(
  pluginID: string,
  values: Record<string, unknown>,
  clear: string[] = [],
  scopeOrSignal?: string | AbortSignal,
  scopeID?: string,
  signal?: AbortSignal,
): Promise<ConsoleConfigInfo> {
  const scope = typeof scopeOrSignal === "string" ? scopeOrSignal : undefined;
  const resolvedSignal = typeof scopeOrSignal === "string" ? signal : (scopeOrSignal ?? signal);
  const variables: Record<string, unknown> = { pluginID, values, clear };
  if (scope !== undefined) {
    variables.scope = scope;
  }
  if (scopeID !== undefined) {
    variables.scopeID = scopeID;
  }
  const data = await graphql<{ setPluginConfig: ConsoleConfigInfo }>(
    SET_PLUGIN_CONFIG_MUTATION,
    variables,
    resolvedSignal,
  );
  return data.setPluginConfig;
}

export interface ConsoleConfigPatch {
  backgroundWorkers?: number;
  updateCheckEnabled?: boolean;
  updateCheckChannel?: string;
  remoteEnrollmentEnabled?: boolean;
  /** Server-wide remote streaming cap in bits per second; 0 clears it (CORE-1717). */
  remoteMaxBitrate?: number;
  viewerPairingCodesDisabled?: boolean;
  eventsRetentionDays?: number;
  /** Sign-in session lifetime in days; 0 means sessions never expire (CORE-2303). */
  sessionLifetimeDays?: number;
  deviceExpiryDays?: number;
  /** Admin Session length in minutes; 0 means it never expires (CORE-2303). */
  adminSessionMinutes?: number;
  /** Serve photos without location and device metadata (CORE-3805). */
  stripPhotoMetadata?: boolean;
  /** Approve LAN Viewer join requests without an admin (CORE-2067). */
  lanViewerAutoJoin?: boolean;
  lanViewerSetup?: boolean;
}

const SET_CONSOLE_CONFIG_MUTATION = `mutation SetConsoleConfig($backgroundWorkers: Int, $updateCheckEnabled: Boolean, $updateCheckChannel: String, $remoteEnrollmentEnabled: Boolean, $remoteMaxBitrate: Int, $viewerPairingCodesDisabled: Boolean, $eventsRetentionDays: Int, $sessionLifetimeDays: Int, $adminSessionMinutes: Int, $stripPhotoMetadata: Boolean, $lanViewerAutoJoin: Boolean, $lanViewerSetup: Boolean) { setConsoleConfig(backgroundWorkers: $backgroundWorkers, updateCheckEnabled: $updateCheckEnabled, updateCheckChannel: $updateCheckChannel, remoteEnrollmentEnabled: $remoteEnrollmentEnabled, remoteMaxBitrate: $remoteMaxBitrate, viewerPairingCodesDisabled: $viewerPairingCodesDisabled, eventsRetentionDays: $eventsRetentionDays, sessionLifetimeDays: $sessionLifetimeDays, adminSessionMinutes: $adminSessionMinutes, stripPhotoMetadata: $stripPhotoMetadata, lanViewerAutoJoin: $lanViewerAutoJoin, lanViewerSetup: $lanViewerSetup) { ${CONSOLE_CONFIG_FIELDS} } }`;
const SET_EXPIRY_MUTATION = `mutation SetConsoleConfig($backgroundWorkers: Int, $updateCheckEnabled: Boolean, $updateCheckChannel: String, $remoteEnrollmentEnabled: Boolean, $remoteMaxBitrate: Int, $viewerPairingCodesDisabled: Boolean, $eventsRetentionDays: Int, $deviceExpiryDays: Int, $sessionLifetimeDays: Int, $adminSessionMinutes: Int, $stripPhotoMetadata: Boolean, $lanViewerAutoJoin: Boolean, $lanViewerSetup: Boolean) { setConsoleConfig(backgroundWorkers: $backgroundWorkers, updateCheckEnabled: $updateCheckEnabled, updateCheckChannel: $updateCheckChannel, remoteEnrollmentEnabled: $remoteEnrollmentEnabled, remoteMaxBitrate: $remoteMaxBitrate, viewerPairingCodesDisabled: $viewerPairingCodesDisabled, eventsRetentionDays: $eventsRetentionDays, deviceExpiryDays: $deviceExpiryDays, sessionLifetimeDays: $sessionLifetimeDays, adminSessionMinutes: $adminSessionMinutes, stripPhotoMetadata: $stripPhotoMetadata, lanViewerAutoJoin: $lanViewerAutoJoin, lanViewerSetup: $lanViewerSetup) { deviceExpiryDays ${CONSOLE_CONFIG_FIELDS} } }`;

/** SetConsoleConfig — partially update Console runtime config. */
export async function setConsoleConfig(
  patch: ConsoleConfigPatch,
  signal?: AbortSignal,
): Promise<ConsoleConfigInfo> {
  const data = await graphql<{ setConsoleConfig: ConsoleConfigInfo }>(
    patch.deviceExpiryDays === undefined ? SET_CONSOLE_CONFIG_MUTATION : SET_EXPIRY_MUTATION,
    patch as unknown as Record<string, unknown>,

    signal,
  );
  return data.setConsoleConfig;
}

const UPDATE_STATUS_QUERY =
  "query UpdateStatus { updateStatus { state enabled channel currentVersion latestVersion updateAvailable } }";

/** UpdateStatus — opt-in public release-manifest status. */
export async function fetchUpdateStatus(signal?: AbortSignal): Promise<UpdateStatusInfo> {
  const data = await graphql<{ updateStatus: UpdateStatusInfo }>(UPDATE_STATUS_QUERY, {}, signal);
  return data.updateStatus;
}

const SCRAPER_CREDENTIAL_FIELDS =
  "authRef credentialConfigured credentialStatus credentialError scraperIDs";

const SET_SCRAPER_CREDENTIAL_MUTATION = `mutation SetScraperCredential($authRef: String!, $secret: String!) { setScraperCredential(authRef: $authRef, secret: $secret) { ${SCRAPER_CREDENTIAL_FIELDS} } }`;

/** SetScraperCredential — rotate one AuthRef-scoped scraper credential. */
export async function setScraperCredential(
  authRef: string,
  secret: string,

  signal?: AbortSignal,
): Promise<ScraperCredentialInfo> {
  const data = await graphql<{ setScraperCredential: ScraperCredentialInfo }>(
    SET_SCRAPER_CREDENTIAL_MUTATION,
    { authRef, secret },

    signal,
  );
  return data.setScraperCredential;
}

const VALIDATE_SCRAPER_CREDENTIAL_MUTATION = `mutation ValidateScraperCredential($authRef: String!) { validateScraperCredential(authRef: $authRef) { ${SCRAPER_CREDENTIAL_FIELDS} } }`;

/** ValidateScraperCredential — re-read one AuthRef-scoped credential state. */
export async function validateScraperCredential(
  authRef: string,
  signal?: AbortSignal,
): Promise<ScraperCredentialInfo> {
  const data = await graphql<{
    validateScraperCredential: ScraperCredentialInfo;
  }>(VALIDATE_SCRAPER_CREDENTIAL_MUTATION, { authRef }, signal);
  return data.validateScraperCredential;
}

const DISABLE_SCRAPER_CREDENTIAL_MUTATION = `mutation DisableScraperCredential($authRef: String!) { disableScraperCredential(authRef: $authRef) { ${SCRAPER_CREDENTIAL_FIELDS} } }`;

/** DisableScraperCredential — remove one AuthRef-scoped scraper credential. */
export async function disableScraperCredential(
  authRef: string,
  signal?: AbortSignal,
): Promise<ScraperCredentialInfo> {
  const data = await graphql<{
    disableScraperCredential: ScraperCredentialInfo;
  }>(DISABLE_SCRAPER_CREDENTIAL_MUTATION, { authRef }, signal);
  return data.disableScraperCredential;
}

// --- Operations jobs/governor substrate (ADR-0013 / ADR-0061) -------------

const OPERATIONS_GOVERNOR_QUERY =
  "query OperationsGovernor { operationsGovernor { available generationWorkers backgroundCPUBudget activeTranscodes activeGeneration generationAllowed lowPowerMode transcodePreemptingBackground } }";

/** OperationsGovernor — live resource-governor status for Operations. */
export async function fetchOperationsGovernor(
  signal?: AbortSignal,
): Promise<OperationsGovernorInfo> {
  const data = await graphql<{ operationsGovernor: OperationsGovernorInfo }>(
    OPERATIONS_GOVERNOR_QUERY,
    {},
    signal,
  );
  return data.operationsGovernor;
}

const GOVERNOR_STATE_QUERY =
  "query GovernorState { governorState { available kinds { kind state holding yields waitingPosition waitingSince reason } } }";

/** GovernorState — per-kind admission state: who runs, who waits and why (CORE-4040). */
export async function fetchGovernorState(signal?: AbortSignal): Promise<GovernorStateInfo> {
  const data = await graphql<{ governorState: GovernorStateInfo }>(
    GOVERNOR_STATE_QUERY,
    {},
    signal,
  );
  return data.governorState;
}

const JOB_EVENTS_QUERY =
  "query JobEvents($id: String!) { jobEvents(id: $id) { id jobID occurredAt type payload } }";

/** JobEvents — one job's durable event/log history. */
export async function fetchJobEvents(id: string, signal?: AbortSignal): Promise<JobEventInfo[]> {
  const data = await graphql<{ jobEvents: JobEventInfo[] | null }>(
    JOB_EVENTS_QUERY,
    { id },
    signal,
  );
  return data.jobEvents ?? [];
}

const JOB_CANCEL_MUTATION =
  "mutation JobCancel($id: String!) { jobCancel(id: $id) { id kind class status attempts createdAt updatedAt startedAt finishedAt error progress { current total unit message } } }";

/** JobCancel — request cancellation for a queued/running/yielded job. */
export async function cancelJob(id: string, signal?: AbortSignal): Promise<JobInfo> {
  const data = await graphql<{ jobCancel: JobInfo }>(JOB_CANCEL_MUTATION, { id }, signal);
  return data.jobCancel;
}

const JOB_RETRY_MUTATION =
  "mutation JobRetry($id: String!) { jobRetry(id: $id) { id kind class status attempts createdAt updatedAt startedAt finishedAt error progress { current total unit message } } }";

/** JobRetry — requeue a terminal job using its stored payload/checkpoint. */
export async function retryJob(id: string, signal?: AbortSignal): Promise<JobInfo> {
  const data = await graphql<{ jobRetry: JobInfo }>(JOB_RETRY_MUTATION, { id }, signal);
  return data.jobRetry;
}

const RUN_EVENTS_COMPACTION_MUTATION =
  "mutation RunEventsCompaction { runEventsCompaction { id kind class status attempts createdAt updatedAt startedAt finishedAt error progress { current total unit message } } }";

/** RunEventsCompaction — enqueue an on-demand events.db compaction job. */
export async function runEventsCompaction(signal?: AbortSignal): Promise<JobInfo> {
  const data = await graphql<{ runEventsCompaction: JobInfo }>(
    RUN_EVENTS_COMPACTION_MUTATION,
    {},
    signal,
  );
  return data.runEventsCompaction;
}

// --- Transcode config -----------------------------------------------------

const TRANSCODE_CONFIG_SELECTION =
  "hardwareEnabled codec quality device configuredPreference hardwareAcceleration { accelerator status } maxConcurrentTranscodes effectiveMaxConcurrentTranscodes maxConcurrentTranscodesEnvOverride maxConcurrentTranscodesRestartRequired tempDir effectiveTempDir tempDirEnvOverride tempDirRestartRequired toneMapEnabled";

const TRANSCODE_CONFIG_QUERY = `query TranscodeConfig { transcodeConfig { ${TRANSCODE_CONFIG_SELECTION} } }`;

/** TranscodeConfig — the transcode policy. */
export async function fetchTranscodeConfig(signal?: AbortSignal): Promise<TranscodeConfigInfo> {
  const data = await graphql<{ transcodeConfig: TranscodeConfigInfo }>(
    TRANSCODE_CONFIG_QUERY,
    {},
    signal,
  );
  return data.transcodeConfig;
}

const SET_TRANSCODE_CONFIG_MUTATION = `mutation SetTranscodeConfig($hardwareEnabled: Boolean!, $codec: String!, $quality: String!, $device: String!, $maxConcurrentTranscodes: Int, $clearMaxConcurrentTranscodes: Boolean, $tempDir: String!, $toneMapEnabled: Boolean!) { setTranscodeConfig(hardwareEnabled: $hardwareEnabled, codec: $codec, quality: $quality, device: $device, maxConcurrentTranscodes: $maxConcurrentTranscodes, clearMaxConcurrentTranscodes: $clearMaxConcurrentTranscodes, tempDir: $tempDir, toneMapEnabled: $toneMapEnabled) { ${TRANSCODE_CONFIG_SELECTION} } }`;

/**
 * SetTranscodeConfig — set the transcode policy. A null cap clears the stored
 * cap back to automatic; the server rejects a zero or negative cap and a temp
 * directory that does not exist or is not writable.
 */
export async function setTranscodeConfig(
  config: TranscodeConfigUpdate,
  signal?: AbortSignal,
): Promise<TranscodeConfigInfo> {
  const data = await graphql<{ setTranscodeConfig: TranscodeConfigInfo }>(
    SET_TRANSCODE_CONFIG_MUTATION,
    {
      hardwareEnabled: config.hardwareEnabled,
      codec: config.codec,
      quality: config.quality,
      device: config.device,
      maxConcurrentTranscodes: config.maxConcurrentTranscodes,
      clearMaxConcurrentTranscodes: config.maxConcurrentTranscodes === null,
      tempDir: config.tempDir,
      toneMapEnabled: config.toneMapEnabled,
    },
    signal,
  );
  return data.setTranscodeConfig;
}

// --- Live sessions (ADR-0007) ---------------------------------------------

const LIVE_SESSIONS_QUERY =
  "query LiveSessions { liveSessions { sessionID deviceID deviceName profileID profileName mediaID title transcoding playMethod playReason bitrate positionSeconds durationSeconds } }";

/** LiveSessions — the active playback sessions across all devices. */
export async function fetchLiveSessions(signal?: AbortSignal): Promise<LiveSessionInfo[]> {
  const data = await graphql<{ liveSessions: LiveSessionInfo[] | null }>(
    LIVE_SESSIONS_QUERY,
    {},
    signal,
  );
  return data.liveSessions ?? [];
}

// --- Dashboard: host metrics, play history, rankings ------------------------

const HOST_METRICS_QUERY =
  "query HostMetrics { hostMetrics { intervalSeconds samples { at cpuPercent cpuKnown memoryUsedBytes memoryTotalBytes sentBytesPerSecond receivedBytesPerSecond } } }";

/** HostMetrics — the server's CPU, memory and network use over the last hour. */
export async function fetchHostMetrics(signal?: AbortSignal): Promise<HostMetricsInfo> {
  const data = await graphql<{ hostMetrics: HostMetricsInfo | null }>(
    HOST_METRICS_QUERY,
    {},
    signal,
  );
  const info = data.hostMetrics;
  return { intervalSeconds: info?.intervalSeconds ?? 0, samples: info?.samples ?? [] };
}

const STALL_INCIDENT_FIELDS =
  "id sessionID mediaID title deviceName profileName startedAt endedAt lostSeconds source cause confidence confidenceKnown";

const PLAYBACK_STALLS_QUERY = `query PlaybackStalls($limit: Int) { playbackStalls(limit: $limit) { enabled intervalSeconds retentionSeconds incidents { ${STALL_INCIDENT_FIELDS} } } }`;

/** PlaybackStalls — recent stall incidents, newest first (CORE-3842). */
export async function fetchPlaybackStalls(signal?: AbortSignal): Promise<PlaybackStallsInfo> {
  const data = await graphql<{ playbackStalls: PlaybackStallsInfo | null }>(
    PLAYBACK_STALLS_QUERY,
    {},
    signal,
  );
  const info = data.playbackStalls;
  return {
    enabled: info?.enabled ?? false,
    intervalSeconds: info?.intervalSeconds ?? 0,
    retentionSeconds: info?.retentionSeconds ?? 0,
    incidents: info?.incidents ?? [],
  };
}

export const ITEM_REPORT_FIELDS =
  "id mediaID mediaTitle libraryID category comment status reporterProfileID reporterName createdAt updatedAt resolvedAt comments { id authorName body createdAt }";

const ITEM_REPORTS_QUERY = `query ItemReports($status: String, $limit: Int) { itemReports(status: $status, limit: $limit) { ${ITEM_REPORT_FIELDS} } }`;

/** ItemReports — Profiles' problem reports, newest first (CORE-4256). An
 * empty status lists open and resolved reports alike. */
export async function fetchItemReports(
  status: ItemReportStatus | "",
  signal?: AbortSignal,
): Promise<ItemReportInfo[]> {
  const data = await graphql<{ itemReports: ItemReportInfo[] | null }>(
    ITEM_REPORTS_QUERY,
    status ? { status } : {},
    signal,
  );
  return data.itemReports ?? [];
}

const COMMENT_ITEM_REPORT_MUTATION = `mutation CommentItemReport($id: String!, $body: String!) { commentItemReport(id: $id, body: $body) { ${ITEM_REPORT_FIELDS} } }`;

/** Adds an admin comment; the server tells the reporter. */
export async function commentItemReport(id: string, body: string): Promise<ItemReportInfo> {
  const data = await graphql<{ commentItemReport: ItemReportInfo }>(COMMENT_ITEM_REPORT_MUTATION, {
    id,
    body,
  });
  return data.commentItemReport;
}

const SET_ITEM_REPORT_STATUS_MUTATION = `mutation SetItemReportStatus($id: String!, $status: String!) { setItemReportStatus(id: $id, status: $status) { ${ITEM_REPORT_FIELDS} } }`;

/** Resolves or reopens a report; resolving tells the reporter. */
export async function setItemReportStatus(
  id: string,
  status: ItemReportStatus,
): Promise<ItemReportInfo> {
  const data = await graphql<{ setItemReportStatus: ItemReportInfo }>(
    SET_ITEM_REPORT_STATUS_MUTATION,
    { id, status },
  );
  return data.setItemReportStatus;
}

const PLAYBACK_STALL_ANALYSIS_QUERY = `query PlaybackStallAnalysis($incidentID: String) { playbackStallAnalysis(incidentID: $incidentID) { incident { ${STALL_INCIDENT_FIELDS} } findings { cause confidence confidenceKnown evidence { key value } fixes } otherStreams uploadCapacityBps uploadCapacityEstimated } }`;

/** PlaybackStallAnalysis — an incident's likely causes, most likely first. */
export async function fetchPlaybackStallAnalysis(
  incidentID: string,
  signal?: AbortSignal,
): Promise<PlaybackStallAnalysisInfo> {
  const data = await graphql<{ playbackStallAnalysis: PlaybackStallAnalysisInfo }>(
    PLAYBACK_STALL_ANALYSIS_QUERY,
    { incidentID },
    signal,
  );
  return data.playbackStallAnalysis;
}

const PLAY_HISTORY_QUERY = `query PlayHistory($profileID: String, $libraryID: String, $mediaID: String, $deviceID: String, $playMethod: String, $since: String, $until: String, $limit: Int) { playHistory(profileID: $profileID, libraryID: $libraryID, mediaID: $mediaID, deviceID: $deviceID, playMethod: $playMethod, since: $since, until: $until, limit: $limit) { ${PLAY_FIELDS} } }`;

/** PlayHistory — past plays, newest first, optionally filtered. */
export async function fetchPlayHistory(
  filter: PlayHistoryFilter = {},
  signal?: AbortSignal,
): Promise<PlayInfo[]> {
  const data = await graphql<{ playHistory: PlayInfo[] | null }>(
    PLAY_HISTORY_QUERY,
    playVariables(filter),
    signal,
  );
  return data.playHistory ?? [];
}

const PLAY_STATS_QUERY = `query PlayStats($profileID: String, $libraryID: String, $mediaID: String, $deviceID: String, $playMethod: String, $windowDays: Int, $since: String, $until: String, $utcOffsetMinutes: Int) { playStats(profileID: $profileID, libraryID: $libraryID, mediaID: $mediaID, deviceID: $deviceID, playMethod: $playMethod, windowDays: $windowDays, since: $since, until: $until, utcOffsetMinutes: $utcOffsetMinutes) { ${PLAY_STATS_FIELDS} } }`;

/** PlayStats — totals and breakdowns by user, item, device, play method and
 * day over a 7, 30 or 90 day window or a date range, optionally filtered. */
export async function fetchPlayStats(
  filter: PlayStatsFilter,
  signal?: AbortSignal,
): Promise<PlayStatsInfo> {
  const data = await graphql<{ playStats: PlayStatsInfo | null }>(
    PLAY_STATS_QUERY,
    { ...playVariables(filter), utcOffsetMinutes: utcOffsetMinutes() },
    signal,
  );
  return normalizePlayStats(data.playStats);
}

const TERMINATE_SESSION_MUTATION =
  "mutation TerminateSession($sessionID: String!) { terminateSession(sessionID: $sessionID) { sessionID } }";

/** TerminateSession — terminate one live session. */
export async function terminateSession(
  sessionID: string,
  signal?: AbortSignal,
): Promise<TerminateSessionResult> {
  const data = await graphql<{ terminateSession: TerminateSessionResult }>(
    TERMINATE_SESSION_MUTATION,
    { sessionID },

    signal,
  );
  return data.terminateSession;
}

// --- Device administration (ADR-0081) -------------------------------------

const DEVICES_QUERY =
  "query Devices { devices { deviceID name role revoked current signedIn playerProfileID playerDisplayName } }";

/** Devices — every enrolled device for the Console administration list. */
export async function fetchDevices(signal?: AbortSignal): Promise<DeviceInfo[]> {
  const data = await graphql<{ devices: DeviceInfo[] | null }>(DEVICES_QUERY, {}, signal);
  return data.devices ?? [];
}

const REVOKE_DEVICE_MUTATION =
  "mutation RevokeDevice($deviceID: String!) { revokeDevice(deviceID: $deviceID) { deviceID transcodesAborted } }";

/** RevokeDevice — revoke one device credential (invalidates its sessions and
 * stream tokens, aborts its in-flight transcodes). */
export async function revokeDevice(
  deviceID: string,
  signal?: AbortSignal,
): Promise<RevokeDeviceResult> {
  const data = await graphql<{ revokeDevice: RevokeDeviceResult }>(
    REVOKE_DEVICE_MUTATION,
    {
      deviceID,
    },
    signal,
  );
  return data.revokeDevice;
}

const REVOKE_ALL_DEVICES_MUTATION =
  "mutation RevokeAllDevices { revokeAllDevices { revokedCount transcodesAborted } }";

/** RevokeAllDevices — revoke every device EXCEPT the current browser. */
export async function revokeAllDevices(signal?: AbortSignal): Promise<RevokeAllDevicesResult> {
  const data = await graphql<{ revokeAllDevices: RevokeAllDevicesResult }>(
    REVOKE_ALL_DEVICES_MUTATION,
    {},

    signal,
  );
  return data.revokeAllDevices;
}

const SET_DEVICE_ROLE_MUTATION =
  "mutation SetDeviceRole($deviceID: String!, $role: String!) { setDeviceRole(deviceID: $deviceID, role: $role) { deviceID name role revoked current } }";

/** SetDeviceRole — promote or demote an enrolled non-current device. */
export async function setDeviceRole(
  deviceID: string,
  role: string,
  signal?: AbortSignal,
): Promise<DeviceInfo> {
  const data = await graphql<{ setDeviceRole: DeviceInfo }>(
    SET_DEVICE_ROLE_MUTATION,
    {
      deviceID,
      role,
    },
    signal,
  );
  return data.setDeviceRole;
}

// --- Player displays (ADR-0240) --------------------------------------------

const DEVICE_FIELDS =
  "deviceID name role revoked current signedIn playerProfileID playerDisplayName";

const SET_DEVICE_PLAYER_BINDING_MUTATION = `mutation SetDevicePlayerBinding($deviceID: String!, $profileID: String!, $displayName: String) { setDevicePlayerBinding(deviceID: $deviceID, profileID: $profileID, displayName: $displayName) { ${DEVICE_FIELDS} } }`;

/** SetDevicePlayerBinding — bind a Device to a Player Profile as a player display (D2). */
export async function setDevicePlayerBinding(
  deviceID: string,
  profileID: string,
  displayName?: string,
  signal?: AbortSignal,
): Promise<DeviceInfo> {
  const vars: Record<string, unknown> = { deviceID, profileID };
  if (displayName) vars.displayName = displayName;
  const data = await graphql<{ setDevicePlayerBinding: DeviceInfo }>(
    SET_DEVICE_PLAYER_BINDING_MUTATION,
    vars,
    signal,
  );
  return data.setDevicePlayerBinding;
}

const CLEAR_DEVICE_PLAYER_BINDING_MUTATION = `mutation ClearDevicePlayerBinding($deviceID: String!) { clearDevicePlayerBinding(deviceID: $deviceID) { ${DEVICE_FIELDS} } }`;

/** ClearDevicePlayerBinding — return a bound Device to an ordinary viewer (D2). */
export async function clearDevicePlayerBinding(
  deviceID: string,
  signal?: AbortSignal,
): Promise<DeviceInfo> {
  const data = await graphql<{ clearDevicePlayerBinding: DeviceInfo }>(
    CLEAR_DEVICE_PLAYER_BINDING_MUTATION,
    { deviceID },
    signal,
  );
  return data.clearDevicePlayerBinding;
}

const CONTROLLERS_FIELDS = "playerControllers { profileID allAdults include exclude }";

const PLAYER_PROFILES_QUERY = `query PlayerProfiles { playerProfiles { id name kind libraryIDs walkUpEnabled ${CONTROLLERS_FIELDS} } }`;

/** A Player Profile as the Console lists it, with its controllers (D1, D4, D7). */
export type PlayerProfileAdminInfo = ProfileAdminInfo & {
  playerControllers?: PlayerControllersInfo | null;
};

/**
 * fetchPlayerProfiles — the household's Player Profiles. `profiles` leaves
 * them out because it backs the viewer's picker, so the Console reads them
 * from this owner-only listing.
 */
export async function fetchPlayerProfiles(signal?: AbortSignal): Promise<PlayerProfileAdminInfo[]> {
  const data = await graphql<{
    playerProfiles: Omit<PlayerProfileAdminInfo, "disabled">[] | null;
  }>(PLAYER_PROFILES_QUERY, {}, signal);
  return (data.playerProfiles ?? []).map((p) => ({ ...p, disabled: false }));
}

const SET_PLAYER_WALK_UP_MUTATION =
  "mutation SetPlayerWalkUp($profileID: String!, $enabled: Boolean!) { setPlayerWalkUp(profileID: $profileID, enabled: $enabled) { id walkUpEnabled } }";

/** SetPlayerWalkUp — turn walk-up browsing on or off for a Player Profile (D7). */
export async function setPlayerWalkUp(
  profileID: string,
  enabled: boolean,
  signal?: AbortSignal,
): Promise<{ id: string; walkUpEnabled: boolean }> {
  const data = await graphql<{ setPlayerWalkUp: { id: string; walkUpEnabled: boolean } }>(
    SET_PLAYER_WALK_UP_MUTATION,
    { profileID, enabled },
    signal,
  );
  return data.setPlayerWalkUp;
}

const SET_PLAYER_CONTROLLERS_MUTATION = `mutation SetPlayerControllers($profileID: String!, $allAdults: Boolean, $include: [String!], $exclude: [String!]) { setPlayerControllers(profileID: $profileID, allAdults: $allAdults, include: $include, exclude: $exclude) { id ${CONTROLLERS_FIELDS} } }`;

/** SetPlayerControllers — replace a Player Profile's controllers list (D4). */
export async function setPlayerControllers(
  profileID: string,
  controllers: { allAdults: boolean; include: string[]; exclude: string[] },
  signal?: AbortSignal,
): Promise<PlayerControllersInfo | null> {
  const data = await graphql<{
    setPlayerControllers: { id: string; playerControllers?: PlayerControllersInfo | null };
  }>(SET_PLAYER_CONTROLLERS_MUTATION, { profileID, ...controllers }, signal);
  return data.setPlayerControllers.playerControllers ?? null;
}

// --- Playback rendition cache (ADR-0057, PLAY-7) --------------------------

const PLAYBACK_CACHE_QUERY =
  "query PlaybackRenditionCache { playbackRenditionCache { configured ready generating failed evicted readyBytes budgetBytes } }";

/** PlaybackRenditionCache — the operator cache-health snapshot. */
export async function fetchPlaybackCache(signal?: AbortSignal): Promise<PlaybackCacheInfo> {
  const data = await graphql<{ playbackRenditionCache: PlaybackCacheInfo }>(
    PLAYBACK_CACHE_QUERY,
    {},
    signal,
  );
  return data.playbackRenditionCache;
}

const PRECOMPUTE_RENDITIONS_MUTATION =
  "mutation PrecomputePlaybackRenditions($mediaID: ID!) { precomputePlaybackRenditions(mediaID: $mediaID) { affected } }";

/** PrecomputePlaybackRenditions — explicit generation for one Media's ladder. */
export async function precomputePlaybackRenditions(
  mediaID: string,

  signal?: AbortSignal,
): Promise<PlaybackCacheOpResult> {
  const data = await graphql<{
    precomputePlaybackRenditions: PlaybackCacheOpResult;
  }>(PRECOMPUTE_RENDITIONS_MUTATION, { mediaID }, signal);
  return data.precomputePlaybackRenditions;
}

const EVICT_PLAYBACK_CACHE_MUTATION =
  "mutation EvictPlaybackRenditionCache { evictPlaybackRenditionCache { affected } }";

/** EvictPlaybackRenditionCache — an immediate over-budget eviction pass. */
export async function evictPlaybackRenditionCache(
  signal?: AbortSignal,
): Promise<PlaybackCacheOpResult> {
  const data = await graphql<{
    evictPlaybackRenditionCache: PlaybackCacheOpResult;
  }>(EVICT_PLAYBACK_CACHE_MUTATION, {}, signal);
  return data.evictPlaybackRenditionCache;
}

// --- Capability runtime gating (ADR-0124 §5) ------------------------------

const CAPABILITY_STATES_QUERY =
  "query CapabilityStates { capabilityStates { id kind enabled flippable reason } }";

/** CapabilityStates — the runtime state of every compiled-in capability with the
 * operator's Workflow toggles applied. Probe-derived capabilities report
 * `enabled:false, reason:probe-absent` and `flippable:false` (auto-detected,
 * never operator-flipped). Suppressed entirely on App Store binaries. */
export async function fetchCapabilityStates(
  signal?: AbortSignal,
  options?: GraphQLOptions,
): Promise<CapabilityStateInfo[]> {
  const data = await graphql<{ capabilityStates: CapabilityStateInfo[] }>(
    CAPABILITY_STATES_QUERY,
    {},
    signal,
    options,
  );
  return data.capabilityStates;
}

const SET_CAPABILITY_ENABLED_MUTATION =
  "mutation SetCapabilityEnabled($capability: String!, $enabled: Boolean!) { setCapabilityEnabled(capability: $capability, enabled: $enabled) { id kind enabled flippable reason } }";

/** SetCapabilityEnabled — flip one Workflow capability's runtime enabled state.
 * An audited, attributed, Admin-Session-gated mutation; only flippable Workflow
 * capabilities are valid targets. Returns the refreshed capability states. */
export async function setCapabilityEnabled(
  capability: string,
  enabled: boolean,

  signal?: AbortSignal,
): Promise<CapabilityStateInfo[]> {
  const data = await graphql<{
    setCapabilityEnabled: CapabilityStateInfo[];
  }>(SET_CAPABILITY_ENABLED_MUTATION, { capability, enabled }, signal);
  return data.setCapabilityEnabled;
}

// --- Access schedules (ADR-0007 / ADR-0004) -------------------------------

const ACCESS_SCHEDULE_QUERY =
  "query AccessSchedule($profileID: String!) { accessSchedule(profileID: $profileID) { profileID windows { weekday startMinute endMinute } } }";

/** AccessSchedule — a Profile's allowed access windows. */
export async function fetchAccessSchedule(
  profileID: string,
  signal?: AbortSignal,
): Promise<AccessScheduleInfo> {
  const data = await graphql<{ accessSchedule: AccessScheduleInfo | null }>(
    ACCESS_SCHEDULE_QUERY,
    { profileID },
    signal,
  );
  return data.accessSchedule ?? { profileID, windows: [] };
}

const SET_ACCESS_SCHEDULE_MUTATION =
  "mutation SetAccessSchedule($profileID: String!, $windows: [AccessWindowInput!]!) { setAccessSchedule(profileID: $profileID, windows: $windows) { profileID windows { weekday startMinute endMinute } } }";

/** SetAccessSchedule — replace a Profile's allowed access windows. */
export async function setAccessSchedule(
  profileID: string,
  windows: AccessWindowInput[],

  signal?: AbortSignal,
): Promise<AccessScheduleInfo> {
  const data = await graphql<{ setAccessSchedule: AccessScheduleInfo }>(
    SET_ACCESS_SCHEDULE_MUTATION,
    { profileID, windows },

    signal,
  );
  return data.setAccessSchedule;
}

// --- Enforced certification filters (ADR-0028 §5) -------------------------

const ENFORCED_FILTERS_QUERY =
  "query EnforcedFilters { profiles { id name kind remoteMaxBitrate certificationCeilings { pluginID ceiling allowUnrated } } plugins { id displayName certificationScale } }";

/** The enforced-filters Console screen payload (profiles + plugins-with-scale). */
export interface EnforcedFiltersData {
  profiles: EnforcedFilterProfile[];
  plugins: EnforcedFilterPlugin[];
}

/** EnforcedFilters — Profiles' ceilings + plugins' certification scales. */
export async function fetchEnforcedFilters(signal?: AbortSignal): Promise<EnforcedFiltersData> {
  const data = await graphql<{
    profiles: EnforcedFilterProfile[] | null;
    plugins: EnforcedFilterPlugin[] | null;
  }>(ENFORCED_FILTERS_QUERY, {}, signal);
  return { profiles: data.profiles ?? [], plugins: data.plugins ?? [] };
}

const SET_CERTIFICATION_CEILING_MUTATION =
  "mutation SetCertificationCeiling($profileID: String!, $pluginID: String!, $ceiling: String!) { setCertificationCeiling(profileID: $profileID, pluginID: $pluginID, ceiling: $ceiling) { id certificationCeilings { pluginID ceiling allowUnrated } } }";

/** SetCertificationCeiling — set a Profile's per-plugin certification ceiling. */
export async function setCertificationCeiling(
  profileID: string,
  pluginID: string,
  ceiling: string,

  signal?: AbortSignal,
): Promise<CertificationCeilingResult> {
  const data = await graphql<{
    setCertificationCeiling: CertificationCeilingResult;
  }>(SET_CERTIFICATION_CEILING_MUTATION, { profileID, pluginID, ceiling }, signal);
  return data.setCertificationCeiling;
}

// --- qBittorrent ingest (ADR-0020) ----------------------------------------

const QBITTORRENT_INGEST_QUERY =
  "query QBittorrentIngest { qbittorrentIngest { config { enabled routes { category libraryID } } status { releaseName category outcome libraryID detail } } }";

/** QBittorrentIngest — the ingest config + recent ingest status (read-only). */
export async function fetchQBittorrentIngest(signal?: AbortSignal): Promise<QBittorrentIngestInfo> {
  const data = await graphql<{ qbittorrentIngest: QBittorrentIngestInfo }>(
    QBITTORRENT_INGEST_QUERY,
    {},
    signal,
  );
  return data.qbittorrentIngest;
}

// --- Jellyfin-compatible API settings (ADR-0171, CORE-2683) -----------------

const JELLYFIN_COMPAT_FIELDS =
  "enabled allowedCIDRs trustedProxyCIDRs libraries { id title allowed } profiles { id name integrationSignIn }";

const JELLYFIN_COMPAT_QUERY = `query JellyfinCompat { jellyfinCompat { ${JELLYFIN_COMPAT_FIELDS} } }`;

/** JellyfinCompat — the compatibility API settings, shareable Libraries and adult Profiles. */
export async function fetchJellyfinCompat(signal?: AbortSignal): Promise<JellyfinCompatInfo> {
  const data = await graphql<{ jellyfinCompat: JellyfinCompatInfo }>(
    JELLYFIN_COMPAT_QUERY,
    {},
    signal,
  );
  return data.jellyfinCompat;
}

const SET_JELLYFIN_COMPAT_MUTATION = `mutation SetJellyfinCompat($enabled: Boolean, $allowedCIDRs: [String!], $trustedProxyCIDRs: [String!], $libraryIDs: [String!]) { setJellyfinCompat(enabled: $enabled, allowedCIDRs: $allowedCIDRs, trustedProxyCIDRs: $trustedProxyCIDRs, libraryIDs: $libraryIDs) { ${JELLYFIN_COMPAT_FIELDS} } }`;

/** SetJellyfinCompat — change only the given settings; the server normalizes CIDRs. */
export async function setJellyfinCompat(
  update: JellyfinCompatUpdate,
  signal?: AbortSignal,
): Promise<JellyfinCompatInfo> {
  const data = await graphql<{ setJellyfinCompat: JellyfinCompatInfo }>(
    SET_JELLYFIN_COMPAT_MUTATION,
    { ...update },
    signal,
  );
  return data.setJellyfinCompat;
}

const SET_PROFILE_INTEGRATION_SIGN_IN_MUTATION =
  "mutation SetProfileIntegrationSignIn($profileID: String!, $enabled: Boolean!) { setProfileIntegrationSignIn(profileID: $profileID, enabled: $enabled) { id name integrationSignIn } }";

/** SetProfileIntegrationSignIn — opt one Profile in or out; off signs it out of every tool. */
export async function setProfileIntegrationSignIn(
  profileID: string,
  enabled: boolean,
  signal?: AbortSignal,
): Promise<JellyfinCompatProfileInfo> {
  const data = await graphql<{ setProfileIntegrationSignIn: JellyfinCompatProfileInfo }>(
    SET_PROFILE_INTEGRATION_SIGN_IN_MUTATION,
    { profileID, enabled },
    signal,
  );
  return data.setProfileIntegrationSignIn;
}

const JELLYFIN_COMPAT_KEY_FIELDS =
  "id profileID profileName name scopes createdAt lastUsedAt revokedAt";

const JELLYFIN_COMPAT_KEYS_QUERY = `query JellyfinCompatKeys { jellyfinCompatKeys { ${JELLYFIN_COMPAT_KEY_FIELDS} } }`;

/** JellyfinCompatKeys — every integration key, revoked ones included, newest first. */
export async function fetchJellyfinCompatKeys(
  signal?: AbortSignal,
): Promise<JellyfinCompatKeyInfo[]> {
  const data = await graphql<{ jellyfinCompatKeys: JellyfinCompatKeyInfo[] }>(
    JELLYFIN_COMPAT_KEYS_QUERY,
    {},
    signal,
  );
  return data.jellyfinCompatKeys;
}

const CREATE_JELLYFIN_COMPAT_KEY_MUTATION = `mutation CreateJellyfinCompatKey($profileID: String!, $name: String!) { createJellyfinCompatKey(profileID: $profileID, name: $name) { token key { ${JELLYFIN_COMPAT_KEY_FIELDS} } } }`;

/** CreateJellyfinCompatKey — mint a key for an opted-in Profile; the token is shown once. */
export async function createJellyfinCompatKey(
  profileID: string,
  name: string,
  signal?: AbortSignal,
): Promise<CreatedJellyfinCompatKeyInfo> {
  const data = await graphql<{ createJellyfinCompatKey: CreatedJellyfinCompatKeyInfo }>(
    CREATE_JELLYFIN_COMPAT_KEY_MUTATION,
    { profileID, name },
    signal,
  );
  return data.createJellyfinCompatKey;
}

const REVOKE_JELLYFIN_COMPAT_KEY_MUTATION = `mutation RevokeJellyfinCompatKey($id: String!) { revokeJellyfinCompatKey(id: $id) { ${JELLYFIN_COMPAT_KEY_FIELDS} } }`;

/** RevokeJellyfinCompatKey — the key stops working at once. */
export async function revokeJellyfinCompatKey(
  id: string,
  signal?: AbortSignal,
): Promise<JellyfinCompatKeyInfo> {
  const data = await graphql<{ revokeJellyfinCompatKey: JellyfinCompatKeyInfo }>(
    REVOKE_JELLYFIN_COMPAT_KEY_MUTATION,
    { id },
    signal,
  );
  return data.revokeJellyfinCompatKey;
}

// --- Admin API tokens (ADR-0013) ------------------------------------------

const API_TOKENS_QUERY = "query APITokens { apiTokens { id name createdAt lastUsedAt revoked } }";

/** APITokens — the admin API tokens. */
export async function fetchAPITokens(signal?: AbortSignal): Promise<APITokenInfo[]> {
  const data = await graphql<{ apiTokens: APITokenInfo[] | null }>(API_TOKENS_QUERY, {}, signal);
  return data.apiTokens ?? [];
}

const REVOKE_API_TOKEN_MUTATION =
  "mutation RevokeAPIToken($id: String!) { revokeApiToken(id: $id) { id name createdAt lastUsedAt revoked } }";

/** RevokeAPIToken — revoke one admin API token. */
export async function revokeAPIToken(id: string, signal?: AbortSignal): Promise<APITokenInfo> {
  const data = await graphql<{ revokeApiToken: APITokenInfo }>(
    REVOKE_API_TOKEN_MUTATION,
    { id },
    signal,
  );
  return data.revokeApiToken;
}

const CREATE_API_TOKEN_MUTATION =
  "mutation CreateAPIToken($name: String!) { createApiToken(name: $name) { token info { id name createdAt lastUsedAt revoked } } }";

/** CreateAPIToken — mint an admin API token (token shown once). */
export async function createAPIToken(
  name: string,
  signal?: AbortSignal,
): Promise<CreatedAPITokenInfo> {
  const data = await graphql<{ createApiToken: CreatedAPITokenInfo }>(
    CREATE_API_TOKEN_MUTATION,
    {
      name,
    },
    signal,
  );
  return data.createApiToken;
}

// --- Scoped API keys (ADR-0040) -------------------------------------------

const API_KEYS_QUERY =
  "query APIKeys { apiKeys { id name scopes profileID createdAt lastUsedAt revoked } }";

/** APIKeys — the scoped developer API keys. */
export async function fetchAPIKeys(signal?: AbortSignal): Promise<ScopedAPIKeyInfo[]> {
  const data = await graphql<{ apiKeys: ScopedAPIKeyInfo[] | null }>(API_KEYS_QUERY, {}, signal);
  return data.apiKeys ?? [];
}

const REVOKE_API_KEY_MUTATION =
  "mutation RevokeAPIKey($id: String!) { revokeApiKey(id: $id) { id name scopes profileID createdAt lastUsedAt revoked } }";

/** RevokeAPIKey — revoke one scoped API key. */
export async function revokeAPIKey(id: string, signal?: AbortSignal): Promise<ScopedAPIKeyInfo> {
  const data = await graphql<{ revokeApiKey: ScopedAPIKeyInfo }>(
    REVOKE_API_KEY_MUTATION,
    { id },
    signal,
  );
  return data.revokeApiKey;
}

const CREATE_API_KEY_MUTATION =
  "mutation CreateAPIKey($name: String!, $scopes: [String!]!) { createApiKey(name: $name, scopes: $scopes) { key info { id name scopes profileID createdAt lastUsedAt revoked } } }";

/** CreateAPIKey — mint a scoped API key (key shown once). */
export async function createAPIKey(
  name: string,
  scopes: string[],

  signal?: AbortSignal,
): Promise<CreatedScopedAPIKeyInfo> {
  const data = await graphql<{ createApiKey: CreatedScopedAPIKeyInfo }>(
    CREATE_API_KEY_MUTATION,
    {
      name,
      scopes,
    },
    signal,
  );
  return data.createApiKey;
}

// --- Profile administration (ADR-0086 — Admin-Session-gated) --------------
// The vanilla app.js has no Profiles admin surface, so these strings are copied
// from the server's authoritative contract tests in internal/graph/graph_test.go
// (CreateProfile / UpdateProfile cases) rather than app.js — same VERBATIM
// discipline, against the server-tested shape.

export async function fetchProfileEntryPins(signal?: AbortSignal) {
  const data = await graphql<{
    profiles: { id: string; name: string; kind: string; entryPinSet?: boolean }[] | null;
  }>("query Profiles { profiles { id name kind entryPinSet } }", {}, signal);
  return data.profiles ?? [];
}

export async function setProfileSubtitleLanguages(
  profileID: string,
  subtitleLanguages: string[],
  signal?: AbortSignal,
): Promise<string[]> {
  const data = await graphql<{ updateProfile: { subtitleLanguages: string[] } }>(
    "mutation UpdateProfile($profileID: String!, $subtitleLanguages: [String!]!) { updateProfile(profileID: $profileID, subtitleLanguages: $subtitleLanguages) { subtitleLanguages } }",
    { profileID, subtitleLanguages },
    signal,
    { adminUnlock: false },
  );
  return data.updateProfile.subtitleLanguages;
}

const PROFILES_ADMIN_QUERY =
  "query Profiles { profiles { id name kind avatar pictureURL entryPinSet } }";

/**
 * fetchProfilesAdmin — the household Profiles for the Console Profiles lane.
 * The server `profiles` query excludes Disabled Profiles (graph.go), so a
 * disabled/offboarded Profile drops off the list (there is no re-enable query
 * yet — server follow-up).
 */
export async function fetchProfilesAdmin(signal?: AbortSignal): Promise<ProfileAdminInfo[]> {
  const data = await graphql<{
    profiles: Omit<ProfileAdminInfo, "disabled">[] | null;
  }>(PROFILES_ADMIN_QUERY, {}, signal);
  return (data.profiles ?? []).map((p) => ({ ...p, disabled: false }));
}

const CREATE_PROFILE_MUTATION =
  "mutation CreateProfile($name: String!, $kind: String!) { createProfile(name: $name, kind: $kind) { id name kind libraryIDs } }";

/** CreateProfile — create a household Profile (adult/managed). Admin-gated. */
export async function createProfile(
  name: string,
  kind: string,
  signal?: AbortSignal,
): Promise<ProfileAdminInfo> {
  const data = await graphql<{
    createProfile: { id: string; name: string; kind: string; libraryIDs: string[] };
  }>(CREATE_PROFILE_MUTATION, { name, kind }, signal);
  return { ...data.createProfile, disabled: false };
}

const DISABLE_PROFILE_MUTATION =
  "mutation UpdateProfile($profileID: String!, $disabled: Boolean) { updateProfile(profileID: $profileID, disabled: $disabled) { id disabled } }";

/**
 * disableProfile — offboard a Profile (ADR-0086 §30): hides it from pickers and
 * refuses new sessions while engagement history is preserved. A thin
 * updateProfile(disabled:true). Admin-gated. One-way in the web Console today
 * (no re-enable query) — the UI confirms + explains the effects before acting.
 */
export async function disableProfile(
  profileID: string,

  signal?: AbortSignal,
): Promise<{ id: string; disabled: boolean }> {
  const data = await graphql<{
    updateProfile: { id: string; disabled: boolean };
  }>(DISABLE_PROFILE_MUTATION, { profileID, disabled: true }, signal);
  return data.updateProfile;
}

const UPDATE_PROFILE_MUTATION =
  "mutation UpdateProfile($profileID: String!, $name: String!, $kind: String!) { updateProfile(profileID: $profileID, name: $name, kind: $kind) { id name kind libraryIDs disabled } }";

/** UpdateProfile — edit a Profile's display name and kind. Admin-gated. */
export async function updateProfile(
  profileID: string,
  name: string,
  kind: string,

  signal?: AbortSignal,
): Promise<ProfileAdminInfo> {
  const data = await graphql<{ updateProfile: ProfileAdminInfo }>(
    UPDATE_PROFILE_MUTATION,
    {
      profileID,
      name,
      kind,
    },
    signal,
  );
  return data.updateProfile;
}

const SET_PROFILE_ENTRY_PIN_MUTATION =
  "mutation UpdateProfile($profileID: String!, $entryPIN: String!) { updateProfile(profileID: $profileID, entryPIN: $entryPIN) { id } }";

/**
 * Set an adult Profile's entry PIN separately from other Profile settings. The Manage self-service
 * page passes `{ adminUnlock: false }` so a challenge fails instead of prompting for admin unlock.
 */
export async function setProfileEntryPin(
  profileID: string,
  entryPIN: string,
  signal?: AbortSignal,
  options?: { adminUnlock?: boolean },
): Promise<void> {
  await graphql<{ updateProfile: { id: string } }>(
    SET_PROFILE_ENTRY_PIN_MUTATION,
    { profileID, entryPIN },
    signal,
    options,
  );
}

const REORDER_PROFILES_MUTATION =
  "mutation ReorderProfiles($profileIDs: [String!]!) { reorderProfiles(profileIDs: $profileIDs) { id } }";

/**
 * ReorderProfiles — set the order every Profile picker shows (CORE-2477).
 * Profiles left out keep their relative order after the listed ones.
 * Admin-gated.
 */
export async function reorderProfiles(
  profileIDs: string[],
  signal?: AbortSignal,
): Promise<string[]> {
  const data = await graphql<{ reorderProfiles: { id: string }[] }>(
    REORDER_PROFILES_MUTATION,
    { profileIDs },
    signal,
  );
  return data.reorderProfiles.map((p) => p.id);
}

const SET_PROFILE_AVATAR_MUTATION =
  "mutation SetProfileAvatar($profileID: String!, $avatar: String!) { setProfileAvatar(profileID: $profileID, avatar: $avatar) { id avatar } }";

/**
 * SetProfileAvatar — set any Profile's avatar token (icon and colour,
 * CORE-1241); an empty token restores the generated avatar. Admin-gated.
 */
export async function setProfileAvatar(
  profileID: string,
  avatar: string,
  signal?: AbortSignal,
): Promise<string> {
  const data = await graphql<{ setProfileAvatar: { id: string; avatar?: string } }>(
    SET_PROFILE_AVATAR_MUTATION,
    { profileID, avatar },
    signal,
  );
  return data.setProfileAvatar.avatar ?? "";
}

async function profilePictureRequest(url: string, init: RequestInit): Promise<string> {
  const sentProfile = getExpectedProfile();
  const response = await fetch(url, {
    ...init,
    credentials: "same-origin",
    headers: { "X-Beamfall-Csrf": "1", ...profileHeaders() },
  });
  const body = (await response.json().catch(() => null)) as {
    pictureURL?: string;
    error?: string;
  } | null;
  if (!response.ok) {
    noteProfileRefusal(sentProfile, response.status, body);
    throw new Error(body?.error || `profile picture request failed (${response.status})`);
  }
  return body?.pictureURL ?? "";
}

/**
 * uploadProfilePicture — upload a JPEG or PNG as a Profile's picture
 * (CORE-1240). The server crops, resizes and re-encodes it, and returns the
 * new versioned picture URL. A Profile may set its own; an Admin any.
 */
export function uploadProfilePicture(
  profileID: string,
  file: Blob,
  signal?: AbortSignal,
): Promise<string> {
  const form = new FormData();
  form.append("profileID", profileID);
  form.append("file", file, "picture.png");
  return profilePictureRequest("/api/profiles/picture", { method: "POST", body: form, signal });
}

/** removeProfilePicture — clear a Profile's picture (CORE-1240). */
export async function removeProfilePicture(profileID: string, signal?: AbortSignal): Promise<void> {
  await profilePictureRequest(`/api/profiles/picture/${encodeURIComponent(profileID)}`, {
    method: "DELETE",
    signal,
  });
}

const SET_PROFILE_LIBRARIES_MUTATION =
  "mutation SetProfileLibraries($profileID: String!, $libraryIDs: [String!]!) { setProfileLibraries(profileID: $profileID, libraryIDs: $libraryIDs) { id libraryIDs } }";

/** SetProfileLibraries — replace the Libraries granted to a Profile. */
export async function setProfileLibraries(
  profileID: string,
  libraryIDs: string[],

  signal?: AbortSignal,
): Promise<{ id: string; libraryIDs: string[] }> {
  const data = await graphql<{
    setProfileLibraries: { id: string; libraryIDs: string[] };
  }>(SET_PROFILE_LIBRARIES_MUTATION, { profileID, libraryIDs }, signal);
  return data.setProfileLibraries;
}

// --- Managed-Profile policy (ADR-0087 — Admin-Session-gated) --------------

const SET_PROFILE_STREAM_CAP_MUTATION =
  "mutation UpdateProfile($profileID: String!, $maxConcurrentStreams: Int) { updateProfile(profileID: $profileID, maxConcurrentStreams: $maxConcurrentStreams) { id maxConcurrentStreams } }";

/**
 * setProfileStreamCap — set or CLEAR a Profile's max concurrent streams
 * (ADR-0087 §30). The store distinguishes an absent variable (no-op) from `0`
 * (clears the cap), so `max <= 0` (a cleared/empty input) sends `0` explicitly
 * to clear it — never omit the variable. The `maxConcurrentStreams` value rides
 * the variables JSON alongside `profileID` (the server reads it from raw
 * variables, matching the graph_test.go contract case). Admin-gated.
 */
export async function setProfileStreamCap(
  profileID: string,
  max: number,

  signal?: AbortSignal,
): Promise<{ id: string; maxConcurrentStreams: number | null }> {
  const data = await graphql<{
    updateProfile: { id: string; maxConcurrentStreams: number | null };
  }>(
    SET_PROFILE_STREAM_CAP_MUTATION,
    {
      profileID,
      maxConcurrentStreams: max > 0 ? Math.floor(max) : 0,
    },
    signal,
  );
  return data.updateProfile;
}

const SET_PROFILE_REMOTE_BITRATE_CAP_MUTATION =
  "mutation UpdateProfile($profileID: String!, $remoteMaxBitrate: Int) { updateProfile(profileID: $profileID, remoteMaxBitrate: $remoteMaxBitrate) { id remoteMaxBitrate } }";

/**
 * setProfileRemoteBitrateCap — set or CLEAR a Profile's remote streaming cap in
 * bits per second (CORE-1717). Playback outside the LAN runs under the lower of
 * this, the server-wide cap and the client's own ceiling. A non-positive value
 * sends `0` explicitly, which clears the cap. Admin-gated.
 */
export async function setProfileRemoteBitrateCap(
  profileID: string,
  bitsPerSecond: number,
  signal?: AbortSignal,
): Promise<{ id: string; remoteMaxBitrate: number }> {
  const data = await graphql<{
    updateProfile: { id: string; remoteMaxBitrate: number };
  }>(
    SET_PROFILE_REMOTE_BITRATE_CAP_MUTATION,
    {
      profileID,
      remoteMaxBitrate: bitsPerSecond > 0 ? Math.round(bitsPerSecond) : 0,
    },
    signal,
  );
  return data.updateProfile;
}

const ACCESS_GRANTS_QUERY =
  "query AccessGrantsForProfile($profileID: String!) { accessgrantsforprofile(profileID: $profileID) { profileID mediaID requestID actorProfileID createdAt updatedAt } }";

/**
 * accessGrantsForProfile — list active per-title access grants for a managed
 * Profile (ACCESS-3, ADR-0113 §2.3). An adult may query any profile; a managed
 * Profile may query its own.
 */
export async function accessGrantsForProfile(
  profileID: string,
  signal?: AbortSignal,
): Promise<import("./types").AccessGrantInfo[]> {
  const data = await graphql<{
    accessgrantsforprofile: import("./types").AccessGrantInfo[];
  }>(ACCESS_GRANTS_QUERY, { profileID }, signal);
  return data.accessgrantsforprofile ?? [];
}

const REVOKE_ACCESS_GRANT_MUTATION =
  "mutation RevokeAccessGrant($profileID: String!, $mediaID: String!) { revokeaccessgrant(profileID: $profileID, mediaID: $mediaID) { profileID mediaID } }";

/**
 * revokeAccessGrant — revoke the active AccessGrant for a (profileID, mediaID)
 * pair (ACCESS-3, ADR-0113 §2.3). Adult-only. Idempotent.
 */
export async function revokeAccessGrant(
  profileID: string,
  mediaID: string,

  signal?: AbortSignal,
): Promise<{ profileID: string; mediaID: string }> {
  const data = await graphql<{
    revokeaccessgrant: { profileID: string; mediaID: string };
  }>(REVOKE_ACCESS_GRANT_MUTATION, { profileID, mediaID }, signal);
  return data.revokeaccessgrant;
}

const SET_EXTENSION_PREAUTH_MUTATION =
  "mutation SetExtensionPreauthorization($profileID: String!, $enabled: Boolean) { setExtensionPreauthorization(profileID: $profileID, enabled: $enabled) { profileID enabled } }";

/**
 * setExtensionPreauthorization — toggle a managed Profile's extension-request
 * pre-authorization (ADR-0039 §2.4 / ADR-0087 §31). Managed-Profile only — the
 * server rejects an adult Profile. Admin-gated.
 */
export async function setExtensionPreauthorization(
  profileID: string,
  enabled: boolean,

  signal?: AbortSignal,
): Promise<{ profileID: string; enabled: boolean }> {
  const data = await graphql<{
    setExtensionPreauthorization: { profileID: string; enabled: boolean };
  }>(SET_EXTENSION_PREAUTH_MUTATION, { profileID, enabled }, signal);
  return data.setExtensionPreauthorization;
}

// --- Retention rules (ADR-0051, RET-2) ---

const RETENTION_RULES_QUERY =
  "query { retentionRules { id name smartCollectionID sourceExpr targetLibraryID graceDays revealedAtAuthoring enabled createdAt updatedAt } }";

const CREATE_RETENTION_RULE_MUTATION =
  "mutation CreateRetentionRule($name: String!, $sourceExpr: String!, $targetLibraryID: String!, $graceDays: Int, $revealedAtAuthoring: Boolean, $enabled: Boolean) { createRetentionRule(name: $name, sourceExpr: $sourceExpr, targetLibraryID: $targetLibraryID, graceDays: $graceDays, revealedAtAuthoring: $revealedAtAuthoring, enabled: $enabled) { id name smartCollectionID sourceExpr targetLibraryID graceDays revealedAtAuthoring enabled createdAt } }";

const UPDATE_RETENTION_RULE_MUTATION =
  "mutation UpdateRetentionRule($id: String!, $name: String, $sourceExpr: String, $targetLibraryID: String, $graceDays: Int, $revealedAtAuthoring: Boolean, $enabled: Boolean) { updateRetentionRule(id: $id, name: $name, sourceExpr: $sourceExpr, targetLibraryID: $targetLibraryID, graceDays: $graceDays, revealedAtAuthoring: $revealedAtAuthoring, enabled: $enabled) { id name smartCollectionID sourceExpr targetLibraryID graceDays revealedAtAuthoring enabled updatedAt } }";

const DELETE_RETENTION_RULE_MUTATION =
  "mutation DeleteRetentionRule($id: String!) { deleteRetentionRule(id: $id) { id name } }";

const SET_RETENTION_CANDIDATE_HOLD_MUTATION =
  "mutation SetRetentionCandidateHold($ruleID: String!, $mediaID: String!, $hold: Boolean!) { setRetentionCandidateHold(ruleID: $ruleID, mediaID: $mediaID, hold: $hold) { ruleID mediaID hold } }";

export async function fetchRetentionRules(signal?: AbortSignal): Promise<RetentionRuleInfo[]> {
  const data = await graphql<{ retentionRules: RetentionRuleInfo[] }>(
    RETENTION_RULES_QUERY,
    {},
    signal,
  );
  return data.retentionRules;
}

export interface RetentionRuleDraft {
  name: string;
  sourceExpr: string;
  targetLibraryID: string;
  graceDays?: number;
  revealedAtAuthoring?: boolean;
  enabled?: boolean;
}

export async function createRetentionRule(
  draft: RetentionRuleDraft,
  signal?: AbortSignal,
): Promise<RetentionRuleInfo> {
  const data = await graphql<{ createRetentionRule: RetentionRuleInfo }>(
    CREATE_RETENTION_RULE_MUTATION,
    draft as unknown as Record<string, unknown>,

    signal,
  );
  return data.createRetentionRule;
}

export interface RetentionRulePatch {
  id: string;
  name?: string;
  sourceExpr?: string;
  targetLibraryID?: string;
  graceDays?: number;
  revealedAtAuthoring?: boolean;
  enabled?: boolean;
}

export async function updateRetentionRule(
  patch: RetentionRulePatch,
  signal?: AbortSignal,
): Promise<RetentionRuleInfo> {
  const data = await graphql<{ updateRetentionRule: RetentionRuleInfo }>(
    UPDATE_RETENTION_RULE_MUTATION,
    patch as unknown as Record<string, unknown>,

    signal,
  );
  return data.updateRetentionRule;
}

export async function deleteRetentionRule(
  id: string,
  signal?: AbortSignal,
): Promise<RetentionRuleInfo> {
  const data = await graphql<{ deleteRetentionRule: RetentionRuleInfo }>(
    DELETE_RETENTION_RULE_MUTATION,
    { id },

    signal,
  );
  return data.deleteRetentionRule;
}

export async function setRetentionCandidateHold(
  ruleID: string,
  mediaID: string,
  hold: boolean,

  signal?: AbortSignal,
): Promise<RetentionCandidateHoldResult> {
  const data = await graphql<{
    setRetentionCandidateHold: RetentionCandidateHoldResult;
  }>(SET_RETENTION_CANDIDATE_HOLD_MUTATION, { ruleID, mediaID, hold }, signal);
  return data.setRetentionCandidateHold;
}

// --- Webhooks (CORE-1697; ADR-0040 §2.5 Webhook Emitter) -------------------

const WEBHOOK_ENDPOINT_FIELDS =
  "id name format url eventKinds disabled allowPrivateNetwork secretSet from to username problem";

const WEBHOOKS_QUERY = `query Webhooks { webhooks { ${WEBHOOK_ENDPOINT_FIELDS} } }`;

const WEBHOOK_DELIVERIES_QUERY =
  "query WebhookDeliveries { webhookDeliveries { endpointID eventKind outcome statusClass attempts durationMs at test } }";

const WEBHOOK_SETTINGS_QUERY =
  "query WebhookSettings { webhookSettings { publicBaseURL formats eventKinds } }";

const SAVE_WEBHOOK_MUTATION = `mutation SaveWebhook($id: String, $name: String, $format: String, $url: String, $eventKinds: [String!], $disabled: Boolean, $allowPrivateNetwork: Boolean, $secret: String, $from: String, $to: [String!], $username: String) { saveWebhook(id: $id, name: $name, format: $format, url: $url, eventKinds: $eventKinds, disabled: $disabled, allowPrivateNetwork: $allowPrivateNetwork, secret: $secret, from: $from, to: $to, username: $username) { ${WEBHOOK_ENDPOINT_FIELDS} } }`;

const DELETE_WEBHOOK_MUTATION = "mutation DeleteWebhook($id: String!) { deleteWebhook(id: $id) }";

const TEST_WEBHOOK_MUTATION =
  "mutation TestWebhook($id: String!) { testWebhook(id: $id) { ok statusClass diagnostic durationMs } }";

const SET_WEBHOOK_SETTINGS_MUTATION =
  "mutation SetWebhookSettings($publicBaseURL: String) { setWebhookSettings(publicBaseURL: $publicBaseURL) { publicBaseURL formats eventKinds } }";

/** Webhooks — the configured notification endpoints, URLs redacted. */
export async function fetchWebhooks(signal?: AbortSignal): Promise<WebhookEndpointInfo[]> {
  const data = await graphql<{ webhooks: WebhookEndpointInfo[] }>(WEBHOOKS_QUERY, {}, signal);
  return data.webhooks;
}

/** WebhookDeliveries — the recent delivery log, newest first. */
export async function fetchWebhookDeliveries(signal?: AbortSignal): Promise<WebhookDeliveryInfo[]> {
  const data = await graphql<{ webhookDeliveries: WebhookDeliveryInfo[] }>(
    WEBHOOK_DELIVERIES_QUERY,
    {},
    signal,
  );
  return data.webhookDeliveries;
}

/** WebhookSettings — shared options plus the formats and event kinds on offer. */
export async function fetchWebhookSettings(signal?: AbortSignal): Promise<WebhookSettingsInfo> {
  const data = await graphql<{ webhookSettings: WebhookSettingsInfo }>(
    WEBHOOK_SETTINGS_QUERY,
    {},
    signal,
  );
  return data.webhookSettings;
}

/**
 * One endpoint to create (no id) or replace. An omitted url keeps the saved
 * one; an omitted secret keeps the saved secret and an empty one clears it.
 */
export interface WebhookDraft {
  id?: string;
  name: string;
  format: string;
  url?: string;
  eventKinds: string[];
  disabled?: boolean;
  allowPrivateNetwork?: boolean;
  secret?: string;
  from?: string;
  to?: string[];
  username?: string;
}

export async function saveWebhook(
  draft: WebhookDraft,
  signal?: AbortSignal,
): Promise<WebhookEndpointInfo> {
  const data = await graphql<{ saveWebhook: WebhookEndpointInfo }>(
    SAVE_WEBHOOK_MUTATION,
    draft as unknown as Record<string, unknown>,
    signal,
  );
  return data.saveWebhook;
}

export async function deleteWebhook(id: string, signal?: AbortSignal): Promise<boolean> {
  const data = await graphql<{ deleteWebhook: boolean }>(DELETE_WEBHOOK_MUTATION, { id }, signal);
  return data.deleteWebhook;
}

/** Sends one synthetic notification; a failed delivery is a result, not an error. */
export async function testWebhook(
  id: string,
  signal?: AbortSignal,
): Promise<WebhookTestResultInfo> {
  const data = await graphql<{ testWebhook: WebhookTestResultInfo }>(
    TEST_WEBHOOK_MUTATION,
    { id },
    signal,
  );
  return data.testWebhook;
}

export async function setWebhookSettings(
  publicBaseURL: string,
  signal?: AbortSignal,
): Promise<WebhookSettingsInfo> {
  const data = await graphql<{ setWebhookSettings: WebhookSettingsInfo }>(
    SET_WEBHOOK_SETTINGS_MUTATION,
    { publicBaseURL },
    signal,
  );
  return data.setWebhookSettings;
}

// --- Server logs (CORE-1716) ------------------------------------------------

const SERVER_LOGS_QUERY =
  "query ServerLogs($limit: Int) { serverLogs(limit: $limit) { available capacity lines } }";

/** ServerLogs — the most recent redacted server log lines, oldest first. */
export async function fetchServerLogs(
  limit?: number,
  signal?: AbortSignal,
): Promise<ServerLogsInfo> {
  const data = await graphql<{ serverLogs: ServerLogsInfo }>(
    SERVER_LOGS_QUERY,
    limit === undefined ? {} : { limit },
    signal,
  );
  return data.serverLogs;
}

const REQUEST_ACCESS_MUTATION =
  "mutation RequestAccess($mediaID: String!) { requestaccess(mediaID: $mediaID) { id profileID mediaID status verdict createdAt ttlExpiresAt responder } }";

/**
 * requestAccess — a managed Profile asks an adult for one locked item
 * (ADR-0113 §2.2). Deduplicated server-side: one pending request per
 * (Profile, Media).
 */
export async function requestAccess(
  mediaID: string,
  signal?: AbortSignal,
): Promise<import("./types").AccessRequestInfo> {
  const data = await graphql<{ requestaccess: import("./types").AccessRequestInfo }>(
    REQUEST_ACCESS_MUTATION,
    { mediaID },
    signal,
  );
  return data.requestaccess;
}

const PENDING_ACCESS_REQUESTS_QUERY =
  "query PendingAccessRequests { pendingaccessrequests { id profileID mediaID status verdict createdAt ttlExpiresAt responder } }";

/**
 * pendingAccessRequests — an adult sees every pending request (the approval
 * inbox); a managed Profile sees its own (the "waiting" state). ADR-0113 §2.2.
 */
export async function pendingAccessRequests(
  signal?: AbortSignal,
): Promise<import("./types").AccessRequestInfo[]> {
  const data = await graphql<{
    pendingaccessrequests: import("./types").AccessRequestInfo[];
  }>(PENDING_ACCESS_REQUESTS_QUERY, {}, signal);
  return data.pendingaccessrequests ?? [];
}

const RESOLVE_ACCESS_REQUEST_MUTATION =
  "mutation ResolveAccessRequest($id: String!, $verdict: String) { resolveaccessrequest(id: $id, verdict: $verdict) { id profileID mediaID status verdict createdAt ttlExpiresAt responder } }";

/**
 * resolveAccessRequest — an adult grants or denies a pending request
 * (ADR-0113 §2.3). First adult to respond wins.
 */
export async function resolveAccessRequest(
  id: string,
  verdict: "granted" | "denied" | "suppressed",
  signal?: AbortSignal,
): Promise<import("./types").AccessRequestInfo> {
  const data = await graphql<{ resolveaccessrequest: import("./types").AccessRequestInfo }>(
    RESOLVE_ACCESS_REQUEST_MUTATION,
    { id, verdict },
    signal,
  );
  return data.resolveaccessrequest;
}

const EXTENSION_FIELDS =
  "id profileID triggerSource status grantMinutes createdAt expiresAt responder";

const REQUEST_EXTENSION_MUTATION = `mutation RequestExtension($remainingMinutes: Int, $triggerSource: String) { requestExtension(remainingMinutes: $remainingMinutes, triggerSource: $triggerSource) { ${EXTENSION_FIELDS} } }`;

/**
 * requestExtension — a managed Profile asks every adult for more time when a
 * limit ends (ADR-0039 §2.1). The Profile comes from the session.
 */
export async function requestExtension(
  input: { remainingMinutes?: number; triggerSource?: "schedule" | "cap" | "budget" } = {},
  signal?: AbortSignal,
): Promise<import("./types").ExtensionRequestInfo> {
  const data = await graphql<{ requestExtension: import("./types").ExtensionRequestInfo }>(
    REQUEST_EXTENSION_MUTATION,
    input,
    signal,
  );
  return data.requestExtension;
}

const RESPOND_EXTENSION_MUTATION = `mutation RespondExtension($id: String!, $approve: Boolean, $grant: String) { respondExtension(id: $id, approve: $approve, grant: $grant) { ${EXTENSION_FIELDS} } }`;

/**
 * respondExtension — an adult approves (with a grant option) or denies a
 * pending extension request; the first responder wins (ADR-0039 §2.3). `id` is
 * the notification ref, which carries the approval nonce.
 */
export async function respondExtension(
  id: string,
  approve: boolean,
  grant?: import("./types").ExtensionGrantOption,
  signal?: AbortSignal,
): Promise<import("./types").ExtensionRequestInfo> {
  const data = await graphql<{ respondExtension: import("./types").ExtensionRequestInfo }>(
    RESPOND_EXTENSION_MUTATION,
    { id, approve, ...(grant ? { grant } : {}) },
    signal,
  );
  return data.respondExtension;
}

const EXTENSION_REQUEST_QUERY = `query ExtensionRequest($id: String!) { extensionRequest(id: $id) { ${EXTENSION_FIELDS} } }`;

/** extensionRequest — read one request, so the requester sees its outcome. */
export async function extensionRequest(
  id: string,
  signal?: AbortSignal,
): Promise<import("./types").ExtensionRequestInfo> {
  const data = await graphql<{ extensionRequest: import("./types").ExtensionRequestInfo }>(
    EXTENSION_REQUEST_QUERY,
    { id },
    signal,
  );
  return data.extensionRequest;
}

// --- Dynamic plugin registries & addon catalog ------------------------------

const PLUGIN_REGISTRY_CONFIG_FIELDS =
  "offlineMode historyCount pendingRestart registries { id name baseURL catalogURL revocationsURL publicKeys { kid publicKey } authorKeys { kid publicKey } checksVersion allowThirdParty allowUnsigned allowLocal official enabled }";

const PLUGIN_CATALOG_FIELDS =
  "stale offlineMode entries { registryID pluginID version sdkFloor sdkCeiling deliveryRef artifactSHA256 license official installed installedVersion updateAvailable staged stale }";

const PLUGIN_INSTALL_RESULT_FIELDS =
  "pluginID version artifactSHA256 origin provenance trustState pendingRestart historyCount";

const PLUGIN_REGISTRIES_QUERY = `query PluginRegistries { pluginRegistries { ${PLUGIN_REGISTRY_CONFIG_FIELDS} } }`;

export async function fetchPluginRegistries(
  signal?: AbortSignal,
): Promise<PluginRegistryConfigInfo> {
  const data = await graphql<{ pluginRegistries: PluginRegistryConfigInfo }>(
    PLUGIN_REGISTRIES_QUERY,
    {},
    signal,
  );
  return data.pluginRegistries;
}

const FETCH_PLUGIN_REGISTRY_KEYS_QUERY =
  "query FetchPluginRegistryKeys($url: String!) { fetchPluginRegistryKeys(url: $url) { kid publicKey } }";

const FETCH_PLUGIN_REGISTRY_KEYS_LOCAL_QUERY =
  "query FetchPluginRegistryKeys($url: String!, $allowLocal: Boolean) { fetchPluginRegistryKeys(url: $url, allowLocal: $allowLocal) { kid publicKey } }";

/** FetchPluginRegistryKeys — discover signing public keys from a registry URL (TOFU). */
export async function fetchPluginRegistryKeys(
  url: string,
  signal?: AbortSignal,
  allowLocal?: boolean,
): Promise<PluginRegistryKeyInfo[]> {
  const data = await graphql<{ fetchPluginRegistryKeys: PluginRegistryKeyInfo[] | null }>(
    allowLocal ? FETCH_PLUGIN_REGISTRY_KEYS_LOCAL_QUERY : FETCH_PLUGIN_REGISTRY_KEYS_QUERY,
    allowLocal ? { url, allowLocal: true } : { url },
    signal,
  );
  return data.fetchPluginRegistryKeys ?? [];
}

const PLUGIN_CATALOG_QUERY = `query PluginCatalog($registryID: String, $refresh: Boolean) { pluginCatalog(registryID: $registryID, refresh: $refresh) { ${PLUGIN_CATALOG_FIELDS} } }`;

export async function fetchPluginCatalog(
  options: { registryID?: string; refresh?: boolean } = {},
  signal?: AbortSignal,
): Promise<PluginCatalogResultInfo> {
  const data = await graphql<{ pluginCatalog: PluginCatalogResultInfo }>(
    PLUGIN_CATALOG_QUERY,
    {
      ...(options.registryID ? { registryID: options.registryID } : {}),
      ...(options.refresh !== undefined ? { refresh: options.refresh } : {}),
    },
    signal,
  );
  return data.pluginCatalog;
}

const SET_PLUGIN_REGISTRIES_MUTATION = `mutation SetPluginRegistries($offlineMode: Boolean, $registries: [JSON!]) { setPluginRegistries(offlineMode: $offlineMode, registries: $registries) { ${PLUGIN_REGISTRY_CONFIG_FIELDS} } }`;

export async function setPluginRegistries(
  input: { offlineMode?: boolean; registries?: PluginRegistrySourceInput[] },
  signal?: AbortSignal,
): Promise<PluginRegistryConfigInfo> {
  const data = await graphql<{ setPluginRegistries: PluginRegistryConfigInfo }>(
    SET_PLUGIN_REGISTRIES_MUTATION,
    input,
    signal,
  );
  return data.setPluginRegistries;
}

const INSTALL_PLUGIN_FROM_CATALOG_MUTATION = `mutation InstallPluginFromCatalog($pluginID: String!, $registryID: String, $version: String, $confirm: Boolean) { installPluginFromCatalog(pluginID: $pluginID, registryID: $registryID, version: $version, confirm: $confirm) { ${PLUGIN_INSTALL_RESULT_FIELDS} } }`;

export async function installPluginFromCatalog(
  pluginID: string,
  options: { registryID?: string; version?: string; confirm?: boolean } = {},
  signal?: AbortSignal,
): Promise<PluginInstallResultInfo> {
  const data = await graphql<{ installPluginFromCatalog: PluginInstallResultInfo }>(
    INSTALL_PLUGIN_FROM_CATALOG_MUTATION,
    {
      pluginID,
      ...(options.registryID ? { registryID: options.registryID } : {}),
      ...(options.version ? { version: options.version } : {}),
      ...(options.confirm !== undefined ? { confirm: options.confirm } : {}),
    },
    signal,
  );
  return data.installPluginFromCatalog;
}

const SIDELOAD_PLUGIN_MUTATION = `mutation SideloadPlugin($artifact: String!, $confirm: Boolean!, $envelope: String) { sideloadPlugin(artifact: $artifact, confirm: $confirm, envelope: $envelope) { ${PLUGIN_INSTALL_RESULT_FIELDS} } }`;

export async function sideloadPlugin(
  artifact: string,
  confirm: boolean,
  envelope?: string,
  signal?: AbortSignal,
): Promise<PluginInstallResultInfo> {
  const data = await graphql<{ sideloadPlugin: PluginInstallResultInfo }>(
    SIDELOAD_PLUGIN_MUTATION,
    {
      artifact,
      confirm,
      ...(envelope ? { envelope } : {}),
    },
    signal,
  );
  return data.sideloadPlugin;
}

const REMOVE_INSTALLED_PLUGIN_MUTATION = `mutation RemoveInstalledPlugin($pluginID: String!, $confirm: Boolean!) { removeInstalledPlugin(pluginID: $pluginID, confirm: $confirm) { ${PLUGIN_INSTALL_RESULT_FIELDS} } }`;

export async function removeInstalledPlugin(
  pluginID: string,
  confirm = true,
  signal?: AbortSignal,
): Promise<PluginInstallResultInfo> {
  const data = await graphql<{ removeInstalledPlugin: PluginInstallResultInfo }>(
    REMOVE_INSTALLED_PLUGIN_MUTATION,
    { pluginID, confirm },
    signal,
  );
  return data.removeInstalledPlugin;
}

const ROLLBACK_PLUGIN_MUTATION = `mutation RollbackPlugin($confirm: Boolean!) { rollbackPlugin(confirm: $confirm) { ${PLUGIN_INSTALL_RESULT_FIELDS} } }`;

export async function rollbackPlugin(
  confirm = true,
  signal?: AbortSignal,
): Promise<PluginInstallResultInfo> {
  const data = await graphql<{ rollbackPlugin: PluginInstallResultInfo }>(
    ROLLBACK_PLUGIN_MUTATION,
    { confirm },
    signal,
  );
  return data.rollbackPlugin;
}

const PLUGIN_HOT_RELOAD_RESULT_FIELDS = "applied loaded unloaded reloaded pendingRestart";

const APPLY_STAGED_PLUGINS_MUTATION = `mutation ApplyStagedPlugins { applyStagedPlugins { ${PLUGIN_HOT_RELOAD_RESULT_FIELDS} } }`;

export async function applyStagedPlugins(signal?: AbortSignal): Promise<PluginHotReloadResultInfo> {
  const data = await graphql<{ applyStagedPlugins: PluginHotReloadResultInfo }>(
    APPLY_STAGED_PLUGINS_MUTATION,
    {},
    signal,
  );
  return data.applyStagedPlugins;
}

const PLUGIN_DIAGNOSTICS_FIELDS =
  "pluginID runtime version loadedAt capabilities callCount errorCount lastError lastCallAt avgLatencyMS p95LatencyMS lastLatencyMS outboundCalls stateOps extensionCalls catalogOps playbackOps recentLogs { timestamp level message }";

const PLUGIN_DIAGNOSTICS_QUERY = `query PluginDiagnostics($pluginID: String) { pluginDiagnostics(pluginID: $pluginID) { ${PLUGIN_DIAGNOSTICS_FIELDS} } }`;

export async function pluginDiagnostics(
  pluginID?: string,
  signal?: AbortSignal,
): Promise<PluginDiagnosticsInfo[]> {
  const trimmed = pluginID?.trim();
  const data = await graphql<{ pluginDiagnostics: PluginDiagnosticsInfo[] | null }>(
    PLUGIN_DIAGNOSTICS_QUERY,
    trimmed ? { pluginID: trimmed } : {},
    signal,
  );
  return data.pluginDiagnostics ?? [];
}
