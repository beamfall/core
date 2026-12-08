import "@testing-library/jest-dom/vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fetchPlaybackStallAnalysis, fetchPlaybackStalls } from "@/lib/graphql";
import type {
  PlaybackStallAnalysisInfo,
  PlaybackStallIncidentInfo,
  PlaybackStallsInfo,
} from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import type { Locale } from "@/strings";
import { formatEvidence, PlaybackStalls } from "./PlaybackStalls";

vi.mock("@/lib/graphql", () => ({
  fetchPlaybackStalls: vi.fn(),
  fetchPlaybackStallAnalysis: vi.fn(),
}));

const CLIENT: PlaybackStallIncidentInfo = {
  id: "stall-1",
  sessionID: "s-1",
  mediaID: "m-1",
  title: "Harbour Lights",
  deviceName: "Living room TV",
  profileName: "Sam",
  startedAt: "2026-12-08T18:00:00Z",
  endedAt: "2026-12-08T18:00:08Z",
  lostSeconds: 8,
  source: "client",
  cause: "upload-saturated",
  confidence: 0.82,
  confidenceKnown: true,
};

const RESTRICTED: PlaybackStallIncidentInfo = {
  ...CLIENT,
  id: "stall-2",
  title: "",
  deviceName: "",
  profileName: "",
  lostSeconds: 20,
  source: "inferred",
  cause: "",
  confidence: 0,
  confidenceKnown: false,
};

const STALLS: PlaybackStallsInfo = {
  enabled: true,
  intervalSeconds: 15,
  retentionSeconds: 6 * 3600,
  incidents: [CLIENT, RESTRICTED],
};

const ANALYSIS: PlaybackStallAnalysisInfo = {
  incident: CLIENT,
  findings: [
    {
      cause: "upload-saturated",
      confidence: 0.82,
      confidenceKnown: true,
      evidence: [
        { key: "upload-bps", value: 19_500_000 },
        { key: "upload-capacity-bps", value: 20_000_000 },
      ],
      fixes: ["lower-remote-bitrate", "set-upload-capacity"],
    },
    {
      cause: "client",
      confidence: 0,
      confidenceKnown: false,
      evidence: [],
      fixes: ["check-client-network"],
    },
  ],
  otherStreams: 2,
  uploadCapacityBps: 20_000_000,
  uploadCapacityEstimated: true,
};

function renderStalls(locale: Locale = "en", display = "en") {
  return render(
    <I18nProvider initialLocale={locale} initialDisplayLocale={display}>
      <PlaybackStalls />
    </I18nProvider>,
  );
}

// CORE-3842: Console › Monitor › Playback stalls lists incidents and shows an
// incident's ranked causes, evidence and fixes.
describe("Console playback stalls", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(fetchPlaybackStalls).mockResolvedValue(STALLS);
    vi.mocked(fetchPlaybackStallAnalysis).mockResolvedValue(ANALYSIS);
  });

  it("lists incidents with source, cause and confidence", async () => {
    renderStalls();
    expect(await screen.findByText("Sampled every 15 s, kept for 6 h.")).toBeInTheDocument();
    const row = (await screen.findByText("Harbour Lights")).closest("tr") as HTMLElement;
    expect(within(row).getByText("Living room TV · Sam")).toBeInTheDocument();
    expect(within(row).getByText("8 s")).toBeInTheDocument();
    expect(within(row).getByText("Player")).toBeInTheDocument();
    expect(within(row).getByText("Upload bandwidth full")).toBeInTheDocument();
    expect(within(row).getByText("82%")).toBeInTheDocument();

    const restricted = screen.getByText("20 s").closest("tr") as HTMLElement;
    expect(within(restricted).getByText("Restricted")).toBeInTheDocument();
    expect(within(restricted).getByText("Unknown device")).toBeInTheDocument();
    expect(within(restricted).getByText("Inferred")).toBeInTheDocument();
    expect(within(restricted).getByText("None found")).toBeInTheDocument();
    expect(fetchPlaybackStallAnalysis).not.toHaveBeenCalled();
  });

  it("diagnoses the chosen incident", async () => {
    renderStalls();
    const row = (await screen.findByText("Harbour Lights")).closest("tr") as HTMLElement;
    await userEvent.click(within(row).getByRole("button", { name: /Diagnose the stall at/ }));
    expect(fetchPlaybackStallAnalysis).toHaveBeenCalledWith("stall-1", expect.any(AbortSignal));

    expect(await screen.findByRole("heading", { name: "Diagnosis" })).toBeInTheDocument();
    expect(
      screen.getByText("Other streams at the time: 2 · Upload capacity: 20 Mbps (estimated)"),
    ).toBeInTheDocument();
    const top = screen.getByRole("heading", { name: "Upload bandwidth full", level: 3 });
    const card = top.closest("li") as HTMLElement;
    expect(within(card).getByText("Confidence: 82%")).toBeInTheDocument();
    expect(within(card).getByText("Upload in use")).toBeInTheDocument();
    expect(within(card).getByText("19.5 Mbps")).toBeInTheDocument();
    expect(within(card).getByText("Lower the remote bitrate limit.")).toBeInTheDocument();
    const fallback = screen.getByRole("heading", {
      name: "No server cause; likely the player or its network",
    });
    expect(
      within(fallback.closest("li") as HTMLElement).getByText("Confidence: Unknown"),
    ).toBeInTheDocument();
  });

  it("says when diagnosis is off", async () => {
    vi.mocked(fetchPlaybackStalls).mockResolvedValue({ ...STALLS, enabled: false, incidents: [] });
    renderStalls();
    expect(await screen.findByText("Stall diagnosis is off on this server.")).toBeInTheDocument();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
  });

  it("says when nothing is recorded", async () => {
    vi.mocked(fetchPlaybackStalls).mockResolvedValue({ ...STALLS, incidents: [] });
    renderStalls();
    expect(await screen.findByText("No stalls recorded.")).toBeInTheDocument();
  });

  it("renders in Canadian French", async () => {
    renderStalls("fr", "fr-CA");
    expect(
      await screen.findByRole("heading", { name: "Interruptions de lecture" }),
    ).toBeInTheDocument();
    const row = (await screen.findByText("Harbour Lights")).closest("tr") as HTMLElement;
    expect(within(row).getByText("Lecteur")).toBeInTheDocument();
    expect(within(row).getByText("Bande passante de téléversement pleine")).toBeInTheDocument();
    await userEvent.click(
      within(row).getByRole("button", { name: /Diagnostiquer l'interruption/ }),
    );
    expect(await screen.findByRole("heading", { name: "Diagnostic" })).toBeInTheDocument();
    expect(screen.getByText("Réduisez la limite de débit à distance.")).toBeInTheDocument();
    expect(screen.getByText("19,5 Mbps")).toBeInTheDocument();
  });
});

describe("formatEvidence", () => {
  it("formats each unit for the display locale", () => {
    expect(formatEvidence("bps", 12_340_000, "en")).toBe("12.3 Mbps");
    expect(formatEvidence("bps", 12_340_000, "fr-CA")).toBe("12,3 Mbps");
    expect(formatEvidence("ms", 412.6, "en")).toBe("413 ms");
    expect(formatEvidence("percent", 97.2, "en")).toBe("97 %");
    expect(formatEvidence("speed", 0.734, "en")).toBe("0.73×");
    expect(formatEvidence("seconds", 4.25, "en")).toBe("4.3 s");
    expect(formatEvidence("count", 3, "en")).toBe("3");
  });
});
