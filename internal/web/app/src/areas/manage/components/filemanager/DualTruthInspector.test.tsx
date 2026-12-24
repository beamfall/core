import "@testing-library/jest-dom/vitest";
import { fireEvent, render as renderBare, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import type { CompanionSidecarInfo, DiskTagEntryInfo } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import type { Locale } from "@/strings";
import { DualTruthInspector } from "./DualTruthInspector";

function render(ui: ReactElement, locale: Locale = "en") {
  return renderBare(<I18nProvider initialLocale={locale}>{ui}</I18nProvider>);
}

const SPEC = {
  storageBacked: true,
  capabilities: ["manage.files.browse", "manage.files.tags.embedded"],
  presets: [],
  tagWriteback: { supported: true },
};

const DISK_TAGS: DiskTagEntryInfo[] = [
  {
    field: "title",
    catalogValue: "Solaris",
    diskValue: "SOLARIS_RIP",
    source: "MKV",
    drifted: true,
    writable: true,
  },
  {
    field: "year",
    catalogValue: "1972",
    diskValue: "1972",
    source: "MKV",
    drifted: false,
    writable: true,
  },
];

const SIDECARS: CompanionSidecarInfo[] = [
  { ext: ".nfo", relPath: "Solaris.nfo", fileName: "Solaris.nfo" },
  { ext: ".srt", relPath: "Solaris.en.srt", fileName: "Solaris.en.srt" },
  { ext: ".srt", relPath: "Solaris.fr.srt", fileName: "Solaris.fr.srt" },
  { ext: ".cdg", relPath: "Solaris.cdg", fileName: "Solaris.cdg" },
];

describe("DualTruthInspector", () => {
  it("highlights drifted fields, fires directional sync callbacks, and groups companion sidecars", () => {
    const onSyncFromDisk = vi.fn();
    const onSyncToDisk = vi.fn();
    const onToggleLock = vi.fn();

    render(
      <DualTruthInspector
        values={{ title: "Solaris", sortTitle: "Solaris", year: "1972", summary: "" }}
        onChange={vi.fn()}
        isLocked={(f) => f === "title"}
        onToggleLock={onToggleLock}
        diskTags={DISK_TAGS}
        sidecars={SIDECARS}
        storageBacked
        fileManagementSpec={SPEC}
        writebackMode="manual-only"
        onSave={vi.fn()}
        onSyncFromDisk={onSyncFromDisk}
        onSyncToDisk={onSyncToDisk}
      />,
    );

    expect(screen.getByTestId("dual-truth-field-title")).toHaveAttribute("data-drifted", "true");
    expect(screen.getByTestId("dual-truth-field-year")).toHaveAttribute("data-drifted", "false");

    fireEvent.click(screen.getByRole("button", { name: "Read Display title from disk" }));
    expect(onSyncFromDisk).toHaveBeenCalledWith("title");

    fireEvent.click(screen.getByRole("button", { name: "Write Display title to disk" }));
    expect(onSyncToDisk).toHaveBeenCalledWith("title");

    fireEvent.click(screen.getByRole("button", { name: "Unlock Display title" }));
    expect(onToggleLock).toHaveBeenCalledWith("title");

    const sidecarsSection = screen.getByTestId("companion-sidecars-section");
    expect(sidecarsSection).toHaveTextContent("NFO");
    expect(sidecarsSection).toHaveTextContent("SRT ×2");
    expect(sidecarsSection).toHaveTextContent("CDG");
  });

  it.each([
    { mode: "off" as const, spec: SPEC },
    { mode: undefined, spec: SPEC },
    { mode: "manual-only" as const, spec: { ...SPEC, tagWriteback: undefined } },
    { mode: "manual-only" as const, spec: { ...SPEC, capabilities: ["manage.files.browse"] } },
  ])("disables Write without explicit support and policy: %j", ({ mode, spec }) => {
    render(
      <DualTruthInspector
        values={{ title: "Solaris", sortTitle: "Solaris", year: "1972", summary: "" }}
        onChange={vi.fn()}
        isLocked={() => false}
        onToggleLock={vi.fn()}
        diskTags={DISK_TAGS}
        storageBacked
        fileManagementSpec={spec}
        writebackMode={mode}
        onSave={vi.fn()}
        onSyncFromDisk={vi.fn()}
        onSyncToDisk={vi.fn()}
      />,
    );

    expect(screen.getByRole("button", { name: "Write Display title to disk" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Write all" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Read Display title from disk" })).toBeEnabled();
  });

  it("shows its labels in the display language", () => {
    render(
      <DualTruthInspector
        values={{ title: "Solaris", sortTitle: "Solaris", year: "1972", summary: "" }}
        onChange={vi.fn()}
        isLocked={() => false}
        onToggleLock={vi.fn()}
        diskTags={DISK_TAGS}
        sidecars={SIDECARS}
        storageBacked
        fileManagementSpec={SPEC}
        writebackMode="manual-only"
        onSave={vi.fn()}
        onSyncFromDisk={vi.fn()}
        onSyncToDisk={vi.fn()}
      />,
      "fr",
    );
    expect(screen.getByText("Catalogue et disque")).toBeInTheDocument();
    expect(screen.queryByText(/disk|catalog\b|drift/i)).not.toBeInTheDocument();
  });
});
