import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { expectNoAxeViolations } from "@/test/axe";
import { Segmented } from "./segmented";

afterEach(cleanup);

describe("Segmented", () => {
  const options = [
    { value: "all", label: "All" },
    { value: "active", label: "Active" },
    { value: "archived", label: "Archived" },
  ] as const;

  it("renders a labelled group with aria-pressed and invokes onChange", async () => {
    const onChange = vi.fn();
    const user = userEvent.setup();
    const { container } = render(
      <Segmented label="Filter view" value="all" options={options} onChange={onChange} />,
    );

    expect(screen.getByRole("group", { name: "Filter view" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "All" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByRole("button", { name: "Active" })).toHaveAttribute("aria-pressed", "false");

    await user.click(screen.getByRole("button", { name: "Active" }));
    expect(onChange).toHaveBeenCalledWith("active");
    await expectNoAxeViolations(container);
  });

  it("disables all buttons when disabled is true", () => {
    render(
      <Segmented label="Filter view" value="all" options={options} onChange={vi.fn()} disabled />,
    );
    for (const btn of screen.getAllByRole("button")) {
      expect(btn).toBeDisabled();
    }
  });
});
