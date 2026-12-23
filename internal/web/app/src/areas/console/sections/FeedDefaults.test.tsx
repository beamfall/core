import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  fetchFeedSettings,
  fetchLibraryTypes,
  setFeedDirectoryCredential,
  setFeedSettings,
} from "@/lib/graphql";
import type { FeedSettingsInfo, LibraryTypeInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { FeedDefaults } from "./FeedDefaults";

vi.mock("@/lib/graphql", () => ({
  fetchFeedSettings: vi.fn(),
  fetchLibraryTypes: vi.fn(async () => []),
  setFeedDirectoryCredential: vi.fn(),
  setFeedSettings: vi.fn(),
}));

const SETTINGS: FeedSettingsInfo = {
  viewerFollowAllowed: true,
  defaultDownloadPolicy: "new-only",
  defaultLatestN: 3,
  directoryCredentialSupported: true,
  directoryCredentialConfigured: false,
  directoryProvider: "Directory X",
};

function renderPage() {
  return render(
    <MemoryRouter>
      <I18nProvider>
        <FeedDefaults />
      </I18nProvider>
    </MemoryRouter>,
  );
}

describe("Feed defaults", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(fetchFeedSettings).mockResolvedValue(SETTINGS);
  });

  it("says when the settings did not load and offers a retry", async () => {
    vi.mocked(fetchFeedSettings).mockRejectedValueOnce(new Error("down"));
    renderPage();
    expect(await screen.findByText("Could not load the feed settings.")).toBeVisible();
    expect(screen.queryByRole("switch")).toBeNull();
    await userEvent.setup().click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("switch", { name: "Let adults follow feeds" })).toBeChecked();
  });

  it("saves household settings and keeps the directory secret write-only", async () => {
    vi.mocked(setFeedSettings).mockResolvedValue({ ...SETTINGS, viewerFollowAllowed: false });
    vi.mocked(setFeedDirectoryCredential).mockResolvedValue({
      ...SETTINGS,
      viewerFollowAllowed: false,
      directoryCredentialConfigured: true,
    });
    const user = userEvent.setup();
    renderPage();
    const toggle = await screen.findByRole("switch", { name: "Let adults follow feeds" });
    expect(toggle).toBeChecked();
    await user.click(toggle);
    await waitFor(() =>
      expect(setFeedSettings).toHaveBeenCalledWith({ viewerFollowAllowed: false }),
    );
    expect(screen.getByText(/Search and trending use Directory X/)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Save key" }));
    expect(await screen.findByText("Enter both the key and the secret.")).toBeInTheDocument();
    expect(setFeedDirectoryCredential).not.toHaveBeenCalled();
    await user.type(screen.getByLabelText("API key"), "key-1");
    await user.type(screen.getByLabelText("API secret"), "secret-1");
    await user.click(screen.getByRole("button", { name: "Save key" }));
    await waitFor(() =>
      expect(setFeedDirectoryCredential).toHaveBeenCalledWith("key-1", "secret-1"),
    );
    expect(
      await screen.findByText("Key saved. The secret is never shown again."),
    ).toBeInTheDocument();
    expect(screen.queryByLabelText("API secret")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Remove key" })).toBeInTheDocument();
  });

  it("shows directory signup link and credential status chip from libraryTypes (CORE-4284)", async () => {
    const feedTypes: LibraryTypeInfo[] = [
      {
        pluginID: "podcasts",
        id: "podcasts",
        displayName: "Podcasts",
        setup: {
          kind: "feed",
          folders: { min: 0, max: 1 },
          fields: [
            {
              name: "dirKey",
              type: "secret",
              label: "Directory key",
              required: false,
              secret: true,
              advanced: false,
              credential: {
                ref: "podcasts:dir-key",
                scope: "server",
                signupURL: "https://directory.example/signup",
                signupLabel: { en: "Get a directory key" },
                configured: true,
                status: "configured",
              },
            },
            {
              name: "dirSecret",
              type: "secret",
              label: "Directory secret",
              required: false,
              secret: true,
              advanced: false,
              credential: {
                ref: "podcasts:dir-secret",
                scope: "server",
                configured: false,
                status: "missing",
              },
            },
          ],
        },
      },
    ];
    vi.mocked(fetchLibraryTypes).mockResolvedValue(feedTypes);
    renderPage();

    const link = await screen.findByRole("link", { name: "Get a directory key" });
    expect(link).toHaveAttribute("href", "https://directory.example/signup");
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
    expect(screen.getByText("Not set")).toBeVisible();
  });
});
