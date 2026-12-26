import type { Meta, StoryObj } from "@storybook/react-vite";
import { Server } from "lucide-react";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import {
  type BadgeState,
  CollapsibleCard,
  ControlRow,
  DataTable,
  EmptyLine,
  EmptyState,
  ErrorLine,
  ErrorState,
  Fieldset,
  HelpTip,
  IconHeading,
  ManageField,
  ManageInlineForm,
  ManageSection,
  ManageTable,
  type Preset,
  PresetSelect,
  StatusBadge,
  StatusChip,
  type StatusTone,
  TableSkeletonRows,
  TimeOfDaySelect,
} from "./index";

const meta: Meta = {
  title: "Tier 3 / Workbench",
  tags: ["autodocs"],
};

export default meta;

type Story = StoryObj;

const STATUS_TONES: readonly { tone: StatusTone; label: string }[] = [
  { tone: "neutral", label: "Neutral" },
  { tone: "green", label: "Direct Play" },
  { tone: "amber", label: "Transcoding" },
  { tone: "red", label: "Failed" },
  { tone: "cyan", label: "Remote" },
  { tone: "iris", label: "Restricted" },
];

const BADGE_STATES: readonly { state: BadgeState; label: string }[] = [
  { state: "neutral", label: "Neutral" },
  { state: "green", label: "Green" },
  { state: "amber", label: "Amber" },
  { state: "red", label: "Red" },
  { state: "cyan", label: "Cyan" },
  { state: "restricted", label: "Restricted" },
  { state: "revealed", label: "Revealed" },
];

export const StatusChips: Story = {
  render: () => (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-2">
        {STATUS_TONES.map(({ tone, label }) => (
          <StatusChip key={tone} tone={tone}>
            {label}
          </StatusChip>
        ))}
      </div>
      <div className="flex flex-wrap items-center gap-2">
        {STATUS_TONES.map(({ tone, label }) => (
          <StatusChip key={tone} tone={tone} dot={false}>
            {label} (no dot)
          </StatusChip>
        ))}
      </div>
    </div>
  ),
};

export const StatusBadges: Story = {
  render: () => (
    <div className="flex flex-wrap items-center gap-2">
      {BADGE_STATES.map(({ state, label }) => (
        <StatusBadge key={state} state={state}>
          {label}
        </StatusBadge>
      ))}
    </div>
  ),
};

export const DataTables: Story = {
  render: () => (
    <div className="flex max-w-2xl flex-col gap-6">
      <DataTable
        columns={[
          { key: "device", label: "Device" },
          { key: "status", label: "Status" },
          { key: "bitrate", label: "Bitrate (Mbps)", numeric: true },
        ]}
      >
        <TableRow>
          <TableCell className="font-medium">Living Room Apple TV</TableCell>
          <TableCell>
            <StatusChip tone="green">Direct Play</StatusChip>
          </TableCell>
          <TableCell className="text-end" data-numeric>
            42.4
          </TableCell>
        </TableRow>
        <TableRow>
          <TableCell className="font-medium">Bedroom Pixel Tablet</TableCell>
          <TableCell>
            <StatusChip tone="cyan">Remote</StatusChip>
          </TableCell>
          <TableCell className="text-end" data-numeric>
            12.0
          </TableCell>
        </TableRow>
        <TableRow>
          <TableCell className="font-medium">Kitchen Browser</TableCell>
          <TableCell>
            <StatusChip tone="amber">Transcoding</StatusChip>
          </TableCell>
          <TableCell className="text-end" data-numeric>
            8.5
          </TableCell>
        </TableRow>
      </DataTable>

      <DataTable
        columns={[
          { key: "job", label: "Job" },
          { key: "progress", label: "Progress" },
        ]}
      >
        <TableSkeletonRows columns={2} rows={3} />
      </DataTable>
    </div>
  ),
};

export const HelpTips: Story = {
  render: () => (
    <div className="flex flex-wrap items-center gap-6 py-2">
      <span className="bf-label-with-tip">
        <span className="text-sm font-medium text-[var(--text-primary)]">Accent colour</span>
        <HelpTip label="Accent colour" text="manageNavAccentHelp" />
      </span>
      <span className="bf-label-with-tip">
        <span className="text-sm font-medium text-[var(--text-primary)]">Media IDs</span>
        <HelpTip label="Media IDs" text="manageBulkMediaIdsHelp" />
      </span>
    </div>
  ),
};

