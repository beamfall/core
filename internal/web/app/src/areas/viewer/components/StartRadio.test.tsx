import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import {
  fetchSavedStations,
  keepDiscoveryTrack,
  type RadioStation,
  saveStation,
  saveStationPlaylist,
  startRadio,
  steerActiveRadio,
  swapDiscoveryTrack,
} from "../lib/radio";
import { SmartStationsShelf } from "./SmartStationsShelf";
import { RadioTuning } from "./StartRadio";

vi.mock("../lib/radio", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../lib/radio")>()),
  startRadio: vi.fn(),
  steerActiveRadio: vi.fn(),
  keepDiscoveryTrack: vi.fn(),
  swapDiscoveryTrack: vi.fn(),
  saveStation: vi.fn(),
  saveStationPlaylist: vi.fn(),
  fetchSavedStations: vi.fn(),
  useLibraryOffersStations: () => true,
}));

vi.mock("@/lib/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  getExpectedProfile: () => "p1",
}));

vi.mock("@/lib/session", () => ({ useViewerIdentity: () => "viewer-1" }));

const station: RadioStation = {
  profileID: "p1",
  seedKind: "entity",
  seedID: "e1",
  libraryID: "lib-1",
  rules: {},
  tuning: { shuffleMode: "discovery" },
  reasons: { a: "Why a", b: "Why b" },
  discoveryIDs: ["a"],
};

beforeEach(() => {
  vi.mocked(startRadio).mockReset().mockResolvedValue({ status: "needs-confirm" });
  vi.mocked(steerActiveRadio).mockReset().mockResolvedValue(true);
  vi.mocked(keepDiscoveryTrack).mockReset();
  vi.mocked(swapDiscoveryTrack).mockReset().mockResolvedValue(true);
  vi.mocked(saveStation).mockReset().mockResolvedValue({
    id: "st-1",
    profileID: "p1",
    libraryID: "lib-1",
    name: "Saved",
    seedJSON: "{}",
    rulesJSON: "{}",
    tuningJSON: "{}",
  });
  vi.mocked(saveStationPlaylist).mockReset().mockResolvedValue("col-1");
  vi.mocked(fetchSavedStations)
    .mockReset()
    .mockResolvedValue([
      {
        id: "st-1",
        profileID: "p1",
        libraryID: "lib-1",
        name: "Late Night Synth",
        seedJSON: '{"kind":"preset","id":"time-of-day"}',
        rulesJSON: "{}",
        tuningJSON: '{"energy":"chill"}',
      },
    ]);
});

afterEach(cleanup);

function renderTuning(onQueueSteered = vi.fn()) {
  return render(
    <I18nProvider initialLocale="en">
      <MemoryRouter>
        <RadioTuning
          station={station}
          credits={[]}
          currentMediaID="a"
          upcomingMediaIDs={["b", "c"]}
          onQueueSteered={onQueueSteered}
        />
      </MemoryRouter>
    </I18nProvider>,
  );
}

