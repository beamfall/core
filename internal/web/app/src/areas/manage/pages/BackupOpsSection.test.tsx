import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "@/lib/api";
import { fetchBackupStatus, setBackupUpgradeGate, verifyBackupNow } from "@/lib/graphql";
import type { BackupStatusInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { BackupOpsSection, DRILL_OVERDUE_DAYS } from "./BackupOpsSection";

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

afterEach(() => {
  vi.useRealTimers();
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

  // CORE-3519: localize server failureClass tokens, drill reasons, and API errors.
  it("localizes failureClass tokens in French and never shows raw server tokens", async () => {
    vi.mocked(fetchBackupStatus).mockResolvedValueOnce({
      ...QUIET_STATUS,
      backupFailedBanner: true,
      lastFailure: {
        at: "2026-07-03T02:41:00Z",
        failureClass: "destination-full",
        set: "",
      },
    });

    const { container } = render(
      <I18nProvider initialLocale="fr">
        <BackupOpsSection envelope="" setName="" />
      </I18nProvider>,
    );

    await screen.findByText("Tâche échouée");
    const banner = container.querySelector('[data-banner="backup-failed"]') as HTMLElement;
    expect(banner).toHaveTextContent("destination pleine");
    expect(banner).not.toHaveTextContent("destination-full");
  });

  it("localizes drill failure reasons in French and falls back to unknown for unrecognized tokens", async () => {
    vi.mocked(fetchBackupStatus).mockResolvedValueOnce({
      ...QUIET_STATUS,
      backupFailedBanner: true,
      lastFailure: {
        at: "2026-07-03T02:41:00Z",
        failureClass: "unrecognized-failure-token",
        set: "",
      },
    });
    vi.mocked(verifyBackupNow)
      .mockResolvedValueOnce({
        at: "2026-07-03T10:00:00Z",
        verified: false,
        set: "beamfall-1f9a",
        reason: "timeout",
      })
      .mockResolvedValueOnce({
        at: "2026-07-03T10:05:00Z",
        verified: false,
        set: "beamfall-1f9a",
        reason: "unrecognized-drill-token",
      });

    const user = userEvent.setup();
    const { container } = render(
      <I18nProvider initialLocale="fr">
        <BackupOpsSection envelope="/backups/beamfall-1f9a/set.bbk" setName="beamfall-1f9a" />
      </I18nProvider>,
    );

    await screen.findByText("Tâche échouée");
    const banner = container.querySelector('[data-banner="backup-failed"]') as HTMLElement;
    expect(banner).toHaveTextContent("raison inconnue");
    expect(banner).not.toHaveTextContent("unrecognized-failure-token");

    const keyInput = screen.getByLabelText("Clé de sauvegarde pour l’exercice");
    const verifyBtn = screen.getByRole("button", { name: "Vérifier ma sauvegarde maintenant" });

    await user.type(keyInput, "secret-key");
    await user.click(verifyBtn);

    await waitFor(() => {
      const drillResult = container.querySelector("[data-drill-verified]") as HTMLElement;
      expect(drillResult).toBeInTheDocument();
      expect(drillResult).toHaveTextContent("délai dépassé");
      expect(drillResult).not.toHaveTextContent("timeout");
    });

    await user.type(keyInput, "secret-key");
    await user.click(verifyBtn);

    await waitFor(() => {
      const drillResult = container.querySelector("[data-drill-verified]") as HTMLElement;
      expect(drillResult).toBeInTheDocument();
      expect(drillResult).toHaveTextContent("raison inconnue");
      expect(drillResult).not.toHaveTextContent("unrecognized-drill-token");
    });
  });

  it("hides raw server ApiError messages and maps 401 to localized adminUnlockRejected", async () => {
    vi.mocked(setBackupUpgradeGate)
      .mockRejectedValueOnce(new ApiError("raw internal english error", 500))
      .mockRejectedValueOnce(new ApiError("unauthorized raw text", 401));

    const user = userEvent.setup();
    render(
      <I18nProvider initialLocale="fr">
        <BackupOpsSection envelope="" setName="" />
      </I18nProvider>,
    );

    await user.click(await screen.findByRole("heading", { name: "Avant une mise à jour" }));
    const toggle = screen.getByRole("switch", { name: "Exiger une sauvegarde vérifiée" });
    await waitFor(() => expect(toggle).toBeEnabled());

    await user.click(toggle);
    expect(
      await screen.findByText("Le contrôle des mises à jour n’a pas pu être modifié."),
    ).toBeVisible();
    expect(document.body.textContent).not.toContain("raw internal english error");

    await user.click(toggle);
    expect(await screen.findByText("Le mot de passe administrateur a été refusé.")).toBeVisible();
    expect(document.body.textContent).not.toContain("unauthorized raw text");
  });

  // CORE-3521: 90-day overdue restore-drill reminder (ADR-0192).
  describe("90-day overdue restore-drill reminder (CORE-3521)", () => {
    const NOW = new Date("2026-10-01T12:00:00Z");
    const HOUR_MS = 60 * 60 * 1000;
    const DAY_MS = 24 * HOUR_MS;

    it("exports DRILL_OVERDUE_DAYS = 90", () => {
      expect(DRILL_OVERDUE_DAYS).toBe(90);
    });

    it("does not show a reminder while status is still loading", () => {
      vi.useFakeTimers({ toFake: ["Date"] });
      vi.setSystemTime(NOW);
      vi.mocked(fetchBackupStatus).mockReturnValueOnce(new Promise(() => {}));

      const { container } = render(
        <I18nProvider>
          <BackupOpsSection envelope="" setName="" />
        </I18nProvider>,
      );

      expect(container.querySelector("[data-drill-overdue]")).toBeNull();
    });

    it("does not show a reminder when a verified drill passed 89 days 23 hours ago", async () => {
      vi.useFakeTimers({ toFake: ["Date"] });
      vi.setSystemTime(NOW);
      vi.mocked(fetchBackupStatus).mockResolvedValueOnce({
        ...QUIET_STATUS,
        lastDrill: {
          at: new Date(NOW.getTime() - (89 * DAY_MS + 23 * HOUR_MS)).toISOString(),
          verified: true,
          set: "beamfall-1f9a",
          reason: "",
        },
      });

      const { container } = render(
        <I18nProvider>
          <BackupOpsSection envelope="" setName="" />
        </I18nProvider>,
      );

      await screen.findByText("No open backup incidents.");
      expect(container.querySelector("[data-drill-overdue]")).toBeNull();
    });

    it("shows the overdue reminder when the last verified drill was exactly 90 days ago", async () => {
      vi.useFakeTimers({ toFake: ["Date"] });
      vi.setSystemTime(NOW);
      vi.mocked(fetchBackupStatus).mockResolvedValueOnce({
        ...QUIET_STATUS,
        lastDrill: {
          at: new Date(NOW.getTime() - 90 * DAY_MS).toISOString(),
          verified: true,
          set: "beamfall-1f9a",
          reason: "",
        },
      });

      const { container } = render(
        <I18nProvider>
          <BackupOpsSection envelope="" setName="" />
        </I18nProvider>,
      );

      await screen.findByText("No open backup incidents.");
      const reminder = container.querySelector("[data-drill-overdue]") as HTMLElement;
      expect(reminder).toBeInTheDocument();
      expect(reminder).toHaveAttribute("role", "status");
      expect(reminder).toHaveTextContent(
        "No restore test has passed in the last 90 days. Run Verify my backup now.",
      );
    });

    it("shows the overdue reminder when lastDrill is null", async () => {
      vi.useFakeTimers({ toFake: ["Date"] });
      vi.setSystemTime(NOW);
      vi.mocked(fetchBackupStatus).mockResolvedValueOnce({
        ...QUIET_STATUS,
        lastDrill: null,
      });

      const { container } = render(
        <I18nProvider>
          <BackupOpsSection envelope="" setName="" />
        </I18nProvider>,
      );

      await screen.findByText("No open backup incidents.");
      const reminder = container.querySelector("[data-drill-overdue]") as HTMLElement;
      expect(reminder).toBeInTheDocument();
      expect(reminder).toHaveAttribute("role", "status");
    });

    it("shows the overdue reminder when a recent drill did not verify", async () => {
      vi.useFakeTimers({ toFake: ["Date"] });
      vi.setSystemTime(NOW);
      vi.mocked(fetchBackupStatus).mockResolvedValueOnce({
        ...QUIET_STATUS,
        lastDrill: {
          at: new Date(NOW.getTime() - HOUR_MS).toISOString(),
          verified: false,
          set: "beamfall-1f9a",
          reason: "timeout",
        },
      });

      const { container } = render(
        <I18nProvider>
          <BackupOpsSection envelope="" setName="" />
        </I18nProvider>,
      );

      await screen.findByText("No open backup incidents.");
      const reminder = container.querySelector("[data-drill-overdue]") as HTMLElement;
      expect(reminder).toBeInTheDocument();
      expect(reminder).toHaveAttribute("role", "status");
    });
  });
});
