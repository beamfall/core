import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import type { MediaFileDetail } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import {
  createPosterSvgDataUri,
  STORY_FIX_MATCH_CURRENT,
  STORY_FIX_MATCH_SOURCES,
  STORY_LIBRARIES,
  STORY_MEDIA_DETAILS,
} from "@/storybook/fixtures";
import { AssignChildColumn, type ChildColumn } from "./AssignChildColumn";
import { AssignDialog } from "./AssignDialog";
import { AssignInterruptionNotice, useAssignInterruptionNotice } from "./AssignInterruptionNotice";
import { AssignLibraryPanel } from "./AssignLibraryPanel";
import { AssignIndexInput, AssignOrdinalForm } from "./AssignOrdinalForm";
import { AssignPairingSelect, type ChildChoice } from "./AssignPairingSelect";
import { AssignPanel } from "./AssignPanel";
import { AudiobookCreditsForm } from "./AudiobookCreditsForm";
import { AudiobookSeriesForm } from "./AudiobookSeriesForm";
import { AudiobookTools } from "./AudiobookTools";
import { ordinalLabels } from "./assignOrdinals";
import { type EntityChoice, KindEntityPicker } from "./KindEntityPicker";
import { MediaPartsEditor } from "./MediaPartsEditor";

const meta: Meta = {
  title: "Domain/Assign & Metadata",
  tags: ["autodocs"],
  parameters: {
    register: "manage",
  },
};

export default meta;

type Story = StoryObj;

export const AssignPanelsAndDialogs: Story = {
  render: () => {
    const [lastOutcome, setLastOutcome] = useState<string>("No assignment applied yet.");
    return (
      <div className="mx-auto max-w-4xl space-y-6">
        <section className="space-y-4 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div>
              <h2 className="m-0 text-base font-semibold text-[var(--text-primary)]">
                Match Assignment Panel &amp; Dialog Trigger
              </h2>
              <p className="m-0 text-xs text-[var(--text-muted)]" role="status">
                {lastOutcome}
              </p>
            </div>
            <AssignDialog
              selection={[
                {
                  mediaID: "unm-1",
                  title: "Night Ferry",
                  year: 1998,
                  current: STORY_FIX_MATCH_CURRENT["unm-1"],
                },
              ]}
              onChanged={() => setLastOutcome("Dialog assignment updated.")}
            />
          </div>

          <AssignPanel
            items={[
              {
                mediaID: "unm-1",
                title: "Night Ferry",
                year: 1998,
                current: STORY_FIX_MATCH_CURRENT["unm-1"],
              },
            ]}
            sources={STORY_FIX_MATCH_SOURCES}
            onFinished={(results) =>
              setLastOutcome(`Finished ${results.length} assignment result(s).`)
            }
          />
        </section>
      </div>
    );
  },
};

