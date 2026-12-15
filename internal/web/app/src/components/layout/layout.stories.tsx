import type { Meta, StoryObj } from "@storybook/react-vite";
import { Play, Plus, RefreshCw, Settings } from "lucide-react";
import { useState } from "react";
import { expect, userEvent, within } from "storybook/test";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { createBackdropSvgDataUri, createPosterSvgDataUri } from "@/storybook/fixtures";
import {
  DetailHeroLayout,
  FormField,
  InlineAlert,
  PageContainer,
  type PageContainerWidth,
  PageHeader,
  SettingRow,
  StateView,
} from "./index";

const meta: Meta = {
  title: "Tier 2 / Layout",
  tags: ["autodocs"],
};

export default meta;

type Story = StoryObj;

const WIDTH_TIERS: readonly { width: PageContainerWidth; label: string }[] = [
  { width: "narrow", label: "narrow (max-w-2xl)" },
  { width: "medium", label: "medium (max-w-4xl)" },
  { width: "wide", label: "wide (max-w-7xl)" },
  { width: "full", label: "full (w-full)" },
];

export const PageContainerWidths: Story = {
  render: () => (
    <div className="flex flex-col gap-6">
      {WIDTH_TIERS.map(({ width, label }) => (
        <PageContainer
          key={width}
          width={width}
          className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4"
        >
          <div className="flex items-center justify-between text-sm">
            <span className="font-medium text-[var(--text-primary)]">{label}</span>
            <span className="text-[var(--text-muted)]">data-width="{width}"</span>
          </div>
        </PageContainer>
      ))}
    </div>
  ),
};

export const PageHeaderVariants: Story = {
  render: () => (
    <PageContainer width="medium">
      <PageHeader
        back={{ label: "Back to Library", to: "/library" }}
        title="Collections"
        subtitle="Curated groups shared across profiles on this Beamfall server."
        actions={
          <>
            <Button variant="outline" size="sm">
              <RefreshCw />
              Refresh
            </Button>
            <Button size="sm">
              <Plus />
              New Collection
            </Button>
          </>
        }
      />
      <PageHeader
        back={{ label: "Settings", onClick: () => {} }}
        title="Server Diagnostics"
        actions={
          <Button variant="ghost" size="icon-sm" aria-label="Settings">
            <Settings />
          </Button>
        }
      />
      <PageHeader title="Title Only" subtitle="Compact header without back link or actions." />
    </PageContainer>
  ),
};

interface StateViewKindsArgs {
  emptyTitle: string;
  errorTitle: string;
  errorDescription: string;
  retryLabel: string;
  missingTitle: string;
}

export const StateViewKinds: StoryObj<StateViewKindsArgs> = {
  args: {
    emptyTitle: "No collections yet",
    errorTitle: "Could not load library",
    errorDescription: "Check your server connection and try again.",
    retryLabel: "Try again",
    missingTitle: "Item not found",
  },
  argTypes: {
    emptyTitle: { control: "text", description: "Heading for the empty state" },
    errorTitle: { control: "text", description: "Heading for the error state" },
    errorDescription: { control: "text", description: "Description shown before retrying" },
    retryLabel: { control: "text", description: "Retry button label" },
    missingTitle: { control: "text", description: "Heading for the missing state" },
  },
  render: (args) => {
    const [retried, setRetried] = useState(0);
    return (
      <PageContainer width="medium">
        <div className="grid gap-4 md:grid-cols-3">
          <div className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)]">
            <StateView
              kind="empty"
              title={args.emptyTitle}
              description="Create a manual or smart collection to organize items."
              action={
                <Button variant="outline" size="sm">
                  Create collection
                </Button>
              }
            />
          </div>
          <div className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)]">
            <StateView
              kind="error"
              title={args.errorTitle}
              description={
                retried > 0
                  ? `Retried ${retried} time(s). Server unreachable.`
                  : args.errorDescription
              }
              onRetry={() => setRetried((c) => c + 1)}
              retryLabel={args.retryLabel}
            />
          </div>
          <div className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)]">
            <StateView
              kind="missing"
              title={args.missingTitle}
              description="This media item may have been removed from disk."
              action={
                <Button variant="outline" size="sm">
                  Browse home
                </Button>
              }
            />
          </div>
        </div>
      </PageContainer>
    );
  },
  play: async ({ canvasElement, args }) => {
    const canvas = within(canvasElement);
    const retryButton = canvas.getByRole("button", { name: args.retryLabel });
    await expect(canvas.getByText(args.errorDescription)).toBeInTheDocument();
    await userEvent.click(retryButton);
    await expect(
      canvas.getByText(/Retried 1 time\(s\)\. Server unreachable\./),
    ).toBeInTheDocument();
  },
};

export const InlineAlertTones: Story = {
  render: () => (
    <PageContainer width="narrow">
      <InlineAlert tone="danger">
        Transcoder failed to start: hardware acceleration device could not be opened.
      </InlineAlert>
      <InlineAlert tone="warning">
        Remote access is using relay mode. Direct port forwarding is unavailable.
      </InlineAlert>
      <InlineAlert tone="info">
        Library scan is running in the background. New items appear as they finish.
      </InlineAlert>
      <InlineAlert tone="success">
        Playback preferences saved and synced to your profile.
      </InlineAlert>
    </PageContainer>
  ),
};

