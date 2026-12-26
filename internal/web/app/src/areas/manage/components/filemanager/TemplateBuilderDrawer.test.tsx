import "@testing-library/jest-dom/vitest";
import { fireEvent, render as renderBare, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { type ReactElement, useState } from "react";
import { describe, expect, it, vi } from "vitest";
import type { FileManagementSpec, MediaManagerItemInfo } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import type { Locale } from "@/strings";
import { type ParsePreview, TemplateBuilderDrawer } from "./TemplateBuilderDrawer";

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

  function renderParse(
    selectedItems = ITEMS,
    fileManagementSpec: FileManagementSpec | null = SPEC,
  ) {
    return render(
      <TemplateBuilderDrawer
        open
        onClose={vi.fn()}
        initialTab="file-to-tag"
        selectedItems={selectedItems}
        fileManagementSpec={fileManagementSpec}
        onPreviewOrganize={vi.fn()}
        onApplyParse={vi.fn()}
        onPreviewFindReplace={vi.fn()}
      />,
    );
  }

  it("previews masks with dotted tokens by the server's rules", () => {
    renderParse();
    const mask = screen.getByLabelText("Reverse filename mask");
    fireEvent.change(mask, { target: { value: "{media.title} ({media.year})" } });
    const row = screen.getByTestId("parse-row-m-1");
    expect(row).toHaveAttribute("data-status", "matched");
    expect(row).toHaveTextContent("media.title: Solaris");
    expect(row).toHaveTextContent("media.year: 1972");

    // Text around a token stays literal, and a year is four digits.
    fireEvent.change(mask, { target: { value: "{media.title}.({media.year})" } });
    expect(row).toHaveAttribute("data-status", "unmatched");
    fireEvent.change(mask, { target: { value: "Stalker_{media.year}" } });
    expect(screen.getByTestId("parse-row-m-2")).toHaveAttribute("data-status", "unmatched");
  });

  it.each([
    ["{title} - {title}", "Use {title} only once in the mask"],
    ["{album}/{title:2} {title}", "Use {title} only once in the mask"],
    ["Solaris", "Add at least one token to the mask"],
  ])("explains why the server would refuse %s, and blocks it", (mask, reason) => {
    render(
      <TemplateBuilderDrawer
        open
        onClose={vi.fn()}
        initialTab="file-to-tag"
        selectedItems={ITEMS}
        fileManagementSpec={SPEC}
        onPreviewOrganize={vi.fn()}
        onPreviewParse={vi.fn()}
        onApplyParse={vi.fn()}
        onPreviewFindReplace={vi.fn()}
      />,
    );
    const input = screen.getByLabelText("Reverse filename mask");
    const apply = screen.getByRole("button", { name: "Apply Parsed Tags" });
    fireEvent.change(input, { target: { value: mask } });
    expect(screen.getByRole("alert")).toHaveTextContent(reason);
    expect(apply).toBeDisabled();
    expect(screen.getByRole("button", { name: "Refresh" })).toBeDisabled();
    // The server compares names exactly, so these two are different tokens to it.
    fireEvent.change(input, { target: { value: "{title} ({media.title})" } });
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(apply).toBeEnabled();
  });

  it("offers no ignore token, and shows a typed one as the field it would write", () => {
    const { unmount } = renderParse();
    expect(screen.queryByRole("button", { name: "{ignore}" })).not.toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Reverse filename mask"), {
      target: { value: "{title} ({ignore})" },
    });
    expect(screen.getByTestId("parse-row-m-1")).toHaveTextContent("ignore: 1972");
    unmount();
    renderParse(ITEMS, null);
    expect(screen.queryByRole("button", { name: "{ignore}" })).not.toBeInTheDocument();
  });

  it("applies a folder mask only after the server previewed it for these items", () => {
    const onPreviewParse = vi.fn();
    const onApplyParse = vi.fn();
    const mask = "{album}/{title}";
    const drawer = (parsePreview: ParsePreview | null, locale: Locale = "en") => (
      <I18nProvider initialLocale={locale}>
        <TemplateBuilderDrawer
          open
          onClose={vi.fn()}
          initialTab="file-to-tag"
          selectedItems={ITEMS}
          parsePreview={parsePreview}
          onPreviewOrganize={vi.fn()}
          onPreviewParse={onPreviewParse}
          onApplyParse={onApplyParse}
          onPreviewFindReplace={vi.fn()}
        />
      </I18nProvider>
    );
    // The second item has no file on the server, so its answer has one row.
    const preview: ParsePreview = {
      libraryID: "lib-1",
      mask,
      matchedCount: 1,
      unmatchedCount: 0,
      ambiguousCount: 0,
      requested: ITEMS,
      rows: [
        {
          mediaID: "m-1",
          fileName: ITEMS[0].fileName,
          filePath: ITEMS[0].filePath,
          matched: true,
          ambiguous: false,
          fields: [{ field: "album", value: "films" }],
        },
      ],
    };
    const { rerender } = renderBare(drawer(null));
    fireEvent.change(screen.getByLabelText("Reverse filename mask"), { target: { value: mask } });
    const apply = screen.getByRole("button", { name: "Apply Parsed Tags" });
    expect(apply).toBeDisabled();
    expect(screen.queryByText("Unmatched")).not.toBeInTheDocument();
    expect(screen.getByText(/^The server matches masks with folders/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    expect(onPreviewParse).toHaveBeenCalledWith(mask);

    rerender(drawer({ ...preview, requested: [ITEMS[0]] }));
    expect(apply).toBeDisabled();
    rerender(drawer({ ...preview, requested: [{ ...ITEMS[0], filePath: "/old.mkv" }, ITEMS[1]] }));
    expect(apply).toBeDisabled();

    rerender(drawer(preview));
    expect(screen.getByTestId("parse-row-m-1")).toHaveTextContent("album: films");
    fireEvent.click(apply);
    expect(onApplyParse).toHaveBeenCalledWith({ mask, lockOnApply: true });
  });

  function renderReplace() {
    render(
      <TemplateBuilderDrawer
        open
        onClose={vi.fn()}
        initialTab="find-replace"
        selectedItems={ITEMS}
        onPreviewOrganize={vi.fn()}
        onApplyParse={vi.fn()}
        onPreviewFindReplace={vi.fn()}
      />,
    );
  }

  it("shows an invalid regex and blocks the preview while other rules apply", () => {
    renderReplace();
    fireEvent.change(screen.getByLabelText("Suffix"), { target: { value: " x" } });
    fireEvent.change(screen.getByLabelText("Find"), { target: { value: "(raw" } });
    const preview = screen.getByRole("button", { name: /Preview Plan \(2\)/ });
    expect(preview).toBeEnabled();
    fireEvent.click(screen.getByRole("checkbox", { name: "Regex" }));
    expect(screen.getByRole("alert")).toHaveTextContent("Invalid regex:");
    expect(screen.getByLabelText("Find")).toBeInvalid();
    expect(preview).toBeDisabled();
    fireEvent.change(screen.getByLabelText("Find"), { target: { value: "(raw)" } });
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(preview).toBeEnabled();
  });

  it("caps zero padding at four digits", () => {
    renderReplace();
    fireEvent.change(screen.getByLabelText("Prefix"), { target: { value: "{n}-" } });
    const pad = screen.getByLabelText("Zero pad");
    fireEvent.change(pad, { target: { value: "1000000000" } });
    expect(pad).toHaveValue(4);
    expect(screen.getByTestId("find-replace-preview")).toHaveTextContent("→ 0001-Solaris");
  });

  it("numbers from zero, and never from below it", () => {
    renderReplace();
    fireEvent.change(screen.getByLabelText("Prefix"), { target: { value: "{n}-" } });
    const start = screen.getByLabelText("Start at");
    const first = () => screen.getByTestId("find-replace-preview").textContent;
    for (const value of ["0", "-3"]) {
      fireEvent.change(start, { target: { value: "5" } });
      expect(first()).toMatch(/→ 0*5-Solaris/);
      fireEvent.change(start, { target: { value } });
      expect(first()).toMatch(/→ 0+-Solaris/);
    }
  });

  it("takes focus, keeps Tab inside, and gives focus back on Escape", async () => {
    const user = userEvent.setup();
    function Host() {
      const [open, setOpen] = useState(false);
      return (
        <>
          <button type="button" onClick={() => setOpen(true)}>
            Opener
          </button>
          <TemplateBuilderDrawer
            open={open}
            onClose={() => setOpen(false)}
            selectedItems={ITEMS}
            fileManagementSpec={SPEC}
            onPreviewOrganize={vi.fn()}
            onApplyParse={vi.fn()}
            onPreviewFindReplace={vi.fn()}
          />
        </>
      );
    }
    render(<Host />);
    const opener = screen.getByRole("button", { name: "Opener" });
    await user.click(opener);
    const drawer = await screen.findByRole("dialog", { name: "Template and batch rename drawer" });
    await waitFor(() => expect(drawer).toContainElement(document.activeElement as HTMLElement));
    for (let i = 0; i < 25; i += 1) {
      await user.tab();
      expect(opener).not.toHaveFocus();
    }
    await user.keyboard("{Escape}");
    await waitFor(() => expect(drawer).not.toBeInTheDocument());
    await waitFor(() => expect(opener).toHaveFocus());
  });
});
