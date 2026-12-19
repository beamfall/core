import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { logout } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { PhotoCullFlagStore, photoCullRecordKey } from "@/lib/photoCullStore";
import { SignOutButton } from "./SignOutButton";

vi.mock("@/lib/graphql", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/graphql")>()),
  logout: vi.fn(),
}));

const SERVER = "https://home.example/";
const UNRELATED = "beamfall.unrelated";
const assign = vi.fn();
const originalLocation = window.location;

function flagPhotos() {
  for (const profileID of ["p1", "p2"]) {
    new PhotoCullFlagStore({ server: SERVER, profileID, libraryID: "lib1", revealed: false }).set(
      "m1",
      "pick",
    );
  }
  expect(localStorage.getItem(photoCullRecordKey(SERVER, "p1", "lib1"))).toContain("pick");
  expect(localStorage.getItem(photoCullRecordKey(SERVER, "p2", "lib1"))).toContain("pick");
}

function cullingKeys(): string[] {
  return Object.keys(localStorage).filter((key) => key.startsWith("beamfall.photoCull."));
}

beforeEach(() => {
  localStorage.clear();
  localStorage.setItem(UNRELATED, "kept");
  assign.mockReset();
  Object.defineProperty(window, "location", {
    configurable: true,
    value: { ...originalLocation, assign },
  });
});

afterEach(() => {
  cleanup();
  localStorage.clear();
  vi.mocked(logout).mockReset();
  Object.defineProperty(window, "location", { configurable: true, value: originalLocation });
});

describe("SignOutButton", () => {
  it.each([
    ["succeeds", () => vi.mocked(logout).mockResolvedValue(undefined as never)],
    ["fails", () => vi.mocked(logout).mockRejectedValue(new Error("gone"))],
  ])("clears every Profile's photo culling flags when sign-out %s", async (_case, arrange) => {
    arrange();
    flagPhotos();
    render(
      <I18nProvider initialLocale="en">
        <SignOutButton />
      </I18nProvider>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Remove this device" }));
    await waitFor(() => expect(assign).toHaveBeenCalledTimes(1));
    // Only the sign-out token is left, which stops an open tab writing its record back.
    expect(cullingKeys()).toEqual(["beamfall.photoCull.v1.cleared"]);
    expect(localStorage.getItem(UNRELATED)).toBe("kept");
  });
});
