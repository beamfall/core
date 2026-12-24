import type { Meta, StoryObj } from "@storybook/react-vite";
import { type ReactNode, useState } from "react";
import { expect, userEvent, waitFor, within } from "storybook/test";
import type { TrashedLibraryInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { initialSetupDraft, type SetupDraft, type SetupProblems } from "@/lib/librarySetup";
import {
  CONSOLE_OPS_MOCK_HANDLERS,
  STORY_LIBRARY_SETUP,
  STORY_TRASHED_LIBRARIES,
} from "@/storybook/mockConsoleOps";
import { createManageMockHandlers, STORY_NAV_OVERRIDE } from "@/storybook/mockManageOps";
import { Section } from "./Section";
import { ActivityLog } from "./sections/ActivityLog";
import { AddLibrary } from "./sections/AddLibrary";
import { AudiobookHealth } from "./sections/AudiobookHealth";
import { Capabilities } from "./sections/Capabilities";
import { DeletedLibraries } from "./sections/DeletedLibraries";
import { FeedDefaults } from "./sections/FeedDefaults";
import { ItemReports } from "./sections/ItemReports";
import { LibraryLock } from "./sections/LibraryLock";
import { RefreshMetadataButton } from "./sections/LibraryRefreshMetadata";
import { LibrarySetupFields } from "./sections/LibrarySetupFields";
import {
  type LiveSourceDraft,
  type LiveSourceErrors,
  LiveSourceFields,
} from "./sections/LiveSourceFields";
import { LiveSourceSettings } from "./sections/LiveSourceSettings";
import { NavOverridePage } from "./sections/NavOverridePage";
import { UpdateAwareness } from "./sections/Operations";
import { OperationsControls } from "./sections/OperationsControls";
import { PhotoMetadataSetting } from "./sections/PhotoMetadataSetting";
import { PlaybackCache } from "./sections/PlaybackCache";
import { PlaybackStalls } from "./sections/PlaybackStalls";
import { PlayHistory } from "./sections/PlayHistory";
import { Retention } from "./sections/Retention";
import { ServerLogs } from "./sections/ServerLogs";

function ConsoleStoryFrame({ children }: { children: ReactNode }) {
  return <div className="console-area mx-auto max-w-5xl space-y-8">{children}</div>;
}

const meta: Meta = {
  title: "Console/System & Operations",
  tags: ["autodocs"],
  parameters: {
    register: "console",
    mockHandlers: CONSOLE_OPS_MOCK_HANDLERS,
  },
};

export default meta;

type Story = StoryObj;

export const ActivityLogView: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <ActivityLog />
    </ConsoleStoryFrame>
  ),
};

export const AddLibraryWizard: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <AddLibrary onCreated={async () => {}} onCancel={() => {}} />
    </ConsoleStoryFrame>
  ),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByText("Cinema")).toBeInTheDocument();
      expect(canvas.getByText("Podcasts & Feeds")).toBeInTheDocument();
    });
  },
};

export const AudiobookHealthIssues: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <AudiobookHealth />
    </ConsoleStoryFrame>
  ),
};

export const CapabilitiesGating: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <Capabilities />
    </ConsoleStoryFrame>
  ),
};

function DeletedLibrariesStory() {
  const [libraries, setLibraries] = useState<TrashedLibraryInfo[]>(STORY_TRASHED_LIBRARIES);
  return (
    <Section heading="libraries">
      <DeletedLibraries
        libraries={libraries}
        onRestored={async (lib) =>
          setLibraries((list) => list.filter((item) => item.id !== lib.id))
        }
        onPurged={async (res) =>
          setLibraries((list) => list.filter((item) => item.id !== res.libraryID))
        }
      />
    </Section>
  );
}

export const DeletedLibrariesTrash: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <DeletedLibrariesStory />
    </ConsoleStoryFrame>
  ),
};

export const ItemReportsInbox: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <ItemReports />
    </ConsoleStoryFrame>
  ),
};

function LibraryLockStory() {
  return (
    <Section heading="libraryLockTitle">
      <div className="grid gap-4 md:grid-cols-2">
        <div className="console-card console-card-pad">
          <LibraryLock libraryID="lib-locked" />
        </div>
        <div className="console-card console-card-pad">
          <LibraryLock libraryID="lib-unlocked" />
        </div>
      </div>
    </Section>
  );
}

export const LibraryLockStates: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <LibraryLockStory />
    </ConsoleStoryFrame>
  ),
};

export const LibraryRefreshMetadataAction: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <Section heading="refreshAllMetadata">
        <div className="console-card console-card-pad">
          <RefreshMetadataButton libraryID="lib-films" />
        </div>
      </Section>
    </ConsoleStoryFrame>
  ),
};

