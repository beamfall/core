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

    expect(screen.getByRole("button", { name: /^Write Display title/ })).toBeDisabled();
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

  const renderUncompared = (filePath: string, formats: string[], locale: Locale = "en") => {
    const onSyncFromDisk = vi.fn();
    render(
      <DualTruthInspector
        values={{ title: "Solaris", sortTitle: "Solaris", year: "1972", summary: "" }}
        onChange={vi.fn()}
        isLocked={() => false}
        onToggleLock={vi.fn()}
        filePath={filePath}
        storageBacked
        fileManagementSpec={{ ...SPEC, tagWriteback: { supported: true, formats } }}
        onSave={vi.fn()}
        onSyncFromDisk={onSyncFromDisk}
      />,
      locale,
    );
    return onSyncFromDisk;
  };

  it.each(["/films/Solaris.mkv", "/films/Solaris.WEBM"])(
    "offers Read all for %s, which the server did not compare",
    (path) => {
      const onSyncFromDisk = renderUncompared(path, ["nfo-sidecar", "mp4", "mkv"]);
      expect(screen.getByText("Tags not compared yet")).toBeInTheDocument();
      expect(screen.queryByText("In sync")).not.toBeInTheDocument();
      fireEvent.click(screen.getByRole("button", { name: "Read all" }));
      expect(onSyncFromDisk).toHaveBeenCalledWith();
    },
  );

  it.each([
    ["/films/Solaris.mkv", SIDECARS, true],
    ["/films/Solaris.mkv", SIDECARS.slice(1), false],
    ["/films/Solaris.mkv", [{ ...SIDECARS[0], kind: "caption" }], false],
    ["/photos/one.CR3", [], true],
    ["/photos/one.jpg", [], false],
  ])(
    "without embedded writes, offers %s a write only to a separate file",
    (path, sidecars, writes) => {
      render(
        <DualTruthInspector
          values={{ title: "Solaris", sortTitle: "Solaris", year: "1972", summary: "" }}
          onChange={vi.fn()}
          isLocked={() => false}
          onToggleLock={vi.fn()}
          filePath={path}
          diskTags={DISK_TAGS}
          sidecars={sidecars}
          storageBacked
          fileManagementSpec={{
            ...SPEC,
            capabilities: ["manage.files.browse", "manage.files.sidecars"],
            tagWriteback: {
              supported: true,
              formats: ["mkv", "xmp-embedded", "nfo-sidecar", "xmp-sidecar"],
            },
          }}
          writebackMode="manual-only"
          onSave={vi.fn()}
          onSyncFromDisk={vi.fn()}
          onSyncToDisk={vi.fn()}
        />,
      );
      const all = screen.getByRole("button", { name: "Write all" });
      const field = screen.getByRole("button", { name: "Write Display title to a separate file" });
      expect(all.hasAttribute("disabled")).toBe(!writes);
      expect(field.hasAttribute("disabled")).toBe(!writes);
      expect(all.title).toMatch(writes ? /separate files beside/ : /this item has none/);
      expect(screen.queryByRole("button", { name: /to disk$/ })).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Read all" })).toBeEnabled();
    },
  );

  it("offers both bulk actions for an uncompared AVI that has an .nfo", () => {
    const onSyncToDisk = vi.fn();
    render(
      <DualTruthInspector
        values={{ title: "Solaris", sortTitle: "Solaris", year: "1972", summary: "" }}
        onChange={vi.fn()}
        isLocked={() => false}
        onToggleLock={vi.fn()}
        filePath="/films/Solaris.avi"
        sidecars={[SIDECARS[0]]}
        storageBacked
        fileManagementSpec={{
          ...SPEC,
          capabilities: ["manage.files.browse", "manage.files.sidecars"],
          tagWriteback: { supported: true, formats: ["mkv", "nfo-sidecar"] },
        }}
        writebackMode="manual-only"
        onSave={vi.fn()}
        onSyncFromDisk={vi.fn()}
        onSyncToDisk={onSyncToDisk}
      />,
    );
    expect(screen.getByRole("button", { name: "Read all" })).toBeEnabled();
    fireEvent.click(screen.getByRole("button", { name: "Write all" }));
    expect(onSyncToDisk).toHaveBeenCalledWith();
  });

  it("says in French that the tags were not compared", () => {
    renderUncompared("/films/Solaris.mkv", ["mkv"], "fr");
    expect(screen.getByText("Étiquettes pas encore comparées")).toBeInTheDocument();
  });

  it.each([
    ["/films/Solaris.avi", ["mp4", "mkv"]],
    ["/films/Solaris.mkv", ["mp4"]],
    ["/films/mkv", ["mkv"]],
  ])("hides Read all for %s when the server's formats are %j", (path, formats) => {
    renderUncompared(path, formats);
    expect(screen.queryByRole("button", { name: "Read all" })).not.toBeInTheDocument();
  });
});
