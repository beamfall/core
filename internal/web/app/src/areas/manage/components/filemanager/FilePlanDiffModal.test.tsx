import "@testing-library/jest-dom/vitest";
import { fireEvent, render as renderBare, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import type { FilePlanPreviewInfo } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { FilePlanDiffModal } from "./FilePlanDiffModal";

const PLAN_WITH_CONFLICT: FilePlanPreviewInfo = {
  planHash: "sha256:abc123",
  kind: "organize",
  libraryID: "lib-1",
  collisionPolicy: "fail",
  hasConflicts: true,
  summary: {
    totalActions: 2,
    moveCount: 2,
    renameCount: 0,
    tagWriteCount: 1,
    sidecarCount: 3,
    conflictCount: 1,
  },
  actions: [
    {
      id: "act-1",
      mediaID: "m-1",
      kind: "move",
      oldPath: "/media/Inbox/Solaris.mkv",
      newPath: "/media/Solaris (1972)/Solaris (1972).mkv",
      sidecarCount: 2,
      tagDiffs: [{ field: "title", oldValue: "solaris", newValue: "Solaris" }],
      conflict: false,
    },
    {
      id: "act-2",
      mediaID: "m-2",
      kind: "move",
      oldPath: "/media/Inbox/Stalker.mkv",
      newPath: "/media/Stalker (1979)/Stalker (1979).mkv",
      sidecarCount: 1,
      conflict: true,
      conflictReason: "Destination already exists",
    },
  ],
};

const render = (ui: ReactElement) => renderBare(ui, { wrapper: I18nProvider });

describe("FilePlanDiffModal", () => {
  it("names every file a row sends to the trash", () => {
    const [move] = PLAN_WITH_CONFLICT.actions;
    render(
      <FilePlanDiffModal
        open
        onOpenChange={vi.fn()}
        plan={{
          ...PLAN_WITH_CONFLICT,
          hasConflicts: false,
          actions: [
            { ...move, trashedPaths: [move.newPath] },
            { ...move, id: "act-2", sidecarCount: 0 },
            {
              id: "act-3",
              kind: "trash",
              oldPath: "/media/Old.mkv",
              newPath: "",
              sidecars: ["/media/Old.srt"],
              trashedPaths: ["/media/Old.mkv", "/media/Old.srt"],
              conflict: false,
            },
          ],
        }}
        collisionPolicy="trash-existing"
        onApply={vi.fn()}
      />,
    );
    expect(screen.getByTestId("plan-action-act-1")).toHaveTextContent(
      `Goes to the trash: ${move.newPath}`,
    );
    expect(screen.getByTestId("plan-action-act-2")).not.toHaveTextContent("trash");
    expect(screen.getByTestId("plan-action-act-3")).toHaveTextContent(
      "Goes to the trash: /media/Old.mkvGoes to the trash: /media/Old.srt",
    );
  });

  it("blocks a move with a plan-level companion conflict", () => {
    render(
      <FilePlanDiffModal
        open
        onOpenChange={vi.fn()}
        plan={{ ...PLAN_WITH_CONFLICT, kind: "move", actions: [PLAN_WITH_CONFLICT.actions[0]] }}
        collisionPolicy="fail"
        onApply={vi.fn()}
      />,
    );
    expect(screen.getByRole("button", { name: "Apply (1)" })).toBeDisabled();
    expect(screen.queryByText("Collision policy")).not.toBeInTheDocument();
  });

  it("disables Apply while unresolved conflicts exist and enables Apply once conflicting row is excluded", () => {
    const onApply = vi.fn();
    render(
      <FilePlanDiffModal
        open
        onOpenChange={vi.fn()}
        plan={PLAN_WITH_CONFLICT}
        expectedPlanHash="sha256:abc123"
        collisionPolicy="fail"
        onCollisionPolicyChange={vi.fn()}
        onApply={onApply}
      />,
    );

    expect(screen.getByTestId("plan-sidecar-count")).toHaveTextContent("3 atomic sidecars");
    expect(screen.getByTestId("plan-conflict-count")).toHaveTextContent("1 conflict");
    expect(screen.getByText(/solaris/)).toBeInTheDocument();

    const applyBtn = screen.getByRole("button", { name: /Apply \(2\)/i });
    expect(applyBtn).toBeDisabled();

    // Exclude the conflicting row
    fireEvent.click(screen.getByRole("checkbox", { name: "Include action act-2" }));

    const enabledApplyBtn = screen.getByRole("button", { name: /Apply \(1\)/i });
    expect(enabledApplyBtn).toBeEnabled();
    expect(screen.getByTestId("plan-sidecar-count")).toHaveTextContent("2 atomic sidecars");

    fireEvent.click(enabledApplyBtn);
    expect(onApply).toHaveBeenCalledWith({
      planHash: "sha256:abc123",
      excludedActionIDs: ["act-2"],
      collisionPolicy: "fail",
    });
  });

  it("disables Apply when planHash does not match expectedPlanHash", () => {
    const cleanPlan: FilePlanPreviewInfo = {
      ...PLAN_WITH_CONFLICT,
      hasConflicts: false,
      actions: [PLAN_WITH_CONFLICT.actions[0]],
    };
    render(
      <FilePlanDiffModal
        open
        onOpenChange={vi.fn()}
        plan={cleanPlan}
        expectedPlanHash="sha256:different-hash"
        collisionPolicy="fail"
        onCollisionPolicyChange={vi.fn()}
        onApply={vi.fn()}
      />,
    );

    expect(screen.getByTestId("plan-hash-mismatch")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Apply \(1\)/i })).toBeDisabled();
  });

  it("lists skipped items without offering them as changes", () => {
    const skip = {
      id: "act-1",
      mediaID: "m-9",
      kind: "skip",
      oldPath: "/media/Inbox/Episode.mkv",
      newPath: "/media/Inbox/Episode.mkv",
      conflict: false,
      conflictReason: "it keeps its current name",
    };
    const onApply = vi.fn();
    const { rerender } = render(
      <FilePlanDiffModal
        open
        onOpenChange={vi.fn()}
        plan={{ ...PLAN_WITH_CONFLICT, hasConflicts: false, actions: [skip] }}
        collisionPolicy="fail"
        onApply={onApply}
      />,
    );
    expect(screen.getByTestId("plan-skip-count")).toHaveTextContent("1 skipped");
    expect(screen.getByText("it keeps its current name")).toBeInTheDocument();
    expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Apply (0)" })).toBeDisabled();

    rerender(
      <FilePlanDiffModal
        open
        onOpenChange={vi.fn()}
        plan={{
          ...PLAN_WITH_CONFLICT,
          hasConflicts: false,
          actions: [{ ...PLAN_WITH_CONFLICT.actions[0], id: "act-0" }, skip],
        }}
        collisionPolicy="fail"
        onApply={onApply}
      />,
    );
    expect(screen.getByRole("button", { name: "Apply (1)" })).toBeEnabled();
    expect(screen.getAllByRole("checkbox")).toHaveLength(1);
  });
});
