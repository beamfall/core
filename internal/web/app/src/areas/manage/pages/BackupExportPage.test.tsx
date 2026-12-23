// feature:backup-restore-export
import "@testing-library/jest-dom/vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setAdminEpochSignal } from "@/areas/console/adminEpoch";
import { ApiError } from "@/lib/api";
import {
  acknowledgeBackupBanner,
  cancelStagedRestore,
  fetchBackupHistory,
  fetchBackupKeyStatus,
  fetchBackupStatus,
  fetchMetadataExport,
  fetchStagedRestore,
  inspectBackup,
  setBackupUpgradeGate,
  stageRestore,
  verifyBackup,
  verifyBackupNow,
} from "@/lib/graphql";
import type {
  BackupContentsInfo,
  BackupHistoryEntry,
  BackupStatusInfo,
  MetadataExportInfo,
  StagedRestoreInfo,
} from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { BackupExportPage } from "./BackupExportPage";

// Observation seam for the unmount boundary: every useState setter in the tree
// is wrapped (behavior-preserving, stable identity via useRef) so the unmount
// test can count state writes and prove none land after the tree is gone.
const setterLog = vi.hoisted(() => ({ writes: 0 }));

// jsdom has no ResizeObserver; the Radix Switch (the update-gate toggle) needs one.
class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver ??= ResizeObserverStub as unknown as typeof ResizeObserver;

vi.mock("react", async (importOriginal) => {
  const actual = await importOriginal<typeof import("react")>();
  const useState = ((initial?: unknown) => {
    const [state, setState] = actual.useState(initial);
    const wrapped = actual.useRef<typeof setState | null>(null);
    if (wrapped.current === null) {
      wrapped.current = ((value: unknown) => {
        setterLog.writes += 1;
        (setState as (v: unknown) => void)(value);
      }) as typeof setState;
    }
    return [state, wrapped.current];
  }) as typeof actual.useState;
  return { ...actual, useState };
});

vi.mock("@/lib/graphql", () => ({
  runBackup: vi.fn(),
  fetchBackupHistory: vi.fn(),
  verifyBackup: vi.fn(),
  fetchMetadataExport: vi.fn(),
  fetchStagedRestore: vi.fn(),
  inspectBackup: vi.fn(),
  stageRestore: vi.fn(),
  cancelStagedRestore: vi.fn(),
  // BackupKeySection (CORE-2032) reads the pending-key status on mount.
  fetchBackupKeyStatus: vi.fn(),
  revealBackupKey: vi.fn(),
  acknowledgeBackupKey: vi.fn(),
  fetchAdminSession: vi.fn(),
  // BackupOpsSection (CORE-0778) reads the backup status on mount.
  fetchBackupStatus: vi.fn(),
  acknowledgeBackupBanner: vi.fn(),
  setBackupUpgradeGate: vi.fn(),
  verifyBackupNow: vi.fn(),
  // PathPickerField (used by the destination field) pulls these from the module.
  fetchPathPicker: vi.fn(),
  addPathPickerRoot: vi.fn(),
}));

const mockHistory = vi.mocked(fetchBackupHistory);
const mockVerify = vi.mocked(verifyBackup);
const mockExport = vi.mocked(fetchMetadataExport);
const mockStaged = vi.mocked(fetchStagedRestore);
const mockInspect = vi.mocked(inspectBackup);
const mockStage = vi.mocked(stageRestore);
const mockCancel = vi.mocked(cancelStagedRestore);
const mockKeyStatus = vi.mocked(fetchBackupKeyStatus);
const mockBackupStatus = vi.mocked(fetchBackupStatus);
const mockAckBanner = vi.mocked(acknowledgeBackupBanner);
const mockSetGate = vi.mocked(setBackupUpgradeGate);
const mockDrill = vi.mocked(verifyBackupNow);

// The server's backup status with no run on record: the soft gate, no banners.
const QUIET_STATUS: BackupStatusInfo = {
  backupFailedBanner: false,
  integrityFailedBanner: false,
  lastSuccess: null,
  lastFailure: null,
  lastIntegrityFailure: null,
  upgradeGate: "soft",
  lastDrill: null,
};

