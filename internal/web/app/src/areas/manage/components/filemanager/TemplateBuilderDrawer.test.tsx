import "@testing-library/jest-dom/vitest";
import { fireEvent, render as renderBare, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import type { FileManagementSpec, MediaManagerItemInfo } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import type { Locale } from "@/strings";
import { TemplateBuilderDrawer } from "./TemplateBuilderDrawer";

function render(ui: ReactElement, locale: Locale = "en") {
  return renderBare(<I18nProvider initialLocale={locale}>{ui}</I18nProvider>);
}

const ITEMS: MediaManagerItemInfo[] = [
  {
    id: "m-1",
    libraryID: "lib-1",
    title: "Solaris",
    sortTitle: "Solaris",
    year: 1972,
    summary: "",
    kind: "video",
    mediaClass: "video",
    filePath: "/media/films/Solaris (1972).mkv",
    fileName: "Solaris (1972).mkv",
    folderPath: "/media/films",
    sizeBytes: 1024,
    artworkURL: "",
    unmatched: false,
    missingArtwork: false,
    tags: [],
    lockedFields: [],
  },
  {
    id: "m-2",
    libraryID: "lib-1",
    title: "Stalker",
    sortTitle: "Stalker",
    year: 1979,
    summary: "",
    kind: "video",
    mediaClass: "video",
    filePath: "/media/films/Stalker_raw.mkv",
    fileName: "Stalker_raw.mkv",
    folderPath: "/media/films",
    sizeBytes: 2048,
    artworkURL: "",
    unmatched: false,
    missingArtwork: false,
    tags: [],
    lockedFields: [],
  },
];

const SPEC: FileManagementSpec = {
  storageBacked: true,
  capabilities: ["manage.files.rename", "manage.files.organize"],
  presets: [
    {
      id: "film-standard",
      label: "Film Standard",
      template: "{media.title} ({media.year})",
      folderUnit: false,
    },
    {
      id: "film-folder",
      label: "Film Subfolder",
      template: "{media.title} ({media.year})/{media.title} ({media.year})",
      folderUnit: true,
    },
  ],
  tokens: [
    { token: "{media.title}", label: "Title" },
    { token: "{media.year}", label: "Year" },
  ],
};

describe("TemplateBuilderDrawer", () => {
  it("inserts token chips, renders live sample preview, and triggers organize preview", () => {
    const onPreviewOrganize = vi.fn();
    render(
      <TemplateBuilderDrawer
        open
        onClose={vi.fn()}
        selectedItems={ITEMS}
        fileManagementSpec={SPEC}
        onPreviewOrganize={onPreviewOrganize}
        onApplyParse={vi.fn()}
        onPreviewFindReplace={vi.fn()}
      />,
    );

    expect(screen.getByTestId("drawer-tab-tag-to-file")).toBeInTheDocument();
    expect(screen.getByTestId("tag-to-file-sample-preview")).toHaveTextContent(
      "→ Solaris (1972).mkv",
    );

    fireEvent.click(screen.getByTestId("token-chip-{media.year}"));
    const input = screen.getByLabelText("Template") as HTMLInputElement;
    expect(input.value).toContain("{media.year}");

    fireEvent.click(screen.getByRole("button", { name: "Preview Plan" }));
    expect(onPreviewOrganize).toHaveBeenCalledWith({
      template: input.value.trim(),
      organizeSubfolders: false,
    });

    fireEvent.change(input, { target: { value: "Library/{media.year}/{media.title}" } });
    expect(screen.getByTestId("tag-to-file-sample-preview")).toHaveTextContent("→ Solaris.mkv");
    fireEvent.click(screen.getByRole("button", { name: "Preview Plan" }));
    expect(onPreviewOrganize).toHaveBeenLastCalledWith({
      template: "{media.title}",
      organizeSubfolders: false,
    });
    fireEvent.click(screen.getByRole("switch", { name: "Organize into subfolders" }));
    fireEvent.click(screen.getByRole("button", { name: "Preview Plan" }));
    expect(onPreviewOrganize).toHaveBeenLastCalledWith({
      template: "Library/{media.year}/{media.title}",
      organizeSubfolders: true,
    });
  });

  it("highlights matched vs unmatched rows in Filename -> Tag tab and applies with lockOnApply", () => {
    const onApplyParse = vi.fn();
    render(
      <TemplateBuilderDrawer
        open
        onClose={vi.fn()}
        initialTab="file-to-tag"
        selectedItems={ITEMS}
        fileManagementSpec={SPEC}
        onPreviewOrganize={vi.fn()}
        onApplyParse={onApplyParse}
        onPreviewFindReplace={vi.fn()}
      />,
    );

    expect(screen.getByTestId("parse-row-m-1")).toHaveAttribute("data-status", "matched");
    expect(screen.getByTestId("parse-row-m-2")).toHaveAttribute("data-status", "unmatched");

    fireEvent.click(screen.getByRole("button", { name: "Apply Parsed Tags" }));
    expect(onApplyParse).toHaveBeenCalledWith({
      mask: "{title} ({year})",
      lockOnApply: true,
    });
  });

  it("computes Find / Replace preview using renamePattern.ts and submits changed renames", () => {
    const onPreviewFindReplace = vi.fn();
    render(
      <TemplateBuilderDrawer
        open
        onClose={vi.fn()}
        initialTab="find-replace"
        selectedItems={ITEMS}
        fileManagementSpec={SPEC}
        onPreviewOrganize={vi.fn()}
        onApplyParse={vi.fn()}
        onPreviewFindReplace={onPreviewFindReplace}
      />,
    );

    fireEvent.change(screen.getByLabelText("Find"), { target: { value: "_raw" } });
    fireEvent.change(screen.getByLabelText("Replace"), { target: { value: " (1979)" } });

    expect(screen.getByTestId("find-replace-preview")).toHaveTextContent("→ Stalker (1979).mkv");

    fireEvent.click(screen.getByRole("button", { name: /Preview Plan \(1\)/i }));
    expect(onPreviewFindReplace).toHaveBeenCalledWith([
      { path: "/media/films/Stalker_raw.mkv", name: "Stalker (1979).mkv" },
    ]);
  });
});
