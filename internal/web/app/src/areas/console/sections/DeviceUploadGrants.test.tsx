import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  ApiError,
  type DeviceUploadGrant,
  fetchDeviceUploadGrants,
  revokeDeviceUploadGrant,
} from "@/lib/api";
import { fetchDevices, fetchLibraries, fetchProfilesAdmin } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { DeviceUploadGrants } from "./DeviceUploadGrants";

vi.mock("@/lib/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  fetchDeviceUploadGrants: vi.fn(),
  revokeDeviceUploadGrant: vi.fn(),
}));
vi.mock("@/lib/graphql", () => ({
  fetchDevices: vi.fn(),
  fetchProfilesAdmin: vi.fn(),
  fetchLibraries: vi.fn(),
}));

const grants: DeviceUploadGrant[] = [
  {
    id: "grant-1",
    deviceID: "dev-phone-123456",
    profileID: "prof-alex",
    libraryID: "lib-archive",
    createdAt: "2026-12-13T10:00:00Z",
    expiresAt: "2026-12-13T16:00:00Z",
  },
];

function renderGrants() {
  return render(
    <I18nProvider>
      <DeviceUploadGrants />
    </I18nProvider>,
  );
}

beforeEach(() => {
  vi.mocked(fetchDeviceUploadGrants).mockResolvedValue(grants);
  vi.mocked(revokeDeviceUploadGrant).mockResolvedValue(grants[0]);
  vi.mocked(fetchDevices).mockResolvedValue([
    {
      deviceID: "dev-phone-123456",
      name: "Alex’s Phone",
      role: "manager",
      revoked: false,
      current: false,
    },
  ]);
  vi.mocked(fetchProfilesAdmin).mockResolvedValue([
    { id: "prof-alex", name: "Alex", kind: "owner", libraryIDs: [], disabled: false },
  ]);
  vi.mocked(fetchLibraries).mockResolvedValue([
    {
      id: "lib-archive",
      title: "Family Archive",
      pluginID: null,
      roots: ["/archive"],
      restricted: false,
      previewClips: false,
      showOnHome: true,
    },
  ]);
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("DeviceUploadGrants (CORE-4272)", () => {
  it("lists live grants with resolved device, profile, library, created and expires", async () => {
    renderGrants();

    const row = (await screen.findByText("Alex’s Phone")).closest("tr")!;
    expect(within(row).getByText("ID …123456")).toBeInTheDocument();
    expect(within(row).getByText("Alex")).toBeInTheDocument();
    expect(within(row).getByText("Family Archive")).toBeInTheDocument();

    const times = row.querySelectorAll("time");
    expect(times).toHaveLength(2);
    expect(times[0]).toHaveAttribute("datetime", "2026-12-13T10:00:00Z");
    expect(times[0]).toHaveAttribute("title", "2026-12-13 10:00:00 UTC");
    expect(times[1]).toHaveAttribute("datetime", "2026-12-13T16:00:00Z");
    expect(times[1]).toHaveAttribute("title", "2026-12-13 16:00:00 UTC");
  });

  it("falls back to raw IDs when name lookups fail", async () => {
    vi.mocked(fetchDevices).mockRejectedValue(new Error("offline"));
    vi.mocked(fetchProfilesAdmin).mockRejectedValue(new Error("offline"));
    vi.mocked(fetchLibraries).mockRejectedValue(new Error("offline"));
    renderGrants();

    const row = (await screen.findByText("dev-phone-123456")).closest("tr")!;
    expect(within(row).getByText("prof-alex")).toBeInTheDocument();
    expect(within(row).getByText("lib-archive")).toBeInTheDocument();
  });

  it("revokes a grant behind a confirm and refreshes the list", async () => {
    const user = userEvent.setup();
    renderGrants();

    const row = (await screen.findByText("Alex’s Phone")).closest("tr")!;
    await user.click(within(row).getByRole("button", { name: /^revoke$/i }));

    const dialog = await screen.findByRole("alertdialog");
    expect(
      within(dialog).getByRole("heading", {
        name: /next upload request with its token will be refused/i,
      }),
    ).toBeInTheDocument();

    vi.mocked(fetchDeviceUploadGrants).mockResolvedValue([]);
    await user.click(within(dialog).getByRole("button", { name: /^revoke$/i }));

    await waitFor(() => expect(revokeDeviceUploadGrant).toHaveBeenCalledWith("grant-1"));
    expect(await screen.findByText("No live upload grants.")).toBeInTheDocument();
  });

  it("refreshes cleanly when a revoked grant was already gone (404)", async () => {
    const user = userEvent.setup();
    vi.mocked(revokeDeviceUploadGrant).mockRejectedValue(new ApiError("not found", 404));
    renderGrants();

    const row = (await screen.findByText("Alex’s Phone")).closest("tr")!;
    await user.click(within(row).getByRole("button", { name: /^revoke$/i }));
    const dialog = await screen.findByRole("alertdialog");
    vi.mocked(fetchDeviceUploadGrants).mockResolvedValue([]);
    await user.click(within(dialog).getByRole("button", { name: /^revoke$/i }));

    expect(await screen.findByText("No live upload grants.")).toBeInTheDocument();
  });

  it("keeps the dialog open with an error when revoke fails", async () => {
    const user = userEvent.setup();
    vi.mocked(revokeDeviceUploadGrant).mockRejectedValue(new ApiError("server error", 500));
    renderGrants();

    const row = (await screen.findByText("Alex’s Phone")).closest("tr")!;
    await user.click(within(row).getByRole("button", { name: /^revoke$/i }));
    const dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: /^revoke$/i }));

    expect(await within(dialog).findByRole("alert")).toHaveTextContent("server error");
    expect(within(dialog).getByRole("button", { name: /try again/i })).toBeInTheDocument();
  });

  it("shows an error state with retry when loading grants fails", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchDeviceUploadGrants).mockRejectedValueOnce(new Error("boom"));
    renderGrants();

    expect(await screen.findByRole("alert")).toHaveTextContent("Could not load upload grants.");
    vi.mocked(fetchDeviceUploadGrants).mockResolvedValueOnce([]);
    await user.click(screen.getByRole("button", { name: /try again/i }));
    expect(await screen.findByText("No live upload grants.")).toBeInTheDocument();
  });

  it("refreshes the grant list on demand", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchDeviceUploadGrants).mockResolvedValueOnce([]);
    renderGrants();

    expect(await screen.findByText("No live upload grants.")).toBeInTheDocument();
    vi.mocked(fetchDeviceUploadGrants).mockResolvedValueOnce(grants);
    await user.click(screen.getByRole("button", { name: /refresh/i }));
    expect(await screen.findByText("Alex’s Phone")).toBeInTheDocument();
  });
});
