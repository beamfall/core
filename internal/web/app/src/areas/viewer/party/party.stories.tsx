import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { Route, Routes } from "react-router";
import { expect, userEvent, waitFor, within } from "storybook/test";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import type { PartySession } from "@/lib/graphql";
import { RegisterProvider } from "@/lib/register";
import {
  buildStoryPartySession,
  buildStoryPartyStage,
  createBackdropSvgDataUri,
  STORY_KARAOKE_RANGES,
  STORY_STAGE_WEBM_DATA_URI,
} from "@/storybook/fixtures";
import { WatchTogetherButton } from "../components/WatchTogetherButton";
import { resetHomeNetworkProbeForTest } from "../lib/watchTogether";
import { PartyHostPage } from "../pages/PartyHostPage";
import { PartyStagePage } from "../pages/PartyStagePage";
import { WatchPartyPanel, WatchPartySyncIndicator } from "../player/WatchPartyPanel";
import type { WatchPartyState } from "../player/watchPartyStore";
import { PartyFind, PartyMonitor, PartyPeople, PartyRotation, PartyScreens } from "./HostLive";
import type { RunPartyOp } from "./usePartyHost";
import "./party.css";

const meta: Meta = {
  title: "Features/Watch Party & Party Stage",
  tags: ["autodocs"],
};

export default meta;

type Story = StoryObj;

const HOST_PARTY_STATE: WatchPartyState = {
  status: "active",
  partyID: "wp-story-host",
  isHost: true,
  lead: false,
  leadOffer: null,
  joinCode: "7K4M2P",
  joinCodeExpiresAtMS: Date.now() + 900_000,
  timeline: {
    item: "film-meridian",
    positionMS: 2940_000,
    presentAtMS: Date.now(),
    paused: false,
  },
  members: ["Russell", "Elena"],
  invited: ["Marcus"],
  offsetMS: 0,
  error: "",
  errorDetail: "",
  notice: "",
  noticeName: "",
  requests: [
    {
      id: "req-1",
      from: "Elena",
      item: "film-meridian",
      positionMS: 2945_000,
      paused: true,
    },
  ],
};

const FOLLOWER_PARTY_STATE: WatchPartyState = {
  status: "active",
  partyID: "wp-story-lead",
  isHost: false,
  lead: true,
  leadOffer: null,
  joinCode: "",
  joinCodeExpiresAtMS: 0,
  timeline: {
    item: "film-meridian",
    positionMS: 2940_000,
    presentAtMS: Date.now(),
    paused: false,
  },
  members: ["Russell"],
  invited: [],
  offsetMS: 12,
  error: "",
  errorDetail: "",
  notice: "",
  noticeName: "",
  requests: [],
};

const STAGE_ARTWORK = createBackdropSvgDataUri(
  "The Meridian Protocol",
  "Watch Party · 4K HDR10+",
  "film-meridian",
);