function LibrarySetupFieldsStory() {
  const t = useT();
  const [draft, setDraft] = useState<SetupDraft>(() => {
    const base = initialSetupDraft(STORY_LIBRARY_SETUP);
    return {
      ...base,
      feeds: {
        value: "",
        items: [
          {
            value: "https://feed.syntax.fm/rss",
            label: "Syntax — Tasty Web Development Treats",
          },
        ],
        headers: [],
      },
    };
  });
  const [problems, setProblems] = useState<SetupProblems>({});
  return (
    <Section heading="libraries" lead="addLibraryLeadFeed">
      <div className="console-card console-card-pad">
        <LibrarySetupFields
          idPrefix="story-setup"
          setup={STORY_LIBRARY_SETUP}
          draft={draft}
          problems={problems}
          disabled={false}
          typeName={t("libraryGroupInternet")}
          onChange={(name, entry, nextProblems = []) => {
            setDraft((prev) => ({ ...prev, [name]: entry }));
            setProblems(({ [name]: _cleared, ...rest }) =>
              nextProblems.length > 0 ? { ...rest, [name]: nextProblems } : rest,
            );
          }}
        />
      </div>
    </Section>
  );
}

export const LibrarySetupFieldsForm: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <LibrarySetupFieldsStory />
    </ConsoleStoryFrame>
  ),
};

function LiveSourceFieldsStory() {
  const [draft, setDraft] = useState<LiveSourceDraft>({
    playlistURL: "https://iptv.beamfall.example/lineup.m3u",
    guideURL: "https://iptv.beamfall.example/epg.xml",
    headers: [{ key: 1, name: "X-Lineup-Key", value: "story-token-value" }],
    groups: "Cinema, News, Sports",
  });
  const [errors] = useState<LiveSourceErrors>({});
  return (
    <Section heading="liveSourceHeading">
      <div className="console-card console-card-pad">
        <LiveSourceFields
          idPrefix="story-live-fields"
          draft={draft}
          errors={errors}
          onChange={(next) => setDraft(next)}
        />
      </div>
    </Section>
  );
}

export const LiveSourceFieldsForm: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <LiveSourceFieldsStory />
    </ConsoleStoryFrame>
  ),
};

export const LiveSourceSettingsPanel: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <Section heading="libraries">
        <div className="console-card console-card-pad">
          <LiveSourceSettings libraryID="lib-live" />
        </div>
      </Section>
    </ConsoleStoryFrame>
  ),
};

export const OperationsUpdateAwareness: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <UpdateAwareness />
    </ConsoleStoryFrame>
  ),
};

export const OperationsControlsQueue: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <OperationsControls />
    </ConsoleStoryFrame>
  ),
};

export const PhotoMetadataPrivacy: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <Section heading="libraries">
        <PhotoMetadataSetting />
      </Section>
    </ConsoleStoryFrame>
  ),
};

export const PlayHistoryAndRankings: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <PlayHistory />
    </ConsoleStoryFrame>
  ),
};

export const PlaybackCacheMonitor: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <PlaybackCache />
    </ConsoleStoryFrame>
  ),
};

export const PlaybackStallsDiagnostics: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <PlaybackStalls />
    </ConsoleStoryFrame>
  ),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    const diagnoseButtons = await canvas.findAllByRole("button", { name: /Diagnose/i });
    if (diagnoseButtons[0]) {
      await userEvent.click(diagnoseButtons[0]);
      await waitFor(() => {
        expect(canvas.getByRole("heading", { name: "Diagnosis" })).toBeInTheDocument();
        expect(canvas.getByText("Upload in use")).toBeInTheDocument();
      });
    }
  },
};

export const RetentionRules: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <Retention />
    </ConsoleStoryFrame>
  ),
};

export const ServerLogsTail: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <ServerLogs />
    </ConsoleStoryFrame>
  ),
};

export const NavOverrideView: Story = {
  parameters: { mockHandlers: createManageMockHandlers() },
  render: () => (
    <ConsoleStoryFrame>
      <NavOverridePage />
    </ConsoleStoryFrame>
  ),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByText("Feature Cinema")).toBeInTheDocument();
      expect(
        canvas.getByDisplayValue(STORY_NAV_OVERRIDE.themeAccentColor ?? ""),
      ).toBeInTheDocument();
    });
  },
};

export const FeedDefaultsView: Story = {
  parameters: { mockHandlers: createManageMockHandlers() },
  render: () => (
    <ConsoleStoryFrame>
      <FeedDefaults />
    </ConsoleStoryFrame>
  ),
};