// Seeded failure fixtures (ADR-0192 §6): a scheduled run that hit a full
// destination and a Backup Set that failed its integrity check.
const FAILED_STATUS: BackupStatusInfo = {
  ...QUIET_STATUS,
  backupFailedBanner: true,
  integrityFailedBanner: true,
  lastSuccess: { at: "2026-07-01T02:30:00Z", failureClass: "", set: "beamfall-0e11" },
  lastFailure: { at: "2026-07-03T02:41:00Z", failureClass: "destination-full", set: "" },
  lastIntegrityFailure: { at: "2026-07-02T02:12:00Z", failureClass: "integrity", set: "" },
};

const NOTHING_STAGED: StagedRestoreInfo = {
  staged: false,
  stagedAt: "",
  envelope: "",
  replaceIdentity: false,
  contents: null,
  lastResult: null,
};

beforeEach(() => {
  mockStaged.mockResolvedValue(NOTHING_STAGED);
  mockKeyStatus.mockResolvedValue({ pending: false, expiresAt: "", daysLeft: 0 });
  mockBackupStatus.mockResolvedValue(QUIET_STATUS);
});

afterEach(() => {
  setAdminEpochSignal();
  vi.clearAllMocks();
});

// A history read parked until the test settles it, capturing the AbortSignal
// the page composed for the transport.
function pendingHistory() {
  let resolve!: (entries: BackupHistoryEntry[]) => void;
  const signals: (AbortSignal | undefined)[] = [];
  mockHistory.mockImplementation((_dest, signal) => {
    signals.push(signal);
    return new Promise((r) => {
      resolve = r;
    });
  });
  return { signals, resolve: (entries: BackupHistoryEntry[]) => resolve(entries) };
}

const EXPORT_PAYLOAD: MetadataExportInfo = {
  schema: "v3",
  exportedAt: "2026-08-10T00:00:00Z",
  libraries: [],
  media: [],
  entities: [],
  relations: [],
  mediaLinks: [],
  collections: [],
};

const HISTORY_ROW: BackupHistoryEntry = {
  directory: "/backups/beamfall-1f9a",
  createdAt: "2026-07-03T02:00:00Z",
  sizeBytes: 2_040_109_465,
  valid: true,
};

function renderPage() {
  return render(
    <I18nProvider>
      <BackupExportPage />
    </I18nProvider>,
  );
}