export const AssignHierarchyAndPairing: Story = {
  render: () => {
    const t = useT();
    const labels = ordinalLabels(["season", "episode"], t);
    const [selectedSeason, setSelectedSeason] = useState("season-1");
    const [indexValue, setIndexValue] = useState("4");
    const [pairingChoice, setPairingChoice] = useState<ChildChoice>({
      key: "ep-3",
      index: "",
    });
    const [ordinalStatus, setOrdinalStatus] = useState<string>("Waiting for ordinal preview.");

    const seasonColumn: ChildColumn = {
      rows: [
        {
          key: "season-1",
          label: "Season 1",
          year: 2026,
          artworkURL: createPosterSvgDataUri("Season 1", "8 Episodes", "season-1"),
          detail: ["8 episodes", "Northern Array"],
        },
        {
          key: "season-2",
          label: "Season 2",
          year: 2027,
          artworkURL: createPosterSvgDataUri("Season 2", "6 Episodes", "season-2"),
          detail: ["6 episodes", "Northern Array"],
        },
      ],
    };

    const episodeRows = [
      { key: "ep-1", label: "Cold Carrier", index: 1, detail: ["46m"] },
      { key: "ep-2", label: "Relay Station 4", index: 2, detail: ["49m"] },
      { key: "ep-3", label: "Icebound Telemetry", detail: ["Missing index"] },
    ];

    return (
      <div className="mx-auto max-w-4xl space-y-6">
        <section className="space-y-4 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
          <h2 className="m-0 text-base font-semibold text-[var(--text-primary)]">
            Hierarchy Columns, Pairing &amp; Ordinals
          </h2>
          <h3 className="m-0 text-sm font-medium text-[var(--text-secondary)]">
            Child Column States
          </h3>
          <div className="grid gap-4 md:grid-cols-3">
            <div className="space-y-2 rounded-lg border border-[var(--border-hairline)] p-3">
              <AssignChildColumn
                label="Seasons (Populated)"
                column={seasonColumn}
                selectedKey={selectedSeason}
                disabled={false}
                onPick={(row) => setSelectedSeason(row.key)}
                onRetry={() => {}}
              />
            </div>
            <div className="space-y-2 rounded-lg border border-[var(--border-hairline)] p-3">
              <AssignChildColumn
                label="Episodes (Empty)"
                column={{ rows: [] }}
                disabled={false}
                onRetry={() => {}}
              />
            </div>
            <div className="space-y-2 rounded-lg border border-[var(--border-hairline)] p-3">
              <AssignChildColumn
                label="Episodes (Failed)"
                column={{ failed: true }}
                disabled={false}
                onRetry={() => {}}
              />
            </div>
          </div>
        </section>

        <section className="grid gap-6 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5 md:grid-cols-2">
          <div className="space-y-3">
            <h3 className="m-0 text-sm font-semibold text-[var(--text-primary)]">
              Manual Ordinal Entry &amp; Index Input
            </h3>
            <AssignIndexInput
              label="Standalone episode index"
              value={indexValue}
              disabled={false}
              onChange={setIndexValue}
            />
            <AssignOrdinalForm
              labels={labels}
              disabled={false}
              onChange={() => {}}
              onCancel={() => setOrdinalStatus("Cancelled ordinal entry.")}
              onPreview={(ordinal) =>
                setOrdinalStatus(
                  `Previewed ${ordinal.sequence || "no sequence"} · #${ordinal.index}`,
                )
              }
            />
            <p className="m-0 text-xs text-[var(--text-muted)]" role="status">
              {ordinalStatus}
            </p>
          </div>

          <div className="space-y-3">
            <h3 className="m-0 text-sm font-semibold text-[var(--text-primary)]">
              Batch Episode Pairing Select
            </h3>
            <AssignPairingSelect
              rows={episodeRows}
              choice={pairingChoice}
              title="Northern.Array.S01E03.mkv"
              indexLabel={labels.index}
              disabled={false}
              onChange={setPairingChoice}
            />
          </div>
        </section>
      </div>
    );
  },
};

function InterruptionTriggerDemo() {
  const notify = useAssignInterruptionNotice();
  return (
    <div className="flex flex-wrap items-center gap-3">
      <Button
        type="button"
        variant="outline"
        size="sm"
        onClick={() => notify?.({ done: 3, total: 5 })}
      >
        Simulate route interruption
      </Button>
      <Badge variant="secondary">Survives route transition</Badge>
    </div>
  );
}

export const AssignFromLibraryAndNotice: Story = {
  render: () => {
    const [finishedCount, setFinishedCount] = useState(0);
    return (
      <AssignInterruptionNotice>
        <div className="mx-auto max-w-3xl space-y-6">
          <section className="space-y-4 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h2 className="m-0 text-base font-semibold text-[var(--text-primary)]">
                From Library Track Filing
              </h2>
              {finishedCount > 0 && (
                <Badge variant="secondary" role="status">
                  Filed {finishedCount} batch(es)
                </Badge>
              )}
            </div>
            <AssignLibraryPanel
              items={[
                {
                  mediaID: "track-trains-1",
                  title: "Overture for Sodium Lamps",
                  sequence: 1,
                  index: 1,
                },
                {
                  mediaID: "track-trains-2",
                  title: "Platform Nine at Dusk",
                  sequence: 1,
                  index: 2,
                },
              ]}
              onFinished={() => setFinishedCount((c) => c + 1)}
            />
          </section>

          <section className="space-y-2 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
            <h2 className="m-0 text-base font-semibold text-[var(--text-primary)]">
              Interruption Notice Provider
            </h2>
            <InterruptionTriggerDemo />
          </section>
        </div>
      </AssignInterruptionNotice>
    );
  },
};

const AUDIOBOOK_PART_FILES: MediaFileDetail[] = [
  {
    mediaID: "book-lighthouse",
    path: "/media/audiobooks/Lighthouse/Part_01_Arrival.m4b",
    contentFingerprint: "sha256:part1",
    versionLabel: "Part 1",
    partOrdinal: 1,
  },
  {
    mediaID: "book-lighthouse",
    path: "/media/audiobooks/Lighthouse/Part_02_Signals.m4b",
    contentFingerprint: "sha256:part2",
    versionLabel: "Part 2",
    partOrdinal: 2,
  },
  {
    mediaID: "book-lighthouse",
    path: "/media/audiobooks/Lighthouse/Part_03_Thaw.m4b",
    contentFingerprint: "sha256:part3",
    versionLabel: "Part 3",
    partOrdinal: 3,
  },
];

