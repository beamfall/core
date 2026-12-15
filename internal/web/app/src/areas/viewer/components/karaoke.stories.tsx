import type { Meta, StoryObj } from "@storybook/react-vite";
import { Mic2, Sparkles } from "lucide-react";
import { useState } from "react";
import { expect, userEvent, waitFor, within } from "storybook/test";
import { Badge } from "@/components/ui/badge";
import { Switch } from "@/components/ui/switch";
import type { PartySession } from "@/lib/graphql";
import {
  buildStoryPartySession,
  createSquareArtSvgDataUri,
  STORY_KARAOKE_RANGES,
} from "@/storybook/fixtures";
import type { PlaybackAdjustment } from "../lib/playback";
import type { RunPartyOp } from "../party/usePartyHost";
import { KaraokeControls } from "../player/KaraokeControls";
import { KaraokeLibraryView } from "./KaraokeLibraryView";
import { KaraokeSongbook } from "./KaraokeSongbook";

const meta: Meta = {
  title: "Features/Karaoke",
  tags: ["autodocs"],
  parameters: {
    register: "cinema",
  },
};

export default meta;

type Story = StoryObj;

const KARAOKE_STAGE_ART = createSquareArtSvgDataUri(
  "Sodium Lamps",
  "Nordic Signal · Key +1 · 105%",
  "kar-sodium-lamps",
);

export const KaraokeControlsBar: Story = {
  render: () => {
    const [adjustment, setAdjustment] = useState<PlaybackAdjustment>({
      pitchShiftSemitones: 1,
      tempo: 1.05,
    });
    const [vocalReduction, setVocalReduction] = useState(true);
    const [applied, setApplied] = useState<boolean | null>(true);

    return (
      <div className="mx-auto flex max-w-4xl flex-col gap-6">
        <div className="flex flex-wrap items-center justify-between gap-4 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-scrim p-5 text-on-scrim">
          <div className="flex items-center gap-4">
            <img
              src={KARAOKE_STAGE_ART}
              alt="Sodium Lamps"
              className="size-16 rounded-[var(--radius-control)] object-cover"
            />
            <div className="space-y-1">
              <div className="flex flex-wrap items-center gap-2">
                <h2 className="m-0 text-base font-semibold">Sodium Lamps</h2>
                <Badge variant="secondary">
                  <Mic2 aria-hidden className="mr-1 size-3" />
                  {vocalReduction ? "Vocal reduction on" : "Guide vocal active"}
                </Badge>
                <Badge variant={applied === false ? "outline" : "default"}>
                  <Sparkles aria-hidden className="mr-1 size-3" />
                  {applied === false ? "Passthrough stream" : "Live DSP active"}
                </Badge>
              </div>
              <p className="m-0 text-sm text-on-scrim/70">
                Nordic Signal · UltraStar · Key{" "}
                {(adjustment.pitchShiftSemitones ?? 0) > 0
                  ? `+${adjustment.pitchShiftSemitones}`
                  : (adjustment.pitchShiftSemitones ?? 0)}{" "}
                · {Math.round((adjustment.tempo ?? 1) * 100)}%
              </p>
            </div>
          </div>

          <KaraokeControls
            ranges={STORY_KARAOKE_RANGES}
            adjustment={adjustment}
            applied={applied}
            onChange={setAdjustment}
          />
        </div>

        <div className="flex flex-wrap items-center justify-between gap-4 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
          <label className="flex items-center gap-2.5 text-sm font-medium">
            <Switch checked={vocalReduction} onCheckedChange={setVocalReduction} />
            Vocal reduction (instrumental lead)
          </label>
          <label className="flex items-center gap-2.5 text-sm font-medium">
            <Switch
              checked={applied === true}
              onCheckedChange={(checked) => setApplied(checked ? true : false)}
            />
            Server adjustment applied
          </label>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-4 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-scrim p-4 text-on-scrim">
          <span className="text-sm font-medium">
            Unapplied stream fallback (client keeps requested target visible)
          </span>
          <KaraokeControls
            ranges={STORY_KARAOKE_RANGES}
            adjustment={{ pitchShiftSemitones: -2, tempo: 0.9 }}
            applied={false}
            onChange={() => {}}
          />
        </div>
      </div>
    );
  },
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    const keyUp = canvas.getAllByRole("button", { name: "Raise the key by a semitone" })[0];
    await userEvent.click(keyUp);
    await waitFor(() => {
      expect(canvasElement.textContent).toContain("Key +2");
    });

    const tempoUp = canvas.getAllByRole("button", { name: "Speed up by 5%" })[0];
    await userEvent.click(tempoUp);
    await waitFor(() => {
      expect(canvasElement.textContent).toContain("Tempo 110%");
    });
  },
};

export const KaraokeSongbookPopulated: Story = {
  render: () => {
    const [session, setSession] = useState<PartySession | null>(() => buildStoryPartySession());
    const [lastNotice, setLastNotice] = useState<string>("Ready to queue songs");

    const run: RunPartyOp = async (op, success) => {
      const next = await op();
      if (next) setSession(next);
      if (success) setLastNotice(success);
      return true;
    };

    return (
      <div className="mx-auto flex max-w-4xl flex-col gap-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h1 className="m-0 text-lg font-semibold">Karaoke Songbook</h1>
          <Badge variant="secondary" role="status">
            {lastNotice}
          </Badge>
        </div>
        <KaraokeSongbook libraryID="lib-karaoke" session={session} run={run} />
      </div>
    );
  },
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByText("Sodium Lamps")).toBeInTheDocument();
    });

    const letterC = canvas.getByRole("button", { name: "C, 2 titles" });
    expect(letterC).toBeInTheDocument();
    expect(canvasElement.innerHTML).not.toContain("NaN titles");

    const duetFilter = canvas.getByRole("button", { name: /Duet/ });
    await userEvent.click(duetFilter);
    await waitFor(() => {
      expect(duetFilter).toHaveAttribute("aria-pressed", "true");
    });

    await userEvent.click(duetFilter);
    await waitFor(() => {
      expect(canvas.getByText("Amber Wave")).toBeInTheDocument();
    });
  },
};

export const KaraokeSongbookEmpty: Story = {
  parameters: {
    dataState: "empty",
  },
  render: () => {
    const run: RunPartyOp = async () => false;
    return (
      <div className="mx-auto flex max-w-4xl flex-col gap-4">
        <h1 className="m-0 text-lg font-semibold">Empty Songbook</h1>
        <KaraokeSongbook libraryID="lib-karaoke" session={null} run={run} />
      </div>
    );
  },
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByText(/This Library has no songs yet/i)).toBeInTheDocument();
    });
  },
};

export const KaraokeLibraryWorkspace: Story = {
  render: () => (
    <div className="mx-auto max-w-6xl space-y-4">
      <h1 className="m-0 text-lg font-semibold">Karaoke Library & Live Party Rail</h1>
      <KaraokeLibraryView libraryID="lib-karaoke" />
    </div>
  ),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByText("K7M4P2")).toBeInTheDocument();
      expect(canvas.getAllByText("Amber Wave").length).toBeGreaterThanOrEqual(1);
    });
  },
};