describe("RadioTuning", () => {
  it("asks the server to confirm before replacing the queue", () => {
    renderTuning();
    fireEvent.change(screen.getAllByRole("combobox")[0], { target: { value: "1980" } });
    expect(startRadio).toHaveBeenCalledWith(
      expect.objectContaining({ rules: { decades: [1980] }, confirmReplace: false }),
    );
  });

  it("steers vibe pills, Guest DJ, More/Less like this, and Keep/Swap without interrupting playback", async () => {
    const onQueueSteered = vi.fn();
    renderTuning(onQueueSteered);

    fireEvent.click(screen.getByRole("button", { name: "Energetic" }));
    await waitFor(() =>
      expect(steerActiveRadio).toHaveBeenCalledWith(
        station,
        { energy: "energetic" },
        ["b", "c"],
        "a",
      ),
    );

    fireEvent.click(screen.getByRole("button", { name: "Guest DJ: Off" }));
    await waitFor(() =>
      expect(steerActiveRadio).toHaveBeenCalledWith(
        station,
        { guestDJ: "stretch" },
        ["b", "c"],
        "a",
      ),
    );

    fireEvent.click(screen.getByRole("button", { name: "More like this" }));
    await waitFor(() =>
      expect(steerActiveRadio).toHaveBeenCalledWith(
        station,
        { preferMediaIDs: ["a"] },
        ["b", "c"],
        "a",
      ),
    );

    fireEvent.click(screen.getByRole("button", { name: "Less like this" }));
    await waitFor(() =>
      expect(steerActiveRadio).toHaveBeenCalledWith(
        station,
        { avoidMediaIDs: ["a"] },
        ["b", "c"],
        "a",
      ),
    );

    fireEvent.click(screen.getByRole("button", { name: "+ Keep" }));
    expect(keepDiscoveryTrack).toHaveBeenCalledWith(station, "a");

    fireEvent.click(screen.getByRole("button", { name: "− Swap" }));
    await waitFor(() =>
      expect(swapDiscoveryTrack).toHaveBeenCalledWith(station, "a", ["b", "c"], "a"),
    );
  });

  it("saves the active station and materializes it as a playlist", async () => {
    renderTuning();
    fireEvent.click(screen.getByRole("button", { name: "Save station" }));
    const input = screen.getByPlaceholderText("Station name");
    fireEvent.change(input, { target: { value: "Midnight Drift" } });
    fireEvent.click(screen.getAllByRole("button", { name: "Save station" })[1]!);
    await waitFor(() =>
      expect(saveStation).toHaveBeenCalledWith(
        expect.objectContaining({ libraryID: "lib-1", name: "Midnight Drift", seedID: "e1" }),
      ),
    );

    fireEvent.click(screen.getByRole("button", { name: "Save station" }));
    fireEvent.change(screen.getByPlaceholderText("Station name"), {
      target: { value: "Drift Playlist" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Save as playlist" }));
    await waitFor(() =>
      expect(saveStationPlaylist).toHaveBeenCalledWith("lib-1", "Drift Playlist", ["a", "b", "c"]),
    );
  });
});

describe("SmartStationsShelf", () => {
  it("renders all 5 auto-curated presets, saved stations, and multi-seed / adventure launcher", async () => {
    vi.mocked(startRadio).mockResolvedValue({ status: "cancelled" });
    render(
      <I18nProvider initialLocale="en">
        <MemoryRouter>
          <SmartStationsShelf libraryID="lib-1" />
        </MemoryRouter>
      </I18nProvider>,
    );

    expect(screen.getByText("Time-of-day vibe mix")).toBeInTheDocument();
    expect(screen.getByText("Forgotten favorites")).toBeInTheDocument();
    expect(screen.getByText("Deep cuts & discovery")).toBeInTheDocument();
    expect(screen.getByText("Heavy rotation + neighbors")).toBeInTheDocument();
    expect(screen.getByText("Library neighborhoods")).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "Late Night Synth" })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /Deep cuts & discovery/ }));
    await waitFor(() =>
      expect(startRadio).toHaveBeenCalledWith(
        expect.objectContaining({ seedKind: "preset", seedID: "deep-cuts", libraryID: "lib-1" }),
      ),
    );
    await waitFor(() =>
      expect(screen.getByRole("button", { name: /Deep cuts & discovery/ })).not.toBeDisabled(),
    );

    fireEvent.click(screen.getByRole("button", { name: "Blend seeds" }));
    fireEvent.change(screen.getByPlaceholderText("Extra seed ID (entity or track)"), {
      target: { value: "e-jazz, e-soul" },
    });
    fireEvent.change(screen.getByPlaceholderText("Destination seed ID"), {
      target: { value: "e-ambient" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Start custom mix" }));
    await waitFor(() =>
      expect(startRadio).toHaveBeenCalledWith(
        expect.objectContaining({
          tuning: expect.objectContaining({
            extraSeeds: [
              { kind: "entity", id: "e-jazz" },
              { kind: "entity", id: "e-soul" },
            ],
            destinationSeed: { kind: "entity", id: "e-ambient" },
          }),
        }),
      ),
    );
  });
});
