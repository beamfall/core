import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { expectNoAxeViolations } from "@/test/axe";
import {
  DetailHeroLayout,
  FormField,
  InlineAlert,
  PageContainer,
  PageHeader,
  SettingRow,
  StateView,
} from "./index";

afterEach(cleanup);

describe("PageContainer", () => {
  it.each([
    ["narrow", "max-w-2xl"],
    ["medium", "max-w-4xl"],
    ["wide", "max-w-7xl"],
    ["full", "w-full"],
  ] as const)("applies %s width class (%s) and unified spacing", (width, expectedClass) => {
    const { container } = render(
      <PageContainer width={width} className="custom-extra">
        <span>Body</span>
      </PageContainer>,
    );
    const el = container.firstElementChild as HTMLElement;
    expect(el).toHaveClass("mx-auto", "flex", "w-full", "flex-col", "gap-6", expectedClass);
    expect(el).toHaveClass("custom-extra");
  });
});

describe("PageHeader", () => {
  it("renders title, subtitle, back button, and actions slots", async () => {
    const onBack = vi.fn();
    const user = userEvent.setup();
    const { container } = render(
      <PageHeader
        back={{ label: "Back", onClick: onBack }}
        title="Collections"
        subtitle="Curated groups for your household."
        actions={<Button size="sm">New</Button>}
      />,
    );

    const heading = screen.getByRole("heading", { level: 1, name: "Collections" });
    expect(heading).toHaveClass("bf-page-title");

    const subtitle = screen.getByText("Curated groups for your household.");
    expect(subtitle.tagName).toBe("P");
    expect(subtitle).toHaveClass("bf-lead", "max-w-2xl");

    await user.click(screen.getByRole("button", { name: "Back" }));
    expect(onBack).toHaveBeenCalledOnce();

    expect(screen.getByRole("button", { name: "New" })).toBeInTheDocument();
    expect(container.querySelector('[data-slot="page-header-actions"]')?.parentElement).toHaveClass(
      "flex-col",
      "sm:flex-row",
    );
    await expectNoAxeViolations(container);
  });

  it("renders a router link when back uses `to`", () => {
    render(
      <MemoryRouter>
        <PageHeader back={{ label: "Collections", to: "/collections" }} title="Weekend set" />
      </MemoryRouter>,
    );
    expect(screen.getByRole("link", { name: "Collections" })).toHaveAttribute(
      "href",
      "/collections",
    );
  });
});

describe("StateView", () => {
  it("uses role=alert on error and invokes retry handler", async () => {
    const onRetry = vi.fn();
    const user = userEvent.setup();
    const { container } = render(
      <StateView
        kind="error"
        title="Could not load items"
        description="Check your connection and try again."
        onRetry={onRetry}
        retryLabel="Retry"
      />,
    );

    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("Could not load items");
    expect(alert).toHaveTextContent("Check your connection and try again.");
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(onRetry).toHaveBeenCalledOnce();
    await expectNoAxeViolations(container);
  });

  it.each(["empty", "missing"] as const)("uses role=status on %s", (kind) => {
    render(
      <StateView
        kind={kind}
        title={kind === "empty" ? "Nothing here" : "Not found"}
        action={<Button variant="outline">Browse</Button>}
      />,
    );
    const status = screen.getByRole("status");
    expect(status).toHaveTextContent(kind === "empty" ? "Nothing here" : "Not found");
    expect(screen.getByRole("button", { name: "Browse" })).toBeInTheDocument();
  });
});

describe("InlineAlert", () => {
  it.each([
    ["danger", "alert"],
    ["warning", "alert"],
    ["info", "status"],
    ["success", "status"],
  ] as const)("renders %s tone with role=%s and text-sm", async (tone, expectedRole) => {
    const { container } = render(<InlineAlert tone={tone}>Message for {tone}</InlineAlert>);
    const node = screen.getByRole(expectedRole);
    expect(node).toHaveTextContent(`Message for ${tone}`);
    expect(node).toHaveClass("text-sm");
    expect(node).toHaveAttribute("data-tone", tone);
    await expectNoAxeViolations(container);
  });
});

describe("SettingRow", () => {
  it("wires title, description, htmlFor, and control slot", async () => {
    const { container } = render(
      <SettingRow
        htmlFor="auto-skip"
        title="Skip intros"
        description="Automatically jump past opening credits."
        control={<Switch id="auto-skip" />}
      />,
    );
    expect(screen.getByRole("switch", { name: "Skip intros" })).toBeInTheDocument();
    expect(screen.getByText("Automatically jump past opening credits.")).toBeInTheDocument();
    await expectNoAxeViolations(container);
  });
});

describe("FormField", () => {
  it("wires label htmlFor, hint, and InlineAlert error", async () => {
    const { container } = render(
      <FormField label="Collection name" hint="Up to 200 characters" error="Name is required">
        <Input />
      </FormField>,
    );
    const input = screen.getByLabelText("Collection name");
    expect(input).toHaveAttribute("aria-invalid", "true");
    expect(input.getAttribute("aria-describedby")).toBeTruthy();
    expect(screen.getByText("Up to 200 characters")).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("Name is required");
    await expectNoAxeViolations(container);
  });
});

describe("DetailHeroLayout", () => {
  it("renders back button, artwork preserving .bf-detail-poster, title, meta, body, and actions", async () => {
    const onBack = vi.fn();
    const user = userEvent.setup();
    const { container } = render(
      <DetailHeroLayout
        back={{ label: "Back", onClick: onBack }}
        artwork={<div className="bf-detail-poster">Poster</div>}
        title="Orbital Horizon"
        titleId="hero-title"
        meta={<span>2026</span>}
        body={<p>Summary text</p>}
        actions={<Button>Play</Button>}
      />,
    );

    const stage = container.querySelector(".bf-detail-stage");
    expect(stage?.querySelector(":scope > .bf-detail-back")).not.toBeNull();
    expect(stage?.querySelector(".bf-detail-poster")).not.toBeNull();
    expect(screen.getByRole("heading", { level: 1, name: "Orbital Horizon" })).toHaveAttribute(
      "id",
      "hero-title",
    );
    expect(screen.getByText("2026")).toBeInTheDocument();
    expect(screen.getByText("Summary text")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Back" }));
    expect(onBack).toHaveBeenCalledOnce();
    await expectNoAxeViolations(container);
  });
});
