import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fetchBackupStatus } from "@/lib/graphql";
import type { BackupStatusInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { BackupOpsSection } from "./BackupOpsSection";

// jsdom has no ResizeObserver; the Radix Switch (the update-gate toggle) needs one.
class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver ??= ResizeObserverStub as unknown as typeof ResizeObserver;

vi.mock("@/lib/graphql", () => ({
  fetchBackupStatus: vi.fn(),
  acknowledgeBackupBanner: vi.fn(),
  setBackupUpgradeGate: vi.fn(),
  verifyBackupNow: vi.fn(),
}));

const QUIET_STATUS: BackupStatusInfo = {
  backupFailedBanner: false,
  integrityFailedBanner: false,
  lastSuccess: null,
  lastFailure: null,
  lastIntegrityFailure: null,
  upgradeGate: "soft",
  lastDrill: null,
};

beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(fetchBackupStatus).mockResolvedValue(QUIET_STATUS);
});

describe("BackupOpsSection", () => {
  // CORE-0060: a failed status read is a shared Error with a working retry,
  // not a dead-end line.
  it("offers Try again when backup health fails to load, and reloads on it", async () => {
    vi.mocked(fetchBackupStatus).mockRejectedValueOnce(new Error("offline"));
    const user = userEvent.setup();
    render(
      <I18nProvider>
        <BackupOpsSection envelope="" setName="" />
      </I18nProvider>,
    );

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Backup health could not be loaded.",
    );
    await user.click(screen.getByRole("button", { name: "Try again" }));

    await vi.waitFor(() => expect(fetchBackupStatus).toHaveBeenCalledTimes(2));
    await vi.waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());
  });
});
