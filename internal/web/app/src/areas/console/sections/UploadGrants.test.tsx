import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fetchLibraries, fetchProfilesAdmin } from "@/lib/graphql";
import type { DeviceInfo, LibraryInfo, ProfileAdminInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { fetchUploadGrants, revokeUploadGrant, type UploadGrantInfo } from "@/lib/uploadGrants";
import { UploadGrants } from "./UploadGrants";

vi.mock("@/lib/graphql", () => ({
  fetchLibraries: vi.fn(),
  fetchProfilesAdmin: vi.fn(),
}));
vi.mock("@/lib/uploadGrants", () => ({
  fetchUploadGrants: vi.fn(),
  revokeUploadGrant: vi.fn(),
}));

const devices: DeviceInfo[] = [
  {
    deviceID: "device-phone",
    name: "Russ’s Pixel",
    role: "manager",
    revoked: false,
    current: false,
  },
];

function grant(over: Partial<UploadGrantInfo> = {}): UploadGrantInfo {
  return {
    id: "grant-1",
    libraryID: "lib-photos",
    deviceID: "device-phone",
    profileID: "profile-owner",
    createdAt: new Date(Date.now() - 60 * 60 * 1000).toISOString(),
    expiresAt: new Date(Date.now() + 5 * 60 * 60 * 1000).toISOString(),
    ...over,
  };
}

function renderGrants() {
  return render(
    <I18nProvider>
      <MemoryRouter>
        <UploadGrants devices={devices} />
      </MemoryRouter>
    </I18nProvider>,
  );
}

beforeEach(() => {
  vi.mocked(fetchLibraries).mockResolvedValue([
    { id: "lib-photos", title: "Family Photos" } as LibraryInfo,
  ]);
  vi.mocked(fetchProfilesAdmin).mockResolvedValue([
    { id: "profile-owner", name: "Owner", kind: "adult" } as ProfileAdminInfo,
  ]);
  vi.mocked(revokeUploadGrant).mockResolvedValue();
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

// feature:device-upload-grants (CORE-4272: list and revoke device upload grants)
describe("UploadGrants", () => {
  it("lists each grant by device, library, profile and expiry", async () => {
    vi.mocked(fetchUploadGrants).mockResolvedValue([grant()]);
    renderGrants();
    const row = (await screen.findByText("Russ’s Pixel")).closest("tr")!;
    expect(within(row).getByText("Family Photos")).toBeInTheDocument();
    expect(within(row).getByText("Owner")).toBeInTheDocument();
    expect(within(row).getByText(/in 5 hours/i)).toBeInTheDocument();
  });

  it("falls back to ID tails when names are unknown", async () => {
    vi.mocked(fetchUploadGrants).mockResolvedValue([
      grant({ deviceID: "device-gone-abcdef", libraryID: "lib-xyz123" }),
    ]);
    vi.mocked(fetchLibraries).mockRejectedValue(new Error("down"));
    renderGrants();
    expect(await screen.findByText("…abcdef")).toBeInTheDocument();
    expect(screen.getByText("…xyz123")).toBeInTheDocument();
  });

  it("revokes a grant behind a confirm and reloads the list", async () => {
    vi.mocked(fetchUploadGrants).mockResolvedValueOnce([grant()]).mockResolvedValue([]);
    renderGrants();
    const row = (await screen.findByText("Russ’s Pixel")).closest("tr")!;
    await userEvent.click(within(row).getByRole("button", { name: /^revoke$/i }));
    const dialog = await screen.findByRole("alertdialog");
    await userEvent.click(within(dialog).getByRole("button", { name: /^revoke$/i }));
    await waitFor(() => expect(revokeUploadGrant).toHaveBeenCalledWith("grant-1"));
    expect(await screen.findByText(/no device has upload access/i)).toBeInTheDocument();
  });

  it("shows the empty state without reading names", async () => {
    vi.mocked(fetchUploadGrants).mockResolvedValue([]);
    renderGrants();
    expect(await screen.findByText(/no device has upload access/i)).toBeInTheDocument();
    expect(fetchLibraries).not.toHaveBeenCalled();
  });

  it("shows an error when the list cannot load", async () => {
    vi.mocked(fetchUploadGrants).mockRejectedValue(new Error("403"));
    renderGrants();
    expect(await screen.findByText(/could not load upload access/i)).toBeInTheDocument();
  });
});