export const AudiobookFormsAndPickers: Story = {
  render: () => {
    const [pickedPerson, setPickedPerson] = useState<EntityChoice | null>({
      entityID: "person-elena",
      title: "Elena Rostova",
    });
    const [savedMsg, setSavedMsg] = useState("Ready");

    return (
      <div className="mx-auto max-w-4xl space-y-6">
        <section className="space-y-3 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
          <div className="flex items-center justify-between gap-2">
            <h2 className="m-0 text-base font-semibold text-[var(--text-primary)]">
              Kind Entity Picker
            </h2>
            <span className="text-xs text-[var(--text-muted)]" role="status">
              {savedMsg}
            </span>
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="story-kind-entity-picker">Person in library</Label>
            <KindEntityPicker
              id="story-kind-entity-picker"
              kind="person"
              libraryID="lib-films"
              value={pickedPerson}
              onChange={setPickedPerson}
            />
          </div>
        </section>

        <section className="grid gap-6 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5 md:grid-cols-2">
          <div className="space-y-3">
            <h2 className="m-0 text-base font-semibold text-[var(--text-primary)]">
              Audiobook Series Form
            </h2>
            <AudiobookSeriesForm
              mediaID="book-lighthouse"
              libraryID="lib-audiobooks"
              links={[{ entityID: "series-north", title: "North Sea Chronicles", sequence: "2.5" }]}
              onSaved={() => setSavedMsg("Series membership updated")}
            />
          </div>

          <div className="space-y-3">
            <h2 className="m-0 text-base font-semibold text-[var(--text-primary)]">
              Audiobook Credits Form
            </h2>
            <AudiobookCreditsForm
              mediaID="book-lighthouse"
              libraryID="lib-audiobooks"
              credits={[
                { entityID: "person-elena", title: "Elena Rostova", roles: ["author"] },
                { entityID: "person-marcus", title: "Marcus Thorne", roles: ["narrator"] },
              ]}
              onSaved={() => setSavedMsg("Credits updated")}
            />
          </div>
        </section>
      </div>
    );
  },
};

export const AudiobookToolsAndMediaParts: Story = {
  parameters: {
    mockHandlers: {
      Libraries: () => ({
        libraries: [
          ...STORY_LIBRARIES,
          {
            id: "lib-audiobooks",
            title: "Audiobooks",
            pluginID: "audiobook",
            previewClips: false,
            showOnHome: true,
            restricted: false,
            roots: ["/media/audiobooks"],
            icon: "book",
            defaultIcon: "book",
            mediaClasses: ["audio"],
            capabilities: ["metadata", "artwork"],
            sourceHealth: { state: "healthy", lastSuccessAt: "2026-12-15T04:10:00Z" },
          },
        ],
      }),
      Media: () => ({
        media: {
          ...STORY_MEDIA_DETAILS["film-meridian"],
          id: "book-lighthouse",
          libraryID: "lib-audiobooks",
          title: "The Lighthouse Almanac",
          credits: [
            {
              entityID: "series-north",
              title: "North Sea Chronicles",
              kind: "series",
              archetype: "container",
              relation: "contains-book",
              attributes: { sequence: "2" },
            },
            {
              entityID: "person-elena",
              title: "Elena Rostova",
              kind: "person",
              archetype: "person",
              relation: "credited-on",
              attributes: { role: "author" },
            },
          ],
        },
      }),
      MediaFiles: () => ({
        mediaFiles: AUDIOBOOK_PART_FILES,
      }),
    },
  },
  render: () => (
    <div className="mx-auto max-w-4xl space-y-6">
      <section className="space-y-3">
        <h2 className="m-0 text-base font-semibold text-[var(--text-primary)]">
          Audiobook Tools (Series / Credits / Parts Tabs)
        </h2>
        <AudiobookTools mediaID="book-lighthouse" />
      </section>

      <section className="space-y-3 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
        <h2 className="m-0 text-base font-semibold text-[var(--text-primary)]">
          Multi-Part File Order &amp; Split / Combine Editor
        </h2>
        <h3 className="m-0 text-sm font-medium text-[var(--text-secondary)]">
          Standalone MediaPartsEditor
        </h3>
        <MediaPartsEditor mediaID="book-lighthouse" onChanged={() => {}} />
      </section>
    </div>
  ),
};
