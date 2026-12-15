import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import * as libraryRequestsApi from "@/lib/libraryRequests";
import { RequestsView } from "./RequestsPage";

vi.mock("@/lib/session", () => ({
  useSession: () => ({
    session: { profileID: "profile-alex", deviceRole: "viewer", profile: "adult" },
    profiles: [],
    isManager: false,
  }),
}));

vi.mock("@/lib/libraryRequests", async () => {
  const actual = await vi.importActual<typeof libraryRequestsApi>("@/lib/libraryRequests");
  return {
    ...actual,
    fetchLibraryRequestsStatus: vi.fn(),
    fetchLibraryRequests: vi.fn(),
    searchLibraryRequests: vi.fn(),
    createLibraryRequest: vi.fn(),
    deleteLibraryRequest: vi.fn(),
  };
});

function renderRequests(initialEntry = "/requests") {
  return render(
    <I18nProvider initialLocale="en">
      <MemoryRouter initialEntries={[initialEntry]}>
        <RequestsView />
      </MemoryRouter>
    </I18nProvider>,
  );
}

afterEach(() => {
  vi.resetAllMocks();
});

describe("RequestsPage", () => {
  it("shows calm disabled state when server disables library requests", async () => {
    vi.mocked(libraryRequestsApi.fetchLibraryRequestsStatus).mockResolvedValue({
      enabled: false,
      searchSupported: false,
    });

    const { container } = renderRequests();

    expect(await screen.findByText("Library Requests are off")).toBeInTheDocument();
    expect(container.textContent).not.toMatch(/Seerr|Overseerr|Jellyseerr|Radarr|Sonarr|download/i);
  });

  it("searches, submits neutral library request, and switches between My Requests and All Requests", async () => {
    const user = userEvent.setup();
    vi.mocked(libraryRequestsApi.fetchLibraryRequestsStatus).mockResolvedValue({
      enabled: true,
      searchSupported: true,
    });
    vi.mocked(libraryRequestsApi.fetchLibraryRequests).mockResolvedValue([
      {
        id: "req-other",
        profileID: "profile-sam",
        profileName: "Sam",
        mediaType: "tv",
        externalID: "95396",
        title: "Severance",
        year: 2022,
        posterURL: "",
        overview: "",
        seasons: [],
        status: "available",
        inLibrary: true,
        localEntityID: "show-severance",
        createdAt: "2026-12-14T12:00:00Z",
        updatedAt: "2026-12-14T12:00:00Z",
      },
    ]);
    vi.mocked(libraryRequestsApi.searchLibraryRequests).mockResolvedValue([
      {
        tmdbID: 603,
        mediaType: "movie",
        externalID: "603",
        title: "The Matrix",
        year: 1999,
        posterURL: "",
        overview: "Simulation.",
        inLibrary: false,
      },
    ]);
    vi.mocked(libraryRequestsApi.createLibraryRequest).mockResolvedValue({
      created: true,
      request: {
        id: "req-new",
        profileID: "profile-alex",
        profileName: "Alex",
        mediaType: "movie",
        externalID: "603",
        title: "The Matrix",
        year: 1999,
        posterURL: "",
        overview: "Simulation.",
        seasons: [],
        status: "pending",
        inLibrary: false,
        createdAt: "2026-12-15T12:00:00Z",
        updatedAt: "2026-12-15T12:00:00Z",
      },
    });

    const { container } = renderRequests();
    await screen.findByPlaceholderText("Search titles to request…");

    await user.type(screen.getByPlaceholderText("Search titles to request…"), "Matrix");
    await user.click(screen.getByRole("button", { name: "Search" }));

    expect(await screen.findByText("The Matrix")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Request for Library" }));

    await waitFor(() => {
      expect(libraryRequestsApi.createLibraryRequest).toHaveBeenCalledWith(
        expect.objectContaining({ mediaType: "movie", externalID: "603", title: "The Matrix" }),
      );
    });
    expect(await screen.findByText("Requested")).toBeInTheDocument();

    // Switch to All Requests tab to see Sam's available item.
    await user.click(screen.getByRole("tab", { name: "All Requests" }));
    expect(await screen.findByText("Severance")).toBeInTheDocument();
    expect(screen.getByText("In Library")).toBeInTheDocument();

    // Viewer copy stays 100% neutral.
    expect(container.textContent).not.toMatch(/Seerr|Overseerr|Jellyseerr|Radarr|Sonarr|download/i);
  });
});
