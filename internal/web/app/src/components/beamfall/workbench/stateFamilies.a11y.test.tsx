import "@testing-library/jest-dom/vitest";
import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { TableBody, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { I18nProvider } from "@/lib/i18n";
import { expectNoAxeViolations, expectNoPositiveTabindex } from "@/test/axe";
import { EmptyLine, EmptyState, ErrorLine, ErrorState, ManageTable, TableSkeletonRows } from ".";

// GCR-039-C / ADR-0101 state-families board §6: every shared state-family
// primitive is announced with its meaning, never traps focus, and passes the
// ADR-0100 axe ruleset. No-access has no primitive of its own (§8): it renders
// through EmptyState/EmptyLine, so the Empty assertions cover it too.

function renderKit(node: React.ReactNode) {
  return render(<I18nProvider>{node}</I18nProvider>);
}

function loadingTable() {
  return renderKit(
    <ManageTable>
      <TableHeader>
        <TableRow>
          <TableHead>Name</TableHead>
          <TableHead>Kind</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        <TableSkeletonRows columns={2} rows={3} />
      </TableBody>
    </ManageTable>,
  );
}

describe("state families: Loading", () => {
  it("announces loading to assistive technology while the table hydrates", () => {
    loadingTable();
    const status = screen.getByRole("status");
    expect(status).toHaveTextContent("Loading...");
  });

  it("keeps skeleton placeholders out of the focus order and the accessibility tree", async () => {
    const { container } = loadingTable();
    const skeletons = container.querySelectorAll('[data-slot="skeleton"]');
    expect(skeletons.length).toBe(6);
    for (const skeleton of skeletons) {
      expect(skeleton.closest('[aria-hidden="true"]')).not.toBeNull();
      expect(skeleton).not.toHaveAttribute("tabindex");
    }
    expectNoPositiveTabindex(container);
    await expectNoAxeViolations(container);
  });
});

describe("state families: Empty (and No-access, which renders as Empty)", () => {
  it("states the empty sentence calmly, without an alert", async () => {
    const { container } = renderKit(<EmptyState message="consoleNeedsAttentionEmpty" />);
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByText("Nothing needs attention.")).toBeVisible();
    await expectNoAxeViolations(container);
  });

  it("renders a caller sentence through EmptyLine without an alert", async () => {
    const { container } = renderKit(<EmptyLine message="No results." />);
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByText("No results.")).toBeVisible();
    await expectNoAxeViolations(container);
  });
});

describe("state families: Error", () => {
  it("announces a localized failure as an alert", async () => {
    const { container } = renderKit(<ErrorState message="couldNotReachServer" />);
    expect(screen.getByRole("alert")).toHaveTextContent("Could not reach the server.");
    await expectNoAxeViolations(container);
  });

  it("announces a caller failure line and renders nothing without one", async () => {
    const { container, rerender } = renderKit(<ErrorLine message="Couldn't load this." />);
    expect(within(container).getByRole("alert")).toHaveTextContent("Couldn't load this.");
    await expectNoAxeViolations(container);
    rerender(
      <I18nProvider>
        <ErrorLine message="" />
      </I18nProvider>,
    );
    expect(within(container).queryByRole("alert")).toBeNull();
  });
});