const INTERVAL_PRESETS: Preset[] = [
  { value: 15, label: "Every 15 minutes" },
  { value: 60, label: "Every hour" },
  { value: 360, label: "Every 6 hours" },
  { value: 1440, label: "Daily" },
];

export const PresetSelects: Story = {
  render: () => {
    const [interval, setInterval] = useState(45);
    const [minute, setMinute] = useState(120);
    return (
      <div className="flex flex-wrap items-end gap-6">
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="story-preset-interval">Scan interval (includes custom 45m)</Label>
          <PresetSelect
            id="story-preset-interval"
            value={interval}
            presets={INTERVAL_PRESETS}
            format={(minutes) => `Every ${minutes} minutes`}
            onChange={setInterval}
          />
        </div>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="story-preset-time">Scheduled maintenance window</Label>
          <TimeOfDaySelect id="story-preset-time" value={minute} onChange={setMinute} endOfDay />
        </div>
      </div>
    );
  },
};

export const EmptyAndErrorStates: Story = {
  render: () => {
    const [attempts, setAttempts] = useState(0);
    return (
      <div className="grid max-w-2xl gap-6">
        <div className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
          <EmptyState message="manageNoLibraries" />
        </div>

        <div className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
          <ErrorState
            message="backupKeyUnavailable"
            detail="updateBackupRequired"
            onRetry={() => setAttempts((count) => count + 1)}
            back={{ label: "back", onAction: () => {} }}
          />
          {attempts > 0 && (
            <p className="mb-0 mt-3 text-xs text-[var(--text-muted)]" role="status">
              Retry triggered {attempts} time(s).
            </p>
          )}
        </div>
      </div>
    );
  },
};

export const InlineFeedbackLines: Story = {
  render: () => (
    <div className="max-w-xl space-y-4 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
      <div>
        <Label htmlFor="story-inline-error">Library mount path</Label>
        <Input id="story-inline-error" defaultValue="/invalid/path" aria-invalid />
        <ErrorLine message="Directory does not exist on the host filesystem." />
      </div>
      <div className="border-t border-[var(--border-hairline)] pt-3">
        <EmptyLine message="No custom metadata rules configured for this library." />
      </div>
    </div>
  ),
};

export const ManageFormsAndSections: Story = {
  parameters: {
    register: "manage",
  },
  render: () => {
    const [libraryTitle, setLibraryTitle] = useState("Arctic Cinema");
    const [backgroundWorkers, setBackgroundWorkers] = useState(true);
    return (
      <div className="mx-auto max-w-3xl space-y-6">
        <IconHeading
          icon={Server}
          title="Workbench Headings & Forms"
          lead="Shared Manage and Console page framing, fieldsets, and inline table forms."
        />

        <ManageSection
          title="Libraries"
          lead="Manage media sources and metadata overrides."
          actions={<StatusBadge state="green">healthy</StatusBadge>}
        >
          <ManageInlineForm className="mb-4">
            <ManageField
              id="story-manage-library-title"
              label="Library name"
              tip="manageNavAccentHelp"
              setting="libraryTitle"
            >
              <Input
                id="story-manage-library-title"
                value={libraryTitle}
                onChange={(event) => setLibraryTitle(event.target.value)}
              />
            </ManageField>
            <Button type="button" size="sm">
              Save
            </Button>
          </ManageInlineForm>

          <ManageTable>
            <TableHeader>
              <TableRow>
                <TableHead>Library</TableHead>
                <TableHead>Root</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              <TableRow>
                <TableCell className="font-medium">{libraryTitle}</TableCell>
                <TableCell className="font-mono text-xs">/media/cinema</TableCell>
              </TableRow>
            </TableBody>
          </ManageTable>
        </ManageSection>

        <CollapsibleCard
          title="Advanced Transcoding Policy"
          lead="Optional hardware acceleration controls."
          defaultOpen
        >
          <Fieldset title="consolePlaybackHeading">
            <ControlRow
              label="consoleConfigBackgroundWorkers"
              control={
                <Switch
                  aria-label="Background workers"
                  checked={backgroundWorkers}
                  onCheckedChange={setBackgroundWorkers}
                />
              }
            />
          </Fieldset>
        </CollapsibleCard>
        <CollapsibleCard
          flush
          level={3}
          className="is-row"
          title="Library scan"
          lead="Cinema · Next due: 04:30"
        >
          <p className="text-sm text-muted-foreground">Every day at 04:30</p>
        </CollapsibleCard>
      </div>
    );
  },
};