describe("BackupExportPage", () => {
  it("exposes the offline operator-run restore assistant", async () => {
    const { container } = renderPage();

    expect(container.querySelector("#restore")).toBeInTheDocument();
    expect(screen.getByText("Guided restore")).toBeVisible();
    await userEvent.setup().click(screen.getByRole("heading", { name: "Restore offline instead" }));
    expect(screen.getByText(/beamfall restore --manifest/)).toBeVisible();
    expect(screen.getByText(/won't run while Beamfall is running/)).toBeVisible();
    expect(screen.getByText(/never overwrites a live database: a staged restore/)).toBeVisible();
  });

  it("links the restore guide by absolute URL so it works from any route (CORE-2013)", () => {
    renderPage();

    const guide = screen.getByRole("link", { name: "restore guide" });
    const href = guide.getAttribute("href") ?? "";
    expect(new URL(href).protocol).toBe("https:");
    expect(href).toBe("https://github.com/beamfall/core/blob/main/docs/operations/restore.md");
  });

  it("loads history for a destination and renders per-set verify state", async () => {
    const user = userEvent.setup();
    mockHistory.mockResolvedValue([
      {
        directory: "/backups/beamfall-1f9a",
        createdAt: "2026-07-03T02:00:00Z",
        sizeBytes: 2_040_109_465,
        valid: true,
        keyFingerprint: "kA1b2C3d4E5f6G7h",
        keyState: "current",
      },
      {
        directory: "/backups/beamfall-7e40",
        createdAt: "2026-06-30T02:00:00Z",
        sizeBytes: 1_932_735_283,
        valid: false,
        error: "content hash mismatch",
        keyFingerprint: "zZ9y8X7w6V5u4T3s",
        keyState: "archived",
      },
    ]);

    renderPage();

    await user.type(screen.getByLabelText("Destination"), "/var/lib/beamfall/backups");
    await user.click(screen.getByRole("button", { name: "Load history" }));

    await waitFor(() =>
      expect(mockHistory).toHaveBeenCalledWith(
        "/var/lib/beamfall/backups",
        expect.any(AbortSignal),
      ),
    );
    expect(screen.getByText("beamfall-1f9a")).toBeVisible();
    expect(screen.getByText("Verified")).toBeVisible();
    expect(screen.getByText("Failed")).toBeVisible();
    // Size is rendered human-readable.
    expect(screen.getByText("1.9 GB")).toBeVisible();
    // BKUP-14 Key column: the current key, and an earlier key marked archived.
    expect(screen.getByRole("columnheader", { name: "Key" })).toBeVisible();
    expect(screen.getByText("Key kA1b2C3d4E5f6G7h")).toBeVisible();
    expect(screen.getByText("Archived key zZ9y8X7w6V5u4T3s")).toBeVisible();
  });

  // CORE-3522: KeyLabel distinguishes current, archived, unknown keyState,
  // plaintext (valid without fingerprint), and unreadable receipt (invalid without fingerprint).
  it("renders accurate Key column labels for all key states and only shows current label for keyState current (CORE-3522)", async () => {
    const user = userEvent.setup();
    mockHistory.mockResolvedValue([
      {
        directory: "/backups/beamfall-current",
        createdAt: "2026-07-05T02:00:00Z",
        sizeBytes: 1_000_000,
        valid: true,
        keyFingerprint: "kA1b2C3d4E5f6G7h",
        keyState: "current",
      },
      {
        directory: "/backups/beamfall-archived",
        createdAt: "2026-07-04T02:00:00Z",
        sizeBytes: 1_000_000,
        valid: true,
        keyFingerprint: "zZ9y8X7w6V5u4T3s",
        keyState: "archived",
      },
      {
        directory: "/backups/beamfall-unknown-state",
        createdAt: "2026-07-03T02:00:00Z",
        sizeBytes: 1_000_000,
        valid: true,
        keyFingerprint: "mN3o4P5q6R7s8T9u",
        keyState: "",
      },
      {
        directory: "/backups/beamfall-plaintext",
        createdAt: "2026-07-02T02:00:00Z",
        sizeBytes: 1_000_000,
        valid: true,
        keyFingerprint: "",
        keyState: "",
      },
      {
        directory: "/backups/beamfall-unreadable",
        createdAt: "2026-07-01T02:00:00Z",
        sizeBytes: 1_000_000,
        valid: false,
        error: "manifest unreadable",
        keyFingerprint: "",
        keyState: "",
      },
    ]);

    renderPage();

    await user.type(screen.getByLabelText("Destination"), "/backups");
    await user.click(screen.getByRole("button", { name: "Load history" }));
    await screen.findByText("beamfall-current");

    const keyCell = (setName: string) => {
      const row = screen.getByText(setName).closest("tr") as HTMLElement;
      return within(row).getAllByRole("cell")[4];
    };

    expect(keyCell("beamfall-current")).toHaveTextContent(/^Key kA1b2C3d4E5f6G7h$/);
    expect(keyCell("beamfall-archived")).toHaveTextContent(/^Archived key zZ9y8X7w6V5u4T3s$/);
    expect(keyCell("beamfall-unknown-state")).toHaveTextContent(
      /^Key mN3o4P5q6R7s8T9u \(current key unknown\)$/,
    );
    expect(keyCell("beamfall-plaintext")).toHaveTextContent(/^Not encrypted$/);
    expect(keyCell("beamfall-unreadable")).toHaveTextContent(
      /^Key unknown \(receipt unreadable\)$/,
    );
  });

  it("selecting a set shows the manifest path and the Recovery Keys exclusion callout", async () => {
    const user = userEvent.setup();
    mockHistory.mockResolvedValue([
      {
        directory: "/backups/beamfall-1f9a",
        createdAt: "2026-07-03T02:00:00Z",
        sizeBytes: 2_040_109_465,
        valid: true,
      },
    ]);

    renderPage();
    await user.type(screen.getByLabelText("Destination"), "/backups");
    await user.click(screen.getByRole("button", { name: "Load history" }));
    await screen.findByText("beamfall-1f9a");

    // Manifest is empty until a set is selected.
    expect(screen.getByText(/Select a backup set to see its manifest/)).toBeInTheDocument();
    const manifest = () =>
      screen.getByRole("heading", { name: "Manifest detail" }).closest("details");
    expect(manifest()).not.toHaveAttribute("open");

    // Selecting a set opens its manifest.
    await user.click(screen.getByText("beamfall-1f9a"));
    expect(manifest()).toHaveAttribute("open");

    expect(screen.getByText("/backups/beamfall-1f9a/manifest.json")).toBeVisible();
    expect(screen.getByText("Recovery Keys are NOT in this backup")).toBeVisible();
    expect(screen.getByText(/Save your Recovery Keys separately/)).toBeVisible();
  });

  it("per-row Verify re-runs verifyBackup against the set manifest and shows the result", async () => {
    const user = userEvent.setup();
    mockHistory.mockResolvedValue([
      {
        directory: "/backups/beamfall-1f9a",
        createdAt: "2026-07-03T02:00:00Z",
        sizeBytes: 2_040_109_465,
        valid: true,
      },
    ]);
    mockVerify.mockResolvedValue({ ok: true });

    renderPage();
    await user.type(screen.getByLabelText("Destination"), "/backups");
    await user.click(screen.getByRole("button", { name: "Load history" }));
    const row = (await screen.findByText("beamfall-1f9a")).closest("tr")!;

    await user.click(within(row).getByRole("button", { name: "Verify" }));

    await waitFor(() =>
      expect(mockVerify).toHaveBeenCalledWith("/backups/beamfall-1f9a/manifest.json"),
    );
    expect(await screen.findByText(/Integrity check passed/)).toBeVisible();
  });

  it("per-row Verify targets set.bbk for encrypted sets and refreshes backup status on pass and fail", async () => {
    const user = userEvent.setup();
    mockHistory.mockResolvedValue([
      {
        directory: "/backups/beamfall-enc1",
        createdAt: "2026-07-03T02:00:00Z",
        sizeBytes: 2_040_109_465,
        valid: true,
        keyFingerprint: "kA1b2C3d4E5f6G7h",
        keyState: "current",
      },
    ]);
    mockVerify.mockResolvedValueOnce({ ok: true }).mockResolvedValueOnce({
      ok: false,
      error: "backup set envelope failed integrity verification",
    });

    renderPage();
    await user.type(screen.getByLabelText("Destination"), "/backups");
    await user.click(screen.getByRole("button", { name: "Load history" }));
    const row = (await screen.findByText("beamfall-enc1")).closest("tr")!;
    const callsAfterMount = mockBackupStatus.mock.calls.length;

    await user.click(within(row).getByRole("button", { name: "Verify" }));
    await waitFor(() => expect(mockVerify).toHaveBeenCalledWith("/backups/beamfall-enc1/set.bbk"));
    await waitFor(() =>
      expect(mockBackupStatus.mock.calls.length).toBeGreaterThan(callsAfterMount),
    );
    const callsAfterPass = mockBackupStatus.mock.calls.length;

    await user.click(within(row).getByRole("button", { name: "Verify" }));
    expect(await screen.findByText(/Integrity check failed/)).toBeVisible();
    await waitFor(() => expect(mockBackupStatus.mock.calls.length).toBeGreaterThan(callsAfterPass));
  });

  // The three Admin-epoch boundaries (areas/console/adminEpoch): the page's
  // reads run at /console/backups, so an Admin Session expiry, an operator
  // lock, or an unmount must abort the in-flight transport signal AND drop the
  // response's state write — prior-epoch data never lands on screen.
  it("aborts the in-flight history read and drops its write when the Admin Session expires", async () => {
    const user = userEvent.setup();
    const adminEpoch = new AbortController();
    setAdminEpochSignal(adminEpoch.signal);
    const pending = pendingHistory();

    renderPage();
    await user.type(screen.getByLabelText("Destination"), "/backups");
    await user.click(screen.getByRole("button", { name: "Load history" }));
    await waitFor(() => expect(pending.signals).toHaveLength(1));
    expect(pending.signals[0]?.aborted).toBe(false);

    // Admin Session expiry: AdminGate aborts the published epoch signal.
    act(() => adminEpoch.abort());
    expect(pending.signals[0]?.aborted).toBe(true);

    // The response settles after the epoch ended — its write must not land.
    await act(async () => pending.resolve([HISTORY_ROW]));
    expect(screen.queryByText("beamfall-1f9a")).not.toBeInTheDocument();
  });

  it("aborts the in-flight metadata export and drops its write when the operator locks", async () => {
    const user = userEvent.setup();
    const adminEpoch = new AbortController();
    setAdminEpochSignal(adminEpoch.signal);
    let resolveExport!: (data: MetadataExportInfo) => void;
    const signals: (AbortSignal | undefined)[] = [];
    mockExport.mockImplementation((signal) => {
      signals.push(signal);
      return new Promise((r) => {
        resolveExport = r;
      });
    });

    renderPage();
    await user.click(screen.getByRole("heading", { name: "Metadata export" }));
    await user.click(screen.getByRole("button", { name: "Generate export" }));
    await waitFor(() => expect(signals).toHaveLength(1));
    expect(signals[0]?.aborted).toBe(false);

    // Operator lock: AdminGate aborts the published epoch signal.
    act(() => adminEpoch.abort());
    expect(signals[0]?.aborted).toBe(true);

    await act(async () => resolveExport(EXPORT_PAYLOAD));
    expect(screen.queryByText(/Schema/)).not.toBeInTheDocument();
  });

  it("aborts both in-flight reads on unmount so no write reaches the unmounted page", async () => {
    const user = userEvent.setup();
    const pending = pendingHistory();
    let resolveExport!: (data: MetadataExportInfo) => void;
    const exportSignals: (AbortSignal | undefined)[] = [];
    mockExport.mockImplementation((signal) => {
      exportSignals.push(signal);
      return new Promise((r) => {
        resolveExport = r;
      });
    });

    const { unmount } = renderPage();
    await user.type(screen.getByLabelText("Destination"), "/backups");
    await user.click(screen.getByRole("button", { name: "Load history" }));
    await user.click(screen.getByRole("heading", { name: "Metadata export" }));
    await user.click(screen.getByRole("button", { name: "Generate export" }));
    await waitFor(() => expect(pending.signals).toHaveLength(1));
    await waitFor(() => expect(exportSignals).toHaveLength(1));
    expect(pending.signals[0]?.aborted).toBe(false);
    expect(exportSignals[0]?.aborted).toBe(false);

    unmount();
    expect(pending.signals[0]?.aborted).toBe(true);
    expect(exportSignals[0]?.aborted).toBe(true);

    // Settling after unmount must be inert — the wrapped setters record every
    // state write, and zero may fire once the tree is unmounted.
    const writesBeforeSettle = setterLog.writes;
    await act(async () => {
      pending.resolve([HISTORY_ROW]);
      resolveExport(EXPORT_PAYLOAD);
    });
    expect(setterLog.writes - writesBeforeSettle).toBe(0);
  });

  describe("console staged restore (CORE-1720)", () => {
    const CONTENTS: BackupContentsInfo = {
      createdAt: "2026-07-03T02:00:00Z",
      createdBy: "admin",
      reason: "nightly",
      restoreInstructionsVersion: 2,
      supportedRestoreInstructionsVersion: 2,
      databases: [
        {
          name: "catalog",
          database: "catalog",
          schemaVersion: 110,
          supportedSchemaVersion: 110,
          sizeBytes: 4096,
        },
      ],
      operationalFiles: ["config", "secrets"],
      libraryRootCount: 3,
      compatible: true,
      refusal: "",
    };

    async function selectSet(user: ReturnType<typeof userEvent.setup>) {
      mockHistory.mockResolvedValue([HISTORY_ROW]);
      renderPage();
      await user.type(screen.getByLabelText("Destination"), "/backups");
      await user.click(screen.getByRole("button", { name: "Load history" }));
      await user.click(await screen.findByText("beamfall-1f9a"));
    }

    it("asks for a set before offering a restore", async () => {
      renderPage();
      expect(
        await screen.findByText("Select a backup set in the history above to restore it."),
      ).toBeVisible();
      expect(mockStaged).toHaveBeenCalledWith(expect.any(AbortSignal));
    });

    it("inspects the selected set with its key, shows its versions and stages it", async () => {
      const user = userEvent.setup();
      mockInspect.mockResolvedValue(CONTENTS);
      mockStage.mockResolvedValue({
        staged: true,
        stagedAt: "2026-07-04T10:00:00Z",
        envelope: "/backups/beamfall-1f9a/set.bbk",
        replaceIdentity: true,
        contents: CONTENTS,
        lastResult: null,
      });
      await selectSet(user);

      const key = screen.getByLabelText("Backup key");
      expect(key).toHaveAttribute("type", "password");
      await user.type(key, "secret-words");
      await user.click(screen.getByRole("button", { name: "Show contents" }));

      expect(mockInspect).toHaveBeenCalledWith("/backups/beamfall-1f9a/set.bbk", "secret-words");
      expect(await screen.findByText("This server can restore this backup.")).toBeVisible();
      expect(screen.getByText("Version 2, this server reads up to 2")).toBeVisible();
      expect(screen.getByText("config, secrets")).toBeVisible();
      expect(screen.getAllByText("110")).toHaveLength(2);

      await user.click(screen.getByRole("checkbox", { name: /Replace this server's secrets/ }));
      await user.click(screen.getByRole("button", { name: "Stage restore for next start" }));
      expect(mockStage).not.toHaveBeenCalled();
      const dialog = await screen.findByRole("alertdialog");
      await user.click(
        within(dialog).getByRole("button", { name: "Stage restore for next start" }),
      );

      expect(mockStage).toHaveBeenCalledWith(
        "/backups/beamfall-1f9a/set.bbk",
        "secret-words",
        true,
      );
      expect(await screen.findByText("A restore is staged")).toBeVisible();
      expect(screen.getByText(/beamfall-1f9a, staged .*Restart the server/)).toBeVisible();
      expect(screen.getByText(/also replaces this server's secrets/)).toBeVisible();
      // The key is gone once the restore is staged.
      expect(screen.queryByLabelText("Backup key")).not.toBeInTheDocument();
      expect(document.body.textContent).not.toContain("secret-words");
    });

    it("stages nothing when the confirmation is cancelled", async () => {
      const user = userEvent.setup();
      mockInspect.mockResolvedValue(CONTENTS);
      await selectSet(user);
      await user.type(screen.getByLabelText("Backup key"), "secret-words");
      await user.click(screen.getByRole("button", { name: "Show contents" }));
      await user.click(await screen.findByRole("button", { name: "Stage restore for next start" }));
      const dialog = await screen.findByRole("alertdialog");
      await user.click(within(dialog).getByRole("button", { name: "Cancel" }));

      expect(mockStage).not.toHaveBeenCalled();
      expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    });

    it("shows an incompatible set's refusal and offers no stage", async () => {
      const user = userEvent.setup();
      mockInspect.mockResolvedValue({
        ...CONTENTS,
        compatible: false,
        refusal: "catalog schema version 999 is newer than this binary supports (110)",
      });
      await selectSet(user);
      await user.type(screen.getByLabelText("Backup key"), "secret-words");
      await user.click(screen.getByRole("button", { name: "Show contents" }));

      expect(await screen.findByText("This server cannot restore this backup.")).toBeVisible();
      expect(screen.getByText(/newer than this binary supports/)).toBeVisible();
      expect(
        screen.queryByRole("button", { name: "Stage restore for next start" }),
      ).not.toBeInTheDocument();
    });

    it("shows a server refusal such as a wrong key", async () => {
      const user = userEvent.setup();
      mockInspect.mockRejectedValue(
        new ApiError("the backup could not be opened with this key", 200),
      );
      await selectSet(user);
      await user.type(screen.getByLabelText("Backup key"), "wrong-words");
      await user.click(screen.getByRole("button", { name: "Show contents" }));

      expect(await screen.findByText("the backup could not be opened with this key")).toBeVisible();
    });

    it("cancels a staged restore and reports the last applied one with its rollback copy", async () => {
      const user = userEvent.setup();
      mockStaged.mockResolvedValue({
        staged: true,
        stagedAt: "2026-07-04T10:00:00Z",
        envelope: "/backups/beamfall-1f9a/set.bbk",
        replaceIdentity: false,
        contents: CONTENTS,
        lastResult: {
          appliedAt: "2026-07-02T09:00:00Z",
          ok: true,
          error: "",
          rollbackCopy: "/var/lib/beamfall.pre-restore-20260702T090000Z",
          backupCreatedAt: "2026-07-01T02:00:00Z",
        },
      });
      mockCancel.mockResolvedValue(true);
      renderPage();

      expect(await screen.findByText("A restore is staged")).toBeVisible();
      expect(
        screen.getByText(/previous data is kept at \/var\/lib\/beamfall\.pre-restore-/),
      ).toBeVisible();
      await user.click(screen.getByRole("button", { name: "Cancel staged restore" }));

      expect(mockCancel).toHaveBeenCalledTimes(1);
      await waitFor(() =>
        expect(screen.queryByText("A restore is staged")).not.toBeInTheDocument(),
      );
      expect(
        screen.getByText("Select a backup set in the history above to restore it."),
      ).toBeVisible();
    });

    it("reports a failed staged restore that kept the original data", async () => {
      mockStaged.mockResolvedValue({
        ...NOTHING_STAGED,
        lastResult: {
          appliedAt: "2026-07-02T09:00:00Z",
          ok: false,
          error: "restore copy failed",
          rollbackCopy: "",
          backupCreatedAt: "2026-07-01T02:00:00Z",
        },
      });
      renderPage();

      expect(
        await screen.findByText(
          /could not restore the staged backup and kept the original data: restore copy failed/,
        ),
      ).toBeVisible();
    });
  });

  describe("backup health (CORE-0778)", () => {
    it("keeps the update gate soft by default", async () => {
      renderPage();
      expect(await screen.findByText("No open backup incidents.")).toBeVisible();
      await userEvent.setup().click(screen.getByRole("heading", { name: "Before an update" }));
      const toggle = screen.getByRole("switch", { name: "Require a verified backup" });
      expect(toggle).toHaveAttribute("aria-checked", "false");
      expect(toggle).toHaveAttribute("data-upgrade-gate", "soft");
      expect(screen.queryByRole("alert")).toBeNull();
      expect(screen.getByText("Never run")).toBeVisible();
      expect(screen.getByText("None yet")).toBeVisible();
    });

    it("raises distinct job and integrity banners from seeded failures, each acknowledged alone", async () => {
      const user = userEvent.setup();
      mockBackupStatus.mockResolvedValue(FAILED_STATUS);
      mockAckBanner.mockResolvedValue({ ...FAILED_STATUS, backupFailedBanner: false });
      const { container } = renderPage();

      expect(await screen.findByText("Job failed")).toBeVisible();
      expect(screen.getByText("Integrity failed")).toBeVisible();
      const job = container.querySelector('[data-banner="backup-failed"]') as HTMLElement;
      const integrity = container.querySelector('[data-banner="integrity-failed"]') as HTMLElement;
      expect(job).toHaveTextContent("(destination is full)");
      expect(job).not.toHaveTextContent("destination-full");
      expect(integrity).toHaveTextContent("failed its integrity check");
      expect(screen.getByText("beamfall-0e11")).toBeVisible();

      await user.click(within(job).getByRole("button", { name: "Acknowledge" }));
      expect(mockAckBanner).toHaveBeenCalledWith("backup-failed");
      await waitFor(() => expect(screen.queryByText("Job failed")).not.toBeInTheDocument());
      expect(screen.getByText("Integrity failed")).toBeVisible();
    });

    it("opts in to the hard block only on an explicit toggle", async () => {
      const user = userEvent.setup();
      mockSetGate.mockResolvedValue({ ...QUIET_STATUS, upgradeGate: "hard" });
      renderPage();
      await user.click(await screen.findByRole("heading", { name: "Before an update" }));
      const toggle = screen.getByRole("switch", { name: "Require a verified backup" });
      await waitFor(() => expect(toggle).toBeEnabled());
      await user.click(toggle);
      expect(mockSetGate).toHaveBeenCalledWith("hard");
      await waitFor(() => expect(toggle).toHaveAttribute("aria-checked", "true"));
    });

    it("runs the restore drill on the selected set and clears the key", async () => {
      const user = userEvent.setup();
      mockHistory.mockResolvedValue([HISTORY_ROW]);
      mockDrill.mockResolvedValue({
        at: "2026-07-03T10:00:00Z",
        verified: true,
        set: "beamfall-1f9a",
        reason: "",
        databases: 2,
        libraries: 3,
        durationMs: 900,
      });
      renderPage();
      expect(
        screen.getByText("Select a Backup Set in the history to verify it."),
      ).toBeInTheDocument();

      await user.type(screen.getByLabelText("Destination"), "/backups");
      await user.click(screen.getByRole("button", { name: "Load history" }));
      await user.click(await screen.findByText("beamfall-1f9a"));
      const key = screen.getByLabelText("Backup key for the drill");
      await user.type(key, "drill-key-words");
      await user.click(screen.getByRole("button", { name: "Verify my backup now" }));

      expect(mockDrill).toHaveBeenCalledWith("/backups/beamfall-1f9a/set.bbk", "drill-key-words");
      expect(
        await screen.findByText(
          "Restore verified: 2 databases and 3 Libraries read back from beamfall-1f9a.",
        ),
      ).toBeVisible();
      expect(key).toHaveValue("");
      expect(screen.getByText("Pass")).toBeVisible();
    });

    // CORE-3516 #18: when verifyBackupNow returns a completed failed drill
    // (or rejects on timeout after persisting a failure), Fail replaces the
    // previous green Pass badge.
    it("replaces a previous Pass badge with Fail when a drill fails assertions or reloads on error", async () => {
      const user = userEvent.setup();
      mockBackupStatus.mockResolvedValue({
        ...QUIET_STATUS,
        lastDrill: {
          at: "2026-07-01T10:00:00Z",
          verified: true,
          set: "beamfall-1f9a",
          reason: "",
        },
      });
      mockHistory.mockResolvedValue([HISTORY_ROW]);
      mockDrill.mockResolvedValueOnce({
        at: "2026-07-03T10:00:00Z",
        verified: false,
        set: "beamfall-1f9a",
        reason: "restore-assertions-failed",
      });
      renderPage();
      expect(await screen.findByText("Pass")).toBeVisible();

      await user.type(screen.getByLabelText("Destination"), "/backups");
      await user.click(screen.getByRole("button", { name: "Load history" }));
      await user.click(await screen.findByText("beamfall-1f9a"));
      await user.type(screen.getByLabelText("Backup key for the drill"), "drill-key-words");
      await user.click(screen.getByRole("button", { name: "Verify my backup now" }));

      expect(await screen.findByText("Fail")).toBeVisible();
      expect(screen.queryByText("Pass")).toBeNull();
      expect(
        screen.getByText(
          "The restore test for beamfall-1f9a failed (restored data failed verification).",
        ),
      ).toBeVisible();

      // Now simulate a timeout error after server persisted Fail while status reloads cleanly.
      mockBackupStatus.mockResolvedValue({
        ...QUIET_STATUS,
        lastDrill: {
          at: "2026-07-04T10:00:00Z",
          verified: false,
          set: "beamfall-1f9a",
          reason: "timeout",
        },
      });
      mockDrill.mockRejectedValueOnce(new Error("drill timed out"));
      await user.type(screen.getByLabelText("Backup key for the drill"), "drill-key-words");
      await user.click(screen.getByRole("button", { name: "Verify my backup now" }));
      await waitFor(() => expect(mockBackupStatus).toHaveBeenCalledTimes(2));
      const drillCard = screen.getByText("Last restore test").closest('[data-evidence="drill"]');
      expect(drillCard).not.toBeNull();
      expect(within(drillCard as HTMLElement).getByText("Fail")).toBeVisible();
    });
  });
});

describe("BackupExportPage CORE-0060 recovery", () => {
  it("offers Try again when the history fails to load (CORE-0060)", async () => {
    mockHistory.mockRejectedValueOnce(new Error("down"));
    const user = userEvent.setup();
    renderPage();
    await user.type(screen.getByLabelText("Destination"), "/backups");
    await user.click(screen.getByRole("button", { name: "Load history" }));
    expect(
      await screen.findByText("Could not read the backup history for this destination."),
    ).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() =>
      expect(
        screen.queryByText("Could not read the backup history for this destination."),
      ).not.toBeInTheDocument(),
    );
    expect(mockHistory.mock.calls.length).toBeGreaterThanOrEqual(2);
  });
});
