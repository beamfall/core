import { MemoryRouter } from "react-router";
import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { MediaDetailMoreMenu } from "./MediaDetailMoreMenu";

const session = vi.hoisted(() => ({ value: { isManager: true, session: { profile: "adult" } } }));

vi.mock("@/lib/session", () => ({ useSession: () => session.value }));
vi.mock("../actions", () => ({
  useItemHide: () => ({ hidden: false, pending: false, failed: false, toggle: vi.fn() }),
}));
vi.mock("./EditMediaDetailsDialog", () => ({
  EditMediaDetailsDialog: ({ title }: { title: string }) => (
    <div role="dialog">editing {title}</div>
  ),
}));
vi.mock("./ReportItemProblemDialog", () => ({
  ReportItemProblemDialog: ({ title }: { title: string }) => (
    <div role="dialog">reporting {title}</div>
  ),
}));

vi.mock("./GuestLinkDialog", () => ({
  GuestLinkDialog: ({ title }: { title: string }) => <div role="dialog">sharing {title}</div>,
}));

function renderMenu(playable = false) {
  render(
    <MemoryRouter>
      <I18nProvider>
        <MediaDetailMoreMenu mediaID="media-1" title="Sample Film" playable={playable} />
      </I18nProvider>
    </MemoryRouter>,
  );
}

beforeEach(() => {
  session.value = { isManager: true, session: { profile: "adult" } };
});

describe("MediaDetailMoreMenu Edit details", () => {
  it("offers Edit details to the admin and opens the editor", async () => {
    renderMenu();
    await userEvent.click(screen.getByRole("button", { name: /Sample Film/ }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Edit details" }));
    expect(await screen.findByRole("dialog")).toHaveTextContent("editing Sample Film");
  });

  it.each([
    ["a non-manager device", { isManager: false, session: { profile: "adult" } }],
    ["a child Profile", { isManager: true, session: { profile: "child" } }],
  ])("hides Edit details on %s", async (_name, value) => {
    session.value = value;
    renderMenu();
    await userEvent.click(screen.getByRole("button", { name: /Sample Film/ }));
    await screen.findByRole("menuitem", { name: /Copy link/i });
    expect(screen.queryByRole("menuitem", { name: "Edit details" })).toBeNull();
  });
});

describe("MediaDetailMoreMenu Report a problem", () => {
  it.each([
    ["an admin", { isManager: true, session: { profile: "adult" } }],
    ["a child Profile", { isManager: false, session: { profile: "child" } }],
  ])("lets %s report a problem with the item", async (_name, value) => {
    session.value = value;
    renderMenu();
    await userEvent.click(screen.getByRole("button", { name: /Sample Film/ }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Report a problem" }));
    expect(await screen.findByRole("dialog")).toHaveTextContent("reporting Sample Film");
  });
});

describe("MediaDetailMoreMenu Share with a guest", () => {
  const openMenu = () => userEvent.click(screen.getByRole("button", { name: /Sample Film/ }));

  it("offers the admin a guest link beside the plain link", async () => {
    renderMenu(true);
    await openMenu();
    expect(await screen.findByRole("menuitem", { name: "Copy link" })).toBeVisible();
    await userEvent.click(screen.getByRole("menuitem", { name: "Share with a guest" }));
    expect(await screen.findByRole("dialog")).toHaveTextContent("sharing Sample Film");
  });

  it.each([
    ["an item that cannot be played", true, false],
    ["a non-manager device", false, true],
  ])("is absent for %s", async (_name, isManager, playable) => {
    session.value = { isManager, session: { profile: "adult" } };
    renderMenu(playable);
    await openMenu();
    expect(await screen.findByRole("menuitem", { name: "Copy link" })).toBeVisible();
    expect(screen.queryByRole("menuitem", { name: "Share with a guest" })).toBeNull();
  });
});