export const WatchTogetherAndPanel: Story = {
  parameters: {
    register: "cinema",
  },
  render: () => {
    useState(() => {
      resetHomeNetworkProbeForTest();
      return true;
    });

    const [hostOpen, setHostOpen] = useState(true);
    const [followerOpen, setFollowerOpen] = useState(true);
    const [mode, setMode] = useState<"host" | "idle">("host");
    const [driftMS, setDriftMS] = useState<number>(18);

    const idleParty: WatchPartyState = {
      ...HOST_PARTY_STATE,
      status: "idle",
      partyID: "",
      isHost: false,
      joinCode: "",
      members: [],
      invited: [],
      requests: [],
      leadOffer: { partyID: "wp-lead-2", item: "film-meridian", declined: false },
    };

    const currentHost = mode === "host" ? HOST_PARTY_STATE : idleParty;

    return (
      <div className="mx-auto flex max-w-6xl flex-col gap-6">
        <div className="flex flex-wrap items-center justify-between gap-4 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-scrim p-5 text-on-scrim">
          <div className="flex items-center gap-4">
            <img
              src={STAGE_ARTWORK}
              alt="The Meridian Protocol"
              className="h-16 w-28 rounded-[var(--radius-control)] object-cover"
            />
            <div className="space-y-1">
              <h1 className="m-0 text-base font-semibold">Watch Together Entry & Sync Drift</h1>
              <p className="m-0 text-sm text-on-scrim/70">
                Home-network launch trigger, host/follower panels, and live drift status badge.
              </p>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <WatchTogetherButton
              mediaID="film-meridian"
              title="The Meridian Protocol"
              positionSeconds={2940}
            />
            <Button
              variant="outline"
              size="sm"
              onClick={() => setMode((m) => (m === "host" ? "idle" : "host"))}
            >
              {mode === "host" ? "Preview Idle Setup" : "Preview Active Host"}
            </Button>
          </div>
        </div>

        <div className="grid gap-6 lg:grid-cols-2">
          <div className="relative min-h-[540px] rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-scrim p-5 text-on-scrim">
            <div className="flex items-center justify-between gap-3">
              <div className="space-y-1">
                <h2 className="m-0 text-sm font-semibold">
                  {mode === "host" ? "Host Watch Party Panel" : "Start / Join Watch Party"}
                </h2>
                <div className="flex flex-wrap gap-1.5">
                  <Button variant="outline" size="sm" onClick={() => setDriftMS(12)}>
                    In sync
                  </Button>
                  <Button variant="outline" size="sm" onClick={() => setDriftMS(120)}>
                    Adjusting (+120 ms)
                  </Button>
                  <Button variant="outline" size="sm" onClick={() => setDriftMS(1400)}>
                    Catching up (+1.4 s)
                  </Button>
                </div>
              </div>
              <WatchPartyPanel
                party={currentHost}
                open={hostOpen}
                onOpenChange={setHostOpen}
                onStart={async () => {
                  setMode("host");
                  return true;
                }}
                onLeave={() => setMode("idle")}
              />
            </div>

            <div className="relative mt-4 h-28">
              <WatchPartySyncIndicator
                playback="playing"
                driftMS={driftMS}
                needsTap={false}
                onResume={() => {}}
              />
            </div>
          </div>

          <div className="relative min-h-[540px] rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-scrim p-5 text-on-scrim">
            <div className="flex items-center justify-between gap-3">
              <div className="space-y-1">
                <h2 className="m-0 text-sm font-semibold">Follower Screen (Lead Sync)</h2>
                <Badge variant="secondary">Muted follower · Display delay trim</Badge>
              </div>
              <WatchPartyPanel
                party={FOLLOWER_PARTY_STATE}
                open={followerOpen}
                onOpenChange={setFollowerOpen}
                onStart={async () => true}
                onLeave={() => {}}
              />
            </div>
          </div>
        </div>
      </div>
    );
  },
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(
        canvas.getByRole("button", { name: /Watch The Meridian Protocol together/i }),
      ).toBeInTheDocument();
    });

    await userEvent.click(canvas.getByRole("button", { name: "Adjusting (+120 ms)" }));
    await waitFor(() => {
      expect(canvasElement.textContent).toContain("Adjusting +120 ms");
    });

    await userEvent.click(canvas.getByRole("button", { name: "Preview Idle Setup" }));
    await waitFor(() => {
      expect(canvas.getByRole("button", { name: "Start a Watch Party" })).toBeInTheDocument();
    });

    await userEvent.click(canvas.getByRole("button", { name: "Preview Active Host" }));
    await waitFor(() => {
      expect(canvas.getByText("7K4M2P")).toBeInTheDocument();
    });
  },
};