export const SettingRows: Story = {
  render: () => {
    const [skipIntros, setSkipIntros] = useState(true);
    const [quality, setQuality] = useState("original");

    return (
      <PageContainer width="narrow">
        <SettingRow
          htmlFor="setting-skip-intros"
          title="Skip opening credits"
          description="Automatically jump past detected intro chapters during playback."
          control={
            <Switch id="setting-skip-intros" checked={skipIntros} onCheckedChange={setSkipIntros} />
          }
        />
        <SettingRow
          htmlFor="setting-quality"
          title="Default streaming quality"
          description="Choose the preferred bitrate ceiling for remote playback."
          control={
            <NativeSelect id="setting-quality" size="sm" value={quality} onValueChange={setQuality}>
              <option value="original">Original (Direct Play)</option>
              <option value="1080p">1080p (12 Mbps)</option>
              <option value="720p">720p (4 Mbps)</option>
            </NativeSelect>
          }
        />
      </PageContainer>
    );
  },
};

interface FormFieldsArgs {
  slugLabel: string;
  slugHint: string;
  slugError: string;
  clearErrorOnInput: boolean;
}

export const FormFields: StoryObj<FormFieldsArgs> = {
  args: {
    slugLabel: "Collection slug",
    slugHint: "Lowercase letters, numbers, and hyphens only.",
    slugError: "A collection slug is required before saving.",
    clearErrorOnInput: true,
  },
  argTypes: {
    slugLabel: { control: "text", description: "Label for the validated slug field" },
    slugHint: { control: "text", description: "Helper hint below the slug field" },
    slugError: {
      control: "text",
      description: "Validation error message (clear to inspect valid state)",
    },
    clearErrorOnInput: {
      control: "boolean",
      description: "Automatically resolve error once non-empty slug is entered",
    },
  },
  render: (args) => {
    const [name, setName] = useState("Weekend Sci-Fi");
    const [slug, setSlug] = useState("");
    const activeError =
      args.clearErrorOnInput && slug.trim().length > 0 ? undefined : args.slugError || undefined;

    return (
      <PageContainer width="narrow">
        <FormField label="Display name">
          <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="Collection" />
        </FormField>

        <FormField
          label="Library root path"
          hint="Absolute path mounted inside the Beamfall server container."
        >
          <Input defaultValue="/media/movies" />
        </FormField>

        <FormField label={args.slugLabel} hint={args.slugHint} error={activeError}>
          <Input
            value={slug}
            onChange={(e) => setSlug(e.target.value)}
            placeholder="weekend-sci-fi"
          />
        </FormField>
      </PageContainer>
    );
  },
  play: async ({ canvasElement, args }) => {
    const canvas = within(canvasElement);
    const slugInput = canvas.getByLabelText(args.slugLabel);
    await expect(slugInput).toHaveAttribute("aria-invalid", "true");
    await expect(canvas.getByRole("alert")).toHaveTextContent(args.slugError);

    await userEvent.type(slugInput, "weekend-sci-fi");
    await expect(slugInput).toHaveValue("weekend-sci-fi");
    await expect(slugInput).not.toHaveAttribute("aria-invalid");
    await expect(canvas.queryByRole("alert")).not.toBeInTheDocument();
  },
};

export const DetailHero: Story = {
  render: () => (
    <PageContainer width="wide">
      <DetailHeroLayout
        back={{ label: "Back", onClick: () => {} }}
        backdrop={
          <div className="bf-detail-backdrop">
            <img
              src={createBackdropSvgDataUri(
                "Orbital Horizon",
                "Sci-Fi Anthology · 2026",
                "orbital-horizon",
              )}
              alt=""
              data-loaded=""
            />
            <div className="bf-detail-scrim" aria-hidden="true" />
          </div>
        }
        hasBackdrop
        eyebrow={
          <span className="text-xs font-semibold text-[var(--text-secondary)]">
            Sci-Fi Anthology
          </span>
        }
        title="Orbital Horizon"
        artwork={
          <img
            src={createPosterSvgDataUri("Orbital Horizon", "2026 · 2h 14m", "orbital-horizon")}
            alt="Orbital Horizon poster"
            className="bf-detail-poster aspect-[2/3] w-44 rounded-[var(--radius-card)] border border-[var(--border-hairline)] object-cover shadow-[var(--elevation-2)]"
          />
        }
        meta={
          <div className="flex flex-wrap gap-2">
            <Badge variant="secondary">2026</Badge>
            <Badge variant="secondary">2h 14m</Badge>
          </div>
        }
        body={
          <p className="m-0 max-w-2xl text-sm text-[var(--text-secondary)]">
            A crew stationed at the edge of the heliosphere decodes a recurring signal from a lost
            survey vessel.
          </p>
        }
        actions={
          <div className="flex flex-wrap gap-2">
            <Button>
              <Play aria-hidden />
              Play
            </Button>
            <Button variant="outline">Watchlist</Button>
          </div>
        }
      />
    </PageContainer>
  ),
};
