import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { STRINGS } from "@/strings";
import { PinEntryForm } from "./PinEntryForm";
import { PinSetupForm } from "./PinSetupForm";

const copy = STRINGS.en;

afterEach(cleanup);

describe("PIN entry (CORE-5031)", () => {
  function Harness({ onPin }: { onPin: (pin: string) => void }) {
    const [error, setError] = useState<string | null>(null);
    return (
      <PinEntryForm
        submitLabel="Unlock"
        error={error}
        onSubmitPin={(pin) => {
          onPin(pin);
          setError("Wrong PIN");
        }}
      />
    );
  }

  it("clears and refocuses a refused PIN, with the reason linked to the field", async () => {
    const user = userEvent.setup();
    const onPin = vi.fn();
    render(<Harness onPin={onPin} />, { wrapper: I18nProvider });
    const field = screen.getByLabelText(copy.pin);
    const submit = screen.getByRole("button", { name: "Unlock" });
    expect(submit).toBeDisabled();

    await user.type(field, "0000");
    await user.click(submit);

    expect(onPin).toHaveBeenCalledExactlyOnceWith("0000");
    expect(field).toHaveValue("");
    await waitFor(() => expect(field).toHaveFocus());
    expect(field).toHaveAccessibleDescription("Wrong PIN");
    expect(field).toBeInvalid();
  });

  it("shows and hides what was typed", async () => {
    const user = userEvent.setup();
    render(<Harness onPin={vi.fn()} />, { wrapper: I18nProvider });
    const field = screen.getByLabelText(copy.pin);
    expect(field).toHaveAttribute("type", "password");
    await user.click(screen.getByRole("button", { name: copy.pinShow }));
    expect(field).toHaveAttribute("type", "text");
    await user.click(screen.getByRole("button", { name: copy.pinHide }));
    expect(field).toHaveAttribute("type", "password");
  });
});

describe("PIN setup (CORE-5031)", () => {
  it("takes focus only when a click opened it", () => {
    const form = <PinSetupForm submitLabel="Set PIN" onSave={vi.fn()} onSaved={vi.fn()} />;
    const { unmount } = render(form, { wrapper: I18nProvider });
    expect(screen.getByLabelText(copy.restrictionsNewPin)).not.toHaveFocus();
    unmount();

    render(<PinSetupForm submitLabel="Set PIN" onSave={vi.fn()} onSaved={vi.fn()} focusOnOpen />, {
      wrapper: I18nProvider,
    });
    expect(screen.getByLabelText(copy.restrictionsNewPin)).toHaveFocus();
  });

  it("reports a mismatch before submit and never saves it", async () => {
    const user = userEvent.setup();
    const onSave = vi.fn(async () => {});
    render(<PinSetupForm submitLabel="Set PIN" onSave={onSave} onSaved={vi.fn()} />, {
      wrapper: I18nProvider,
    });
    await user.type(screen.getByLabelText(copy.restrictionsNewPin), "135790");
    const confirm = screen.getByLabelText(copy.restrictionsConfirmPin);
    await user.type(confirm, "13579");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    await user.type(confirm, "8");
    expect(screen.getByRole("alert")).toHaveTextContent(copy.restrictionsPinMismatch);

    await user.click(screen.getByRole("button", { name: "Set PIN" }));
    expect(onSave).not.toHaveBeenCalled();
    expect(confirm).toHaveFocus();
  });

  it("keeps keyboard focus in the directions fields", async () => {
    const user = userEvent.setup();
    render(<PinSetupForm submitLabel="Set PIN" onSave={vi.fn()} onSaved={vi.fn()} />, {
      wrapper: I18nProvider,
    });
    await user.click(screen.getByRole("button", { name: copy.pinSetupDirections }));
    const first = screen.getAllByRole("button", { name: copy.pinDirectionUp })[0];
    await user.click(first);
    await user.click(screen.getAllByRole("button", { name: copy.pinSetupRemoveStep })[0]);
    expect(first).toHaveFocus();

    await user.click(first);
    screen.getAllByRole("button", { name: copy.pinSetupRemoveStep })[0].focus();
    await user.keyboard("{Backspace}");
    expect(first).toHaveFocus();

    // Seven steps, then six others: only submitting can call that a mismatch.
    await user.keyboard("{ArrowUp}{ArrowDown}{ArrowUp}{ArrowDown}{ArrowUp}{ArrowDown}{ArrowUp}");
    const second = screen.getAllByRole("button", { name: copy.pinDirectionUp })[1];
    second.focus();
    await user.keyboard("{ArrowLeft}{ArrowUp}{ArrowLeft}{ArrowUp}{ArrowLeft}{ArrowUp}");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Set PIN" }));
    expect(screen.getByRole("alert")).toHaveTextContent(copy.restrictionsPinMismatch);
    expect(second).toHaveFocus();
  });

  it("keeps both values when the save fails and clears them when it works", async () => {
    const user = userEvent.setup();
    const onSave = vi.fn<(pin: string) => Promise<void>>();
    onSave.mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce();
    const onSaved = vi.fn();
    render(<PinSetupForm submitLabel="Set PIN" onSave={onSave} onSaved={onSaved} />, {
      wrapper: I18nProvider,
    });
    const pin = screen.getByLabelText(copy.restrictionsNewPin);
    const confirm = screen.getByLabelText(copy.restrictionsConfirmPin);
    await user.type(pin, "135790");
    await user.type(confirm, "135790");
    await user.click(screen.getByRole("button", { name: "Set PIN" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(copy.restrictionsPinNotSaved);
    expect(pin).toHaveValue("135790");
    expect(confirm).toHaveValue("135790");
    await waitFor(() => expect(pin).toHaveFocus());

    await user.click(screen.getByRole("button", { name: "Set PIN" }));
    await waitFor(() => expect(onSaved).toHaveBeenCalledOnce());
    expect(pin).toHaveValue("");
    expect(confirm).toHaveValue("");
  });
});
