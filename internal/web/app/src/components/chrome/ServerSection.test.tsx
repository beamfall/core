import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it } from "vitest";
import { setExpectedProfile } from "@/lib/api";
import { ServerSection } from "./ServerSection";

afterEach(() => {
  cleanup();
  setExpectedProfile();
  localStorage.clear();
});
it("keeps independent profile-specific disclosures while preserving compact navigation", () => {
  function sections(compact = false) {
    return (
      <>
        {["Home", "Other"].map((label) => (
          <ServerSection key={label} compact={compact} serverID={label} label={label}>
            <a href={"/" + label}>{label} link</a>
          </ServerSection>
        ))}
      </>
    );
  }
  setExpectedProfile("one");
  const { rerender } = render(sections());
  const button = screen.getByRole("button", { name: "Other" });
  fireEvent.click(button);
  expect(button).toHaveAttribute("aria-expanded", "false");
  expect(screen.queryByRole("link", { name: "Other link" })).toBeNull();
  expect(screen.getByRole("link", { name: "Home link" })).toBeVisible();
  rerender(sections(true));
  expect(screen.getByRole("link", { name: "Other link" })).toBeVisible();
  expect(screen.queryByRole("button")).toBeNull();
  rerender(sections());
  expect(screen.queryByRole("link", { name: "Other link" })).toBeNull();
  setExpectedProfile("two");
  rerender(sections());
  expect(screen.getByRole("link", { name: "Other link" })).toBeVisible();
  cleanup();
  setExpectedProfile("one");
  render(sections());
  expect(screen.queryByRole("link", { name: "Other link" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Other" }));
  expect(screen.getByRole("link", { name: "Other link" })).toBeVisible();
});
