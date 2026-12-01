import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { Input } from "@/components/ui/input";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { I18nProvider } from "@/lib/i18n";
import {
  ControlRow,
  DataTable,
  EmptyState,
  ErrorLine,
  ErrorState,
  Fieldset,
  ManageField,
  ManageInlineForm,
  ManageSection,
  ManageTable,
  StatusBadge,
  StatusChip,
} from ".";

function renderKit(node: React.ReactNode) {
  return render(<I18nProvider>{node}</I18nProvider>);
}

describe("Beamfall Workbench kit", () => {
  it("renders Manage panels, forms, tables, and status badges with stable hooks", () => {
    renderKit(
      <ManageSection
        title="Libraries"
        lead="Library roots"
        actions={<StatusBadge state="green">healthy</StatusBadge>}
      >
        <ManageInlineForm className="border-t pt-3">
          <ManageField id="library-title" label="Title">
            <Input id="library-title" />
          </ManageField>
        </ManageInlineForm>
        <ManageTable>
          <TableHeader>
            <TableRow>
              <TableHead>Title</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            <TableRow>
              <TableCell>Home Movies</TableCell>
            </TableRow>
          </TableBody>
        </ManageTable>
      </ManageSection>,
    );

    expect(screen.getByText("Libraries")).toHaveClass("manage-section-title");
    expect(screen.getByText("healthy")).toHaveAttribute("data-state", "green");
    expect(screen.getByLabelText("Title")).toBeVisible();
    expect(screen.getByRole("table")).toHaveClass("manage-table");
    expect(screen.getByText("Home Movies")).toBeVisible();
  });

  it("renders Console state, table, and fieldset components", () => {
    renderKit(
      <>
        <StatusChip tone="amber">queued</StatusChip>
        <DataTable columns={[{ key: "name", label: "Name" }]}>
          <TableRow>
            <TableCell>Worker</TableCell>
          </TableRow>
        </DataTable>
        <Fieldset title="consoleConfigHeading">
          <ControlRow label="consoleConfigBackgroundWorkers" control={<span>2</span>} />
        </Fieldset>
        <EmptyState message="none" />
        <ErrorState message="requestFailed" />
      </>,
    );

    expect(screen.getByText("queued")).toHaveClass("is-amber");
    expect(within(screen.getByRole("table")).getByText("Worker")).toBeVisible();
    expect(screen.getByText("Server configuration")).toHaveClass("console-fieldset-title");
    expect(screen.getByText("Background workers")).toHaveClass("console-control-label");
    expect(screen.getByText("None")).toHaveClass("console-empty-line");
    expect(screen.getByRole("alert")).toHaveTextContent("Request failed.");
  });
});

// CORE-0060 consumer contract: a shared error is never a dead end.
describe("shared error recovery", () => {
  it("always renders an operable recovery action, reloading when the consumer has no retry", () => {
    const reload = vi.fn();
    const original = window.location;
    Object.defineProperty(window, "location", {
      configurable: true,
      value: { ...original, reload },
    });
    try {
      renderKit(<ErrorState message="requestFailed" />);
      const action = screen.getByRole("button", { name: "Reload" });
      fireEvent.click(action);
      expect(reload).toHaveBeenCalledTimes(1);
    } finally {
      Object.defineProperty(window, "location", { configurable: true, value: original });
    }
  });

  it("runs the consumer's retry and announces the error exactly once", () => {
    const onRetry = vi.fn();
    const { rerender } = renderKit(<ErrorState message="requestFailed" onRetry={onRetry} />);
    rerender(
      <I18nProvider>
        <ErrorState message="requestFailed" onRetry={onRetry} />
      </I18nProvider>,
    );
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it("focuses the recovery action once without trapping focus", () => {
    renderKit(
      <>
        <ErrorState message="requestFailed" onRetry={() => {}} focusOnMount />
        <button type="button">next control</button>
      </>,
    );
    const action = screen.getByRole("button", { name: "Try again" });
    expect(action).toHaveFocus();
    const next = screen.getByRole("button", { name: "next control" });
    next.focus();
    expect(next).toHaveFocus();
    expect(action).not.toHaveAttribute("tabindex", "-1");
  });

  it("renders a contextual action in place of the default button", () => {
    renderKit(<ErrorState message="requestFailed" action={<a href="/enroll">Sign in again</a>} />);
    expect(screen.getByRole("link", { name: "Sign in again" })).toBeInTheDocument();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("keeps an inline error a bare line unless it carries its own retry", () => {
    const onRetry = vi.fn();
    const { rerender } = renderKit(<ErrorLine message="Could not save." />);
    expect(screen.getByRole("alert")).toHaveTextContent("Could not save.");
    expect(screen.queryByRole("button")).toBeNull();
    rerender(
      <I18nProvider>
        <ErrorLine message="Could not save." onRetry={onRetry} />
      </I18nProvider>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });
});
