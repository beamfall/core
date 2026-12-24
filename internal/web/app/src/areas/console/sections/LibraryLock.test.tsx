import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  type EncryptedLibraryStatus,
  enrollLibraryPin,
  fetchEncryptedLibraryStatus,
  removeLibraryPin,
  sealEncryptedLibrary,
  unlockLibraryWithPin,
  unsealEncryptedLibrary,
} from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { LibraryLock } from "./LibraryLock";

vi.mock("@/lib/graphql", () => ({
  enrollLibraryPin: vi.fn(),
  fetchEncryptedLibraryStatus: vi.fn(),
  removeLibraryPin: vi.fn(),
  sealEncryptedLibrary: vi.fn(),
  unlockLibraryWithPin: vi.fn(),
  unsealEncryptedLibrary: vi.fn(),
}));

const base: EncryptedLibraryStatus = {
  libraryID: "lib-1",
  provisioned: true,
  sealed: true,
  unsealMode: "passphrase",
};
const armed: EncryptedLibraryStatus = {
  ...base,
  pinEnrolled: true,
  pinArmed: true,
  pinAttemptsRemaining: 5,
};
const unlocked: EncryptedLibraryStatus = { ...base, sealed: false };

function renderLock() {
  render(
    <I18nProvider>
      <LibraryLock libraryID="lib-1" />
    </I18nProvider>,
  );
}

