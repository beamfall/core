import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { DECLARED_LOCALE_TAGS } from "@/l10n/locales";
import { setRevealPin } from "@/lib/graphql";
import type { SessionInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { type SessionState, useSession } from "@/lib/session";
import { type Locale, PARTIAL_CATALOGS, STRINGS } from "@/strings";
import { RestrictionsPin } from "./RestrictionsPin";

vi.mock("@/lib/session", () => ({ useSession: vi.fn() }));
vi.mock("@/lib/graphql", () => ({ setRevealPin: vi.fn() }));

const reveal = vi.fn();
const relock = vi.fn();
const refreshSession = vi.fn();

function withSession(revealPinSet: boolean | undefined, revealed: boolean) {
  vi.mocked(useSession).mockReturnValue({
    session: { revealed, revealPinSet } as SessionInfo,
    revealed,
    reveal,
    relock,
    refreshSession,
  } as unknown as SessionState);
}

function renderPage(initialLocale?: Locale, librariesLink = false) {
  return render(
    <I18nProvider initialLocale={initialLocale}>
      <MemoryRouter>
        <RestrictionsPin setting="test.restrictions.pin" librariesLink={librariesLink} />
      </MemoryRouter>
    </I18nProvider>,
  );
}

describe("Restrictions PIN setup (CORE-2463)", () => {
  beforeEach(() => {
    vi.resetAllMocks();
    refreshSession.mockResolvedValue(undefined);
    reveal.mockResolvedValue(true);
  });

  it("explains how to set a PIN instead of asking to unlock when none is set", () => {
    withSession(false, false);
    renderPage();

    expect(screen.getByText(/No Restrictions PIN is set yet/)).toBeInTheDocument();
    expect(screen.getByText(/turn on Restricted for the Library/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Set PIN" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Unlock" })).not.toBeInTheDocument();
  });

  it("refuses two different PINs and sends nothing", async () => {
    const user = userEvent.setup();
    withSession(false, false);
    renderPage();

    await user.type(screen.getByLabelText("New PIN"), "135790");
    await user.type(screen.getByLabelText("Confirm PIN"), "753190");
    await user.click(screen.getByRole("button", { name: "Set PIN" }));

    expect(await screen.findByText("The two PINs don't match.")).toBeInTheDocument();
    expect(setRevealPin).not.toHaveBeenCalled();
  });

  it("sets the PIN, clears the fields and reloads the session", async () => {
    const user = userEvent.setup();
    vi.mocked(setRevealPin).mockResolvedValue({ revealed: false });
    withSession(false, false);
    renderPage();

    await user.type(screen.getByLabelText("New PIN"), "Ab42x7");
    await user.type(screen.getByLabelText("Confirm PIN"), "Ab42x7");
    await user.click(screen.getByRole("button", { name: "Set PIN" }));

    await waitFor(() => expect(setRevealPin).toHaveBeenCalledWith("Ab42x7"));
    expect(await screen.findByRole("status")).toHaveTextContent("PIN saved.");
    expect(refreshSession).toHaveBeenCalled();
    expect(screen.getByLabelText("New PIN")).toHaveValue("");
  });

  it("says when this Profile cannot have a PIN", async () => {
    const user = userEvent.setup();
    vi.mocked(setRevealPin).mockRejectedValue(new Error("profile has no reveal path"));
    withSession(false, false);
    renderPage();

    await user.type(screen.getByLabelText("New PIN"), "135790");
    await user.type(screen.getByLabelText("Confirm PIN"), "135790");
    await user.click(screen.getByRole("button", { name: "Set PIN" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "This profile can't have a Restrictions PIN.",
    );
  });

  it("says who can set the PIN when the server asks for an Admin Session, and keeps the entry", async () => {
    const user = userEvent.setup();
    vi.mocked(setRevealPin).mockRejectedValue(new Error("admin session required"));
    withSession(false, false);
    renderPage();

    await user.type(screen.getByLabelText("New PIN"), "135790");
    await user.type(screen.getByLabelText("Confirm PIN"), "135790");
    await user.click(screen.getByRole("button", { name: "Set PIN" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Only the server owner can set this PIN, after unlocking Server with the admin password.",
    );
    expect(screen.getByLabelText("New PIN")).toHaveValue("135790");
  });

  it("warns about TV-incompatible digits without blocking setup", async () => {
    const user = userEvent.setup();
    withSession(false, false);
    renderPage();
    const warning = /cannot be entered with a TV remote/;
    const pin = screen.getByLabelText("New PIN");

    expect(screen.queryByText(warning)).not.toBeInTheDocument();
    await user.type(pin, "246824");
    expect(screen.queryByText(warning)).not.toBeInTheDocument();
    await user.type(pin, "{Backspace}0");
    expect(screen.getByText(warning)).toBeInTheDocument();
    await user.type(screen.getByLabelText("Confirm PIN"), "246820");
    await user.click(screen.getByRole("button", { name: "Set PIN" }));
    expect(setRevealPin).toHaveBeenCalledWith("246820");
  });

  it.each(DECLARED_LOCALE_TAGS as readonly Locale[])(
    "blocks weak PINs and shows localized guidance (%s)",
    async (locale) => {
      const user = userEvent.setup();
      withSession(false, false);
      renderPage(locale);
      const copy = STRINGS[locale];
      const { pinSetupPolicyHelp, pinSetupKeypad, pinSetupDirectionsHelp } =
        PARTIAL_CATALOGS[locale];
      expect(pinSetupPolicyHelp).toContain("6");
      expect(pinSetupKeypad).toBeTruthy();
      expect(pinSetupDirectionsHelp).toBeTruthy();
      expect(screen.getByRole("button", { name: pinSetupKeypad })).toHaveAttribute(
        "aria-pressed",
        "true",
      );
      const pin = screen.getByLabelText(copy.restrictionsNewPin);
      const confirm = screen.getByLabelText(copy.restrictionsConfirmPin);
      const save = screen.getByRole("button", { name: copy.restrictionsSetPin });

      for (const weakPIN of [
        "2468",
        "13579",
        "aaaaaa",
        "111111",
        "123456",
        "987654",
        "١٢٣٤٥٦",
        "a!2c56",
      ]) {
        fireEvent.change(pin, { target: { value: weakPIN } });
        fireEvent.change(confirm, { target: { value: weakPIN } });
        expect(save).toBeDisabled();
        expect(pin).toHaveAttribute("aria-invalid", "true");
        expect(confirm).toHaveAttribute("aria-invalid", "true");
      }
      expect(setRevealPin).not.toHaveBeenCalled();
      expect(pin).toHaveAccessibleDescription(pinSetupPolicyHelp);
      expect(confirm).toHaveAccessibleDescription(pinSetupPolicyHelp);
      await user.click(screen.getByRole("button", { name: copy.pinSetupDirections }));
      expect(
        screen.getByRole("group", { name: copy.restrictionsNewPin }),
      ).toHaveAccessibleDescription(pinSetupDirectionsHelp);
    },
  );

  it("localizes the TV warning and direction setup instructions", async () => {
    const user = userEvent.setup();
    withSession(false, false);
    renderPage("fr");

    const pin = screen.getByLabelText("Nouveau PIN");
    await user.type(pin, "Ab42x7");
    expect(pin).toHaveAccessibleDescription(/Ce PIN ne peut pas être saisi avec une télécommande/);
    await user.click(screen.getByRole("button", { name: "Directions" }));
    const directions = screen.getByRole("group", { name: "Nouveau PIN" });
    expect(directions).toHaveAccessibleDescription(/Saisissez au moins 6 directions/);
    expect(within(directions).getByRole("button", { name: "Haut" })).toHaveFocus();
  });

  it("saves six arrows as keypad digits and accepts the same PIN typed as digits", async () => {
    const user = userEvent.setup();
    let storedPin: string | undefined;
    vi.mocked(setRevealPin).mockImplementation(async (pin) => {
      storedPin = pin;
      return { revealed: false };
    });
    reveal.mockImplementation(async (pin) => pin === storedPin);
    withSession(false, false);
    const { unmount } = renderPage();

    expect(screen.getByText(/Swipes are easier/)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Directions" }));
    expect(screen.getByText(/Use at least 6 steps/)).toBeInTheDocument();
    const pin = within(screen.getByRole("group", { name: "New PIN" }));
    const confirm = within(screen.getByRole("group", { name: "Confirm PIN" }));
    const save = screen.getByRole("button", { name: "Set PIN" });

    await user.keyboard("{ArrowUp}{ArrowLeft}{ArrowRight}{ArrowDown}{ArrowUp}");
    for (const direction of ["Up", "Left", "Right", "Down", "Up"]) {
      await user.click(confirm.getByRole("button", { name: direction }));
    }
    expect(pin.getByText("↑←→↓↑")).toBeInTheDocument();
    expect(save).toBeDisabled();
    expect(setRevealPin).not.toHaveBeenCalled();
    // Each field announces its own step count politely (CORE-2943).
    expect(pin.getByText("Steps entered: 5")).toHaveAttribute("aria-live", "polite");
    expect(confirm.getByText("Steps entered: 5")).toBeInTheDocument();

    await user.click(pin.getByRole("button", { name: "Left" }));
    expect(save).toBeDisabled();
    await user.click(confirm.getByRole("button", { name: "Right" }));
    await user.click(save);
    expect(screen.getByRole("alert")).toHaveTextContent("The two PINs don't match.");
    expect(setRevealPin).not.toHaveBeenCalled();

    await user.click(confirm.getByRole("button", { name: "Remove last step" }));
    expect(confirm.getByText("Steps entered: 5")).toBeInTheDocument();
    expect(pin.getByText("Steps entered: 6")).toBeInTheDocument();
    await user.click(confirm.getByRole("button", { name: "Left" }));
    expect(pin.getByText("↑←→↓↑←")).toBeInTheDocument();
    expect(confirm.getByText("↑←→↓↑←")).toBeInTheDocument();
    await user.click(save);
    expect(setRevealPin).toHaveBeenCalledWith("246824");
    expect(await screen.findByRole("status")).toHaveTextContent("PIN saved.");
    expect(screen.queryByText("↑←→↓↑←")).not.toBeInTheDocument();

    unmount();
    withSession(true, false);
    renderPage();
    await user.type(screen.getByLabelText("PIN"), "246824");
    await user.click(screen.getByRole("button", { name: "Unlock" }));
    expect(reveal).toHaveBeenCalledWith(storedPin);
    await expect(reveal.mock.results[0].value).resolves.toBe(true);
  });

  it("keeps the unlock field when a PIN is set, and when the server does not say", () => {
    for (const pinSet of [true, undefined]) {
      withSession(pinSet, false);
      const { unmount } = renderPage();
      expect(screen.getByRole("button", { name: "Unlock" })).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Set PIN" })).not.toBeInTheDocument();
      unmount();
    }
  });

  it("links to Library setup only where the host says the reader can open it", () => {
    withSession(true, true);
    renderPage();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
  });

  it.each([
    [false, false],
    [true, false],
    [true, true],
  ])("carries its settings anchor once (PIN set %s, unlocked %s)", (pinSet, revealed) => {
    withSession(pinSet, revealed);
    const { container } = renderPage();
    expect(container.querySelectorAll('[data-setting="test.restrictions.pin"]')).toHaveLength(1);
  });

  it("changes the PIN once unlocked and points to Console Libraries", async () => {
    const user = userEvent.setup();
    vi.mocked(setRevealPin).mockResolvedValue({ revealed: true });
    withSession(true, true);
    renderPage(undefined, true);

    expect(screen.getByRole("link", { name: /Choose restricted Libraries/ })).toHaveAttribute(
      "href",
      "/console/libraries",
    );
    await user.click(screen.getByRole("button", { name: "Change PIN" }));
    await user.type(screen.getByLabelText("New PIN"), "978624");
    await user.type(screen.getByLabelText("Confirm PIN"), "978624");
    await user.click(screen.getByRole("button", { name: "Change PIN" }));

    await waitFor(() => expect(setRevealPin).toHaveBeenCalledWith("978624"));
    expect(await screen.findByRole("status")).toHaveTextContent("PIN saved.");
    expect(screen.queryByLabelText("New PIN")).not.toBeInTheDocument();
  });
});