export const HostLivePanels: Story = {
  render: () => {
    const [session, setSession] = useState<PartySession>(() => buildStoryPartySession());
    const [notice, setNotice] = useState<string>("Stage healthy · 2 screens connected");

    const run: RunPartyOp = async (op, success) => {
      const next = await op();
      if (next) setSession(next);
      if (success) setNotice(success);
      return true;
    };

    return (
      <div className="mx-auto flex max-w-6xl flex-col gap-5 bf-party">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h1 className="m-0 text-lg font-semibold">Host Live Control Panels</h1>
            <p className="m-0 text-sm text-[var(--text-muted)]">
              Monitor transport, multi-screen sync, song search, rotation, and singers.
            </p>
          </div>
          <Badge variant="secondary" role="status">
            {notice}
          </Badge>
        </div>
        <div className="bf-party-band">
          <PartyMonitor
            session={session}
            run={run}
            ranges={STORY_KARAOKE_RANGES}
            serverNow={() => Date.now()}
          />
          <PartyScreens session={session} run={run} />
        </div>
        <div className="bf-party-lower">
          <PartyFind session={session} run={run} />
          <PartyRotation session={session} run={run} />
        </div>
        <PartyPeople session={session} run={run} />
      </div>
    );
  },
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByText("Sodium Lamps")).toBeInTheDocument();
      expect(canvas.getByText("Stage Display (Living Room TV)")).toBeInTheDocument();
    });

    const pauseButton = canvas.getByRole("button", { name: "Pause" });
    await userEvent.click(pauseButton);
    await waitFor(() => {
      expect(canvas.getByRole("button", { name: "Play" })).toBeInTheDocument();
    });
  },
};

export const PartyHostView: Story = {
  parameters: {
    initialEntries: ["/party"],
  },
  render: () => (
    <RegisterProvider>
      <Routes>
        <Route path="*" element={<PartyHostPage />} />
      </Routes>
    </RegisterProvider>
  ),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByText("K7M4P2")).toBeInTheDocument();
      expect(canvas.getByText("Amber Wave")).toBeInTheDocument();
    });
  },
};

export const PartyHostStartSetup: Story = {
  parameters: {
    initialEntries: ["/party"],
    mockHandlers: {
      PartySession: () => ({ partySession: null }),
    },
  },
  render: () => (
    <RegisterProvider>
      <Routes>
        <Route path="*" element={<PartyHostPage />} />
      </Routes>
    </RegisterProvider>
  ),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByRole("button", { name: /Start party/i })).toBeInTheDocument();
    });
  },
};

export const PartyStageActive: Story = {
  parameters: {
    register: "cinema",
    initialEntries: ["/party/stage/party-1"],
    mockHandlers: {
      PartyStage: () => {
        const stage = buildStoryPartyStage();
        return {
          partyStage: {
            ...stage,
            playback: stage.playback
              ? {
                  ...stage.playback,
                  state: "paused",
                  positionMS: 0,
                }
              : null,
          },
        };
      },
      "/api/playback-info": () => ({
        mediaID: "kar-sodium-lamps",
        mediaClass: "video",
        decision: "direct-play",
        streams: [{ kind: "direct-play", url: STORY_STAGE_WEBM_DATA_URI }],
        durationSeconds: 251,
        audioTracks: [],
        captionTracks: [],
        adjustment: { pitchShiftSemitones: 1, tempo: 1 },
      }),
    },
  },
  render: () => (
    <div className="min-h-[680px] overflow-hidden rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-scrim">
      <Routes>
        <Route path="/party/stage/:sessionID" element={<PartyStagePage />} />
      </Routes>
    </div>
  ),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByText("Sodium Lamps")).toBeInTheDocument();
      expect(canvas.getByText("K7M4P2")).toBeInTheDocument();
    });
    expect(canvasElement.textContent).not.toContain("This can't play right now");
  },
};

export const PartyStageIdle: Story = {
  parameters: {
    register: "cinema",
    initialEntries: ["/party/stage/party-1"],
    mockHandlers: {
      PartyStage: () => {
        const stage = buildStoryPartyStage();
        return {
          partyStage: {
            ...stage,
            current: null,
            playback: null,
          },
        };
      },
    },
  },
  render: () => (
    <div className="min-h-[680px] overflow-hidden rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-scrim">
      <Routes>
        <Route path="/party/stage/:sessionID" element={<PartyStagePage />} />
      </Routes>
    </div>
  ),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByText("K7M4P2")).toBeInTheDocument();
      expect(canvas.getByText("Amber Wave")).toBeInTheDocument();
    });
  },
};
