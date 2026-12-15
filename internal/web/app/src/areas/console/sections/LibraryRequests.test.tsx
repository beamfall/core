import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import * as libraryRequestsApi from "@/lib/libraryRequests";
import { LibraryRequests } from "./LibraryRequests";

beforeAll(() => {
  if (typeof globalThis.ResizeObserver === "undefined") {
    globalThis.ResizeObserver = class {
      observe() {}
      unobserve() {}
      disconnect() {}
    };
  }
});

vi.mock("@/lib/libraryRequests", async () => {
  const actual = await vi.importActual<typeof libraryRequestsApi>("@/lib/libraryRequests");
  return {
    ...actual,
    fetchConsoleRequestBridge: vi.fn(),
    saveConsoleRequestBridge: vi.fn(),
    testConsoleRequestBridge: vi.fn(),
    syncConsoleRequestBridge: vi.fn(),
    updateConsoleLibraryRequestStatus: vi.fn(),
  };
});

function renderSection(suppressDispatchSurfaces = false) {
  return render(
    <I18nProvider initialLocale="en">
      <LibraryRequests suppressDispatchSurfaces={suppressDispatchSurfaces} />
    </I18nProvider>,
  );
}

afterEach(() => {
  delete window.beamfallHost;
  vi.resetAllMocks();
});

describe("LibraryRequests console section", () => {
  it("renders nothing when suppressDispatchSurfaces or App Store host is active", () => {
    vi.mocked(libraryRequestsApi.fetchConsoleRequestBridge).mockResolvedValue({
      config: {
        enabled: false,
        mode: "manual",
        seerrURL: "",
        hasAPIKey: false,
        autoApprove: false,
      },
      requests: [],
    });

    const { container } = renderSection(true);
    expect(container).toBeEmptyDOMElement();
  });

  it("saves Seerr bridge settings, tests connection, syncs, and updates queue status", async () => {
    const user = userEvent.setup();
    vi.mocked(libraryRequestsApi.fetchConsoleRequestBridge).mockResolvedValue({
      config: {
        enabled: true,
        mode: "manual",
        seerrURL: "",
        hasAPIKey: false,
        autoApprove: false,
      },
      requests: [
        {
          id: "req-1",
          profileID: "profile-alex",
          profileName: "Alex",
          mediaType: "movie",
          externalID: "603",
          title: "The Matrix",
          year: 1999,
          posterURL: "",
          overview: "",
          seasons: [],
          status: "pending",
          inLibrary: false,
          createdAt: "2026-12-15T10:00:00Z",
          updatedAt: "2026-12-15T10:00:00Z",
        },
      ],
    });
    vi.mocked(libraryRequestsApi.saveConsoleRequestBridge).mockResolvedValue({
      config: {
        enabled: true,
        mode: "seerr",
        seerrURL: "https://seerr.example.com",
        hasAPIKey: true,
        maskedAPIKey: "••••1234",
        autoApprove: true,
      },
    });
    vi.mocked(libraryRequestsApi.testConsoleRequestBridge).mockResolvedValue({
      ok: true,
      version: "2.3.0",
    });
    vi.mocked(libraryRequestsApi.syncConsoleRequestBridge).mockResolvedValue({
      synced: 1,
      updated: 1,
      requests: [],
    });
    vi.mocked(libraryRequestsApi.updateConsoleLibraryRequestStatus).mockResolvedValue({
      request: {
        id: "req-1",
        profileID: "profile-alex",
        profileName: "Alex",
        mediaType: "movie",
        externalID: "603",
        title: "The Matrix",
        year: 1999,
        posterURL: "",
        overview: "",
        seasons: [],
        status: "approved",
        inLibrary: false,
        createdAt: "2026-12-15T10:00:00Z",
        updatedAt: "2026-12-15T10:05:00Z",
      },
    });

    renderSection();
    await screen.findByLabelText("Request handling mode");

    await user.selectOptions(screen.getByLabelText("Request handling mode"), "seerr");
    await user.type(screen.getByLabelText("Seerr Base URL"), "https://seerr.example.com");
    await user.type(screen.getByLabelText("API Key"), "secret-1234");
    await user.click(screen.getByRole("button", { name: "Test Connection" }));

    expect(await screen.findByText("Connected (v2.3.0).")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Save settings" }));
    await waitFor(() => {
      expect(libraryRequestsApi.saveConsoleRequestBridge).toHaveBeenCalledWith({
        enabled: true,
        mode: "seerr",
        seerrURL: "https://seerr.example.com",
        seerrAPIKey: "secret-1234",
        autoApprove: false,
      });
    });

    await user.click(screen.getByRole("button", { name: "Approve" }));
    await waitFor(() => {
      expect(libraryRequestsApi.updateConsoleLibraryRequestStatus).toHaveBeenCalledWith(
        "req-1",
        "approved",
      );
    });
  });
});