describe("LibraryLock (CORE-3837)", () => {
  beforeEach(() => vi.clearAllMocks());

  it("renders nothing for a library that is not encrypted", async () => {
    vi.mocked(fetchEncryptedLibraryStatus).mockResolvedValue({ ...base, provisioned: false });
    const { container } = render(
      <I18nProvider>
        <LibraryLock libraryID="lib-1" />
      </I18nProvider>,
    );
    await waitFor(() => expect(fetchEncryptedLibraryStatus).toHaveBeenCalled());
    expect(container).toBeEmptyDOMElement();
  });

  it("unlocks with the PIN when the server can take it", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchEncryptedLibraryStatus).mockResolvedValue(armed);
    vi.mocked(unlockLibraryWithPin).mockResolvedValue({ ...armed, sealed: false });
    renderLock();

    await user.type(await screen.findByLabelText("PIN"), "246810");
    await user.click(screen.getByRole("button", { name: "Unlock" }));

    expect(unlockLibraryWithPin).toHaveBeenCalledWith("lib-1", "246810");
    expect(await screen.findByText("Unlocked")).toBeInTheDocument();
  });

  it("shows the tries left after a wrong PIN", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchEncryptedLibraryStatus).mockResolvedValue(armed);
    vi.mocked(unlockLibraryWithPin).mockRejectedValue(
      new Error("incorrect PIN; 3 attempts remaining"),
    );
    renderLock();

    await user.type(await screen.findByLabelText("PIN"), "111111");
    await user.click(screen.getByRole("button", { name: "Unlock" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Wrong PIN. 3 tries left.");
  });

  it("keeps the reason on screen when the status cannot be read again", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchEncryptedLibraryStatus)
      .mockResolvedValueOnce(armed)
      .mockRejectedValue(new Error("offline"));
    vi.mocked(unlockLibraryWithPin).mockRejectedValue(new Error("offline"));
    renderLock();

    const field = await screen.findByLabelText("PIN");
    await user.type(field, "111111");
    await user.click(screen.getByRole("button", { name: "Unlock" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("offline");
    expect(field).toHaveValue("");
    await waitFor(() => expect(field).toHaveFocus());
  });

  it("starts the passphrase hidden and without the PIN's error", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchEncryptedLibraryStatus).mockResolvedValue(armed);
    vi.mocked(unlockLibraryWithPin).mockRejectedValue(
      new Error("incorrect PIN; 3 attempts remaining"),
    );
    renderLock();

    await user.click(await screen.findByRole("button", { name: "Show PIN" }));
    await user.type(screen.getByLabelText("PIN"), "111111");
    await user.click(screen.getByRole("button", { name: "Unlock" }));
    await screen.findByRole("alert");
    await user.click(screen.getByRole("button", { name: "Use passphrase instead" }));

    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.getByLabelText("Passphrase")).toHaveAttribute("type", "password");
  });

  it("clears a refused passphrase, and its error when the PIN form closes", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchEncryptedLibraryStatus).mockResolvedValue(unlocked);
    vi.mocked(enrollLibraryPin).mockRejectedValue(new Error("incorrect passphrase"));
    renderLock();

    await user.click(await screen.findByRole("button", { name: "Set a PIN" }));
    await user.type(screen.getByLabelText("PIN"), "246810");
    await user.type(screen.getByLabelText("Confirm PIN"), "246810");
    const passphrase = screen.getByLabelText("Current passphrase");
    await user.type(passphrase, "wrong");
    await user.click(screen.getByRole("button", { name: "Save PIN" }));

    expect(await screen.findByRole("alert")).toBeInTheDocument();
    await waitFor(() => expect(passphrase).toHaveFocus());
    expect(passphrase).toHaveValue("");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("asks for the passphrase when the PIN is not armed", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchEncryptedLibraryStatus).mockResolvedValue({ ...armed, pinArmed: false });
    vi.mocked(unsealEncryptedLibrary).mockResolvedValue(unlocked);
    renderLock();

    expect(await screen.findByText(/The server restarted/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Use PIN instead" })).not.toBeInTheDocument();
    await user.type(screen.getByLabelText("Passphrase"), "operator passphrase");
    await user.click(screen.getByRole("button", { name: "Unlock" }));

    expect(unsealEncryptedLibrary).toHaveBeenCalledWith("lib-1", "operator passphrase");
  });

  it("sets a PIN only when both entries match and are 6 to 12 digits", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchEncryptedLibraryStatus).mockResolvedValue(unlocked);
    vi.mocked(enrollLibraryPin).mockResolvedValue({
      ...unlocked,
      pinEnrolled: true,
      pinArmed: true,
    });
    renderLock();

    await user.click(await screen.findByRole("button", { name: "Set a PIN" }));
    for (const label of ["PIN", "Confirm PIN"]) {
      const field = screen.getByLabelText(label);
      expect(field).toHaveAttribute("autocomplete", "off");
      expect(field).toHaveAttribute("inputmode", "numeric");
      expect(field).toHaveAttribute("data-1p-ignore");
      expect(field).toHaveAttribute("data-lpignore", "true");
    }
    await user.type(screen.getByLabelText("Current passphrase"), "operator passphrase");
    await user.type(screen.getByLabelText("PIN"), "12345");
    await user.type(screen.getByLabelText("Confirm PIN"), "12345");
    await user.click(screen.getByRole("button", { name: "Save PIN" }));
    expect(screen.getByRole("alert")).toHaveTextContent("Use 6 to 12 digits.");

    await user.type(screen.getByLabelText("PIN"), "6");
    await user.type(screen.getByLabelText("Confirm PIN"), "7");
    await user.click(screen.getByRole("button", { name: "Save PIN" }));
    expect(screen.getByRole("alert")).toHaveTextContent("The PINs don’t match.");
    expect(enrollLibraryPin).not.toHaveBeenCalled();

    await user.clear(screen.getByLabelText("Confirm PIN"));
    await user.type(screen.getByLabelText("Confirm PIN"), "123456");
    await user.click(screen.getByRole("button", { name: "Save PIN" }));

    expect(enrollLibraryPin).toHaveBeenCalledWith("lib-1", "123456", "operator passphrase");
    expect(await screen.findByText("PIN saved.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Change PIN" })).toBeInTheDocument();
  });

  it("offers no PIN for a library that unlocks automatically", async () => {
    vi.mocked(fetchEncryptedLibraryStatus).mockResolvedValue({ ...unlocked, unsealMode: "auto" });
    renderLock();

    expect(await screen.findByRole("button", { name: "Lock now" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Set a PIN" })).not.toBeInTheDocument();
  });

  it("removes the PIN after confirmation and locks the library", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchEncryptedLibraryStatus).mockResolvedValue({
      ...unlocked,
      pinEnrolled: true,
      pinArmed: true,
    });
    vi.mocked(removeLibraryPin).mockResolvedValue(unlocked);
    vi.mocked(sealEncryptedLibrary).mockResolvedValue(base);
    renderLock();

    await user.click(await screen.findByRole("button", { name: "Remove PIN" }));
    await screen.findByRole("alertdialog");
    await user.click(screen.getByRole("button", { name: "Remove PIN" }));
    await waitFor(() => expect(removeLibraryPin).toHaveBeenCalledWith("lib-1"));
    expect(await screen.findByRole("button", { name: "Set a PIN" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Lock now" }));
    expect(await screen.findByText("Locked")).toBeInTheDocument();
  });
});
