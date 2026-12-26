import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, postJSON } from "@/lib/api";
import { verifyAdminSession } from "@/lib/graphql";
import { generateGuestPassword, guestLinkAddress } from "@/lib/guestLinks";
import { I18nProvider } from "@/lib/i18n";
import { shareOrigin } from "@/lib/shareAddress";
import { expectNoAxeViolations } from "@/test/axe";
import { GuestLinkDialog } from "./GuestLinkDialog";

vi.mock("@/lib/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  postJSON: vi.fn(),
}));
vi.mock("@/lib/graphql", () => ({ verifyAdminSession: vi.fn() }));
vi.mock("@/lib/shareAddress", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/shareAddress")>()),
  shareOrigin: vi.fn(),
}));

const PASSWORD = /^[a-hjkmnp-z2-9]{5}-[a-hjkmnp-z2-9]{5}-[a-hjkmnp-z2-9]{5}$/;

function renderDialog(target: { mediaID: string } | { entityID: string } = { mediaID: "m-1" }) {
  const onClose = vi.fn();
  render(
    <I18nProvider initialLocale="en">
      <GuestLinkDialog target={target} title="Sample Film" onClose={onClose} />
    </I18nProvider>,
  );
  return onClose;
}

const create = () => userEvent.click(screen.getByRole("button", { name: "Create link" }));

beforeEach(() => {
  vi.mocked(postJSON).mockReset().mockResolvedValue({ link: {}, path: "/web/guest/tok" });
  vi.mocked(shareOrigin).mockReset().mockResolvedValue("https://media.example.com");
  vi.mocked(verifyAdminSession).mockReset();
});

describe("GuestLinkDialog", () => {
  it("starts with a strong password, 48 hours and one viewer", async () => {
    renderDialog();
    const password = screen.getByLabelText<HTMLInputElement>("Password").value;
    expect(password).toMatch(PASSWORD);
    expect(generateGuestPassword()).not.toBe(password);
    expect(screen.getByLabelText("Link ends after")).toHaveDisplayValue("48 hours");
    expect(screen.getByLabelText("Viewers at once")).toHaveDisplayValue("1");
    await expectNoAxeViolations(document.body);
    await create();
    expect(postJSON).toHaveBeenCalledWith("/api/guest-links", {
      mediaID: "m-1",
      password,
      expiresInHours: 48,
      maxViewers: 1,
    });
  });

  it("refuses a password under 8 characters", async () => {
    renderDialog();
    const field = screen.getByLabelText("Password");
    await userEvent.clear(field);
    await userEvent.type(field, "short12");
    expect(screen.getByRole("button", { name: "Create link" })).toBeDisabled();
    await userEvent.type(field, "3");
    expect(screen.getByRole("button", { name: "Create link" })).toBeEnabled();
  });

  it("measures the password the way the server does", async () => {
    renderDialog();
    const field = screen.getByLabelText("Password");
    const create = screen.getByRole("button", { name: "Create link" });
    fireEvent.change(field, { target: { value: "😀".repeat(7) } });
    expect(create).toBeDisabled();
    fireEvent.change(field, { target: { value: "😀".repeat(8) } });
    expect(create).toBeEnabled();
    fireEvent.change(field, { target: { value: "é".repeat(128) } });
    expect(create).toBeEnabled();
    fireEvent.change(field, { target: { value: "é".repeat(129) } });
    expect(create).toBeDisabled();
    expect(screen.getByText("This password is too long. Use a shorter one.")).toBeVisible();
  });

  it("shows the link and password once, each with its own copy button", async () => {
    const user = userEvent.setup();
    const onClose = renderDialog({ entityID: "e-1" });
    const password = screen.getByLabelText<HTMLInputElement>("Password").value;
    await user.selectOptions(screen.getByLabelText("Link ends after"), "720");
    await user.selectOptions(screen.getByLabelText("Viewers at once"), "3");
    await user.click(screen.getByRole("button", { name: "Create link" }));
    expect(postJSON).toHaveBeenCalledWith("/api/guest-links", {
      entityID: "e-1",
      password,
      expiresInHours: 720,
      maxViewers: 3,
    });
    expect(await screen.findByLabelText("Link")).toHaveValue(
      "https://media.example.com/web/guest/tok",
    );
    expect(screen.getByText(/shown only once/)).toBeVisible();
    expect(screen.getByText(/Send them separately/)).toBeVisible();
    expect(screen.queryByText(/only on your home network/)).toBeNull();

    await user.click(screen.getByRole("button", { name: "Copy link" }));
    await waitFor(async () =>
      expect(await navigator.clipboard.readText()).toBe("https://media.example.com/web/guest/tok"),
    );
    await user.click(screen.getByRole("button", { name: "Copy password" }));
    await waitFor(async () => expect(await navigator.clipboard.readText()).toBe(password));
    await user.click(screen.getAllByRole("button", { name: "Close" })[0]);
    expect(onClose).toHaveBeenCalled();
  });

  it("says a link made at a loopback address works only on this computer", async () => {
    vi.mocked(shareOrigin).mockResolvedValue(null);
    renderDialog();
    await create();
    expect(await screen.findByLabelText("Link")).toHaveValue(
      `${window.location.origin}/web/guest/tok`,
    );
    expect(screen.getByText(/only on this computer/)).toBeVisible();
    expect(screen.queryByText(/only on your home network/)).toBeNull();
  });

  it.each([
    ["http://127.0.0.1:18951", "this-computer"],
    ["http://[::1]:8080", "this-computer"],
    ["http://192.168.1.20:8080", "home"],
    ["https://media.example.com", "anywhere"],
  ])("knows where a link made at %s opens", async (here, reach) => {
    vi.mocked(shareOrigin).mockResolvedValue(null);
    const signal = new AbortController().signal;
    expect(await guestLinkAddress("/web/guest/tok", signal, here)).toEqual({
      href: `${here}/web/guest/tok`,
      reach,
    });
  });

  it.each([
    ["items in an encrypted library cannot be shared with a guest link", /encrypted library/],
    ["too many active guest links; stop one first", /too many active/],
    ["this item cannot be shared with a guest link", /^This item cannot be shared/],
  ])("explains a refusal: %s", async (reason, shown) => {
    vi.mocked(postJSON).mockRejectedValue(
      new ApiError("POST /api/guest-links failed", 400, { error: reason }),
    );
    renderDialog();
    await create();
    expect(await screen.findByRole("alert")).toHaveTextContent(shown);
  });

  it("asks for the admin password when the server wants it, then creates the link", async () => {
    vi.mocked(postJSON).mockRejectedValueOnce(new ApiError("admin session required", 403));
    vi.mocked(verifyAdminSession)
      .mockRejectedValueOnce(new Error("no"))
      .mockResolvedValueOnce({ active: true, expiresAt: "" });
    renderDialog();
    await create();
    const field = await screen.findByLabelText(/admin password/i);
    await userEvent.type(field, "wrong");
    await create();
    expect(await screen.findByRole("alert")).toBeVisible();
    expect(postJSON).toHaveBeenCalledTimes(1);
    await userEvent.type(field, "right");
    await create();
    expect(await screen.findByLabelText("Link")).toBeVisible();
    expect(vi.mocked(postJSON).mock.calls[1]).toEqual(vi.mocked(postJSON).mock.calls[0]);
  });
});
