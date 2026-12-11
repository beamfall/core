import "@testing-library/jest-dom/vitest";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { ErrorLine, ErrorState } from ".";

// The shared Error contract (state-families §2, CORE-0060): every Error names
// what failed and always carries an operable recovery action.

function renderKit(node: ReactNode) {
  return render(
    <I18nProvider initialLocale="en">
      <MemoryRouter>{node}</MemoryRouter>
    </I18nProvider>,
  );
}

afterEach(() => {
  vi.restoreAllMocks();
});

describe("ErrorState", () => {
  it("offers Reload when the caller passes no retry, so no consumer is a dead end", () => {
    const reload = vi.fn();
    vi.spyOn(window, "location", "get").mockReturnValue({
      ...window.location,
      reload,
    } as Location);
    renderKit(<ErrorState message="requestFailed" />);

    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("Request failed.");
    // The announcement is the cause, not the action labels.
    expect(within(alert).queryByRole("button")).toBeNull();
    const action = screen.getByRole("button", { name: "Reload" });
    expect(action).toBeEnabled();
    fireEvent.click(action);
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it("uses the caller's retry, with a detail line and a way back", () => {
    const onRetry = vi.fn();
    renderKit(
      <ErrorState
        message="couldNotReachServer"
        detail="couldNotReachServerDetail"
        onRetry={onRetry}
        back={{ label: "continueToSignIn", to: "/enroll" }}
      />,
    );

    expect(screen.getByText("Check your connection and try again.")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(onRetry).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("button", { name: "Reload" })).toBeNull();
    expect(screen.getByRole("link", { name: "Continue to sign in" })).toHaveAttribute(
      "href",
      "/enroll",
    );
  });

  it("focuses its message when nothing else holds focus, without adding a tab stop", () => {
    renderKit(<ErrorState message="requestFailed" />);
    const message = screen.getByText("Request failed.");
    expect(message).toHaveFocus();
    expect(message).toHaveAttribute("tabindex", "-1");
  });

  it("never pulls focus away from a control the person is using", () => {
    const { rerender } = renderKit(<input aria-label="search" />);
    const input = screen.getByRole("textbox", { name: "search" });
    act(() => input.focus());
    rerender(
      <I18nProvider initialLocale="en">
        <MemoryRouter>
          <input aria-label="search" />
          <ErrorState message="requestFailed" />
        </MemoryRouter>
      </I18nProvider>,
    );
    expect(screen.getByRole("textbox", { name: "search" })).toHaveFocus();
  });
});

describe("ErrorLine", () => {
  it("renders nothing for an empty message", () => {
    const { container } = renderKit(<ErrorLine message="" />);
    expect(container).toBeEmptyDOMElement();
  });
});
