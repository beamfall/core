import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import {
  FieldButton,
  FieldHint,
  FieldInput,
  FieldLabel,
  FieldLegend,
  GlassCard,
  HairlineList,
  HairlineRows,
  OptionRadio,
  OptionRow,
  PageShell,
  PrimaryAction,
  SecondaryAction,
  SurfaceHeading,
  SurfaceInset,
  SurfaceSection,
  Wordmark,
} from "./index";

const meta: Meta = {
  title: "Tier 3 / Surface",
  tags: ["autodocs"],
};

export default meta;

type Story = StoryObj;

export const Wordmarks: Story = {
  render: () => (
    <div className="flex flex-col gap-4">
      <div className="inline-flex items-center gap-3 text-[var(--text-primary)]">
        <Wordmark label="Beamfall" />
        <span className="text-sm text-[var(--text-muted)]">Current color mask wordmark</span>
      </div>
      <div className="inline-flex items-center gap-3 text-[var(--accent-fg)]">
        <Wordmark label="Beamfall accent" />
        <span className="text-sm text-[var(--text-muted)]">Accent tinted wordmark</span>
      </div>
    </div>
  ),
};

export const EmbeddedPageShell: Story = {
  render: () => {
    const [pin, setPin] = useState("");
    return (
      <PageShell embedded width="narrow">
        <GlassCard>
          <SurfaceHeading
            level={2}
            title="Unlock server settings"
            lead="Confirm the administrator password to access host settings and system logs."
          />
          <form onSubmit={(event) => event.preventDefault()} className="flex flex-col gap-5">
            <div>
              <FieldLabel htmlFor="story-surface-password">Administrator password</FieldLabel>
              <FieldInput
                id="story-surface-password"
                type="password"
                value={pin}
                onChange={(e) => setPin(e.target.value)}
                placeholder="Enter password"
              />
              <FieldHint>Unlocks Console actions for this browser session.</FieldHint>
            </div>
            <div className="flex items-center justify-end gap-2">
              <SecondaryAction>Cancel</SecondaryAction>
              <PrimaryAction type="submit">Unlock</PrimaryAction>
            </div>
          </form>
        </GlassCard>
      </PageShell>
    );
  },
};

export const FullPageShell: Story = {
  render: () => {
    const [mode, setMode] = useState<"local" | "remote">("local");
    return (
      <PageShell suffix="Server setup" width="wide">
        <GlassCard>
          <SurfaceHeading
            level={1}
            title="Choose network access"
            lead="Decide how household devices reach this Beamfall server."
          />
          <HairlineRows>
            <OptionRow>
              <OptionRadio
                name="story-setup-access"
                checked={mode === "local"}
                onChange={() => setMode("local")}
              />
              <div>
                <div className="font-medium text-[var(--text-primary)]">Local network only</div>
                <div className="text-dense text-[var(--text-muted)]">
                  Devices on your home Wi-Fi or LAN connect directly without relay.
                </div>
              </div>
            </OptionRow>
            <OptionRow>
              <OptionRadio
                name="story-setup-access"
                checked={mode === "remote"}
                onChange={() => setMode("remote")}
              />
              <div>
                <div className="font-medium text-[var(--text-primary)]">Local + remote access</div>
                <div className="text-dense text-[var(--text-muted)]">
                  Allow enrolled browsers outside your home network to stream media.
                </div>
              </div>
            </OptionRow>
          </HairlineRows>
          <SurfaceSection className="flex items-center justify-between gap-3">
            <SecondaryAction>Back</SecondaryAction>
            <PrimaryAction>Continue</PrimaryAction>
          </SurfaceSection>
        </GlassCard>
      </PageShell>
    );
  },
};

export const GlassCardsAndHeadings: Story = {
  render: () => {
    const [folderPath, setFolderPath] = useState("/srv/media/cinema");
    return (
      <div className="max-w-lg">
        <GlassCard>
          <SurfaceHeading
            level={2}
            focusTarget
            title="Mount Media Folder"
            lead="Select a read-only folder on the host to scan into your new library."
          />
          <fieldset className="m-0 border-0 p-0">
            <FieldLegend>Folder path</FieldLegend>
            <div className="flex items-center gap-2">
              <FieldInput
                aria-label="Folder path"
                value={folderPath}
                onChange={(event) => setFolderPath(event.target.value)}
              />
              <FieldButton onClick={() => setFolderPath("/srv/media/flac")}>Browse…</FieldButton>
            </div>
          </fieldset>
          <SurfaceInset className="mt-4 p-4">
            <HairlineList>
              <li className="py-2 font-mono text-xs text-[var(--text-secondary)]">
                /srv/media/cinema
              </li>
              <li className="py-2 font-mono text-xs text-[var(--text-secondary)]">
                /srv/media/flac
              </li>
            </HairlineList>
          </SurfaceInset>
          <SurfaceSection className="flex justify-end gap-2">
            <SecondaryAction>Change folder</SecondaryAction>
            <PrimaryAction>Add library</PrimaryAction>
          </SurfaceSection>
        </GlassCard>
      </div>
    );
  },
};
