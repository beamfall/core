import type { Meta, StoryObj } from "@storybook/react-vite";
import { type ReactNode, useState } from "react";
import { expect, userEvent, waitFor, within } from "storybook/test";
import { ControlRow, Fieldset, PresetSelect } from "@/components/beamfall/workbench";
import type { DeviceInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import {
  CONSOLE_OPS_MOCK_HANDLERS,
  STORY_BOUND_DEVICE,
  STORY_PLAYER_PROFILE_CHOICES,
  STORY_UNBOUND_DEVICE,
} from "@/storybook/mockConsoleOps";
import { PairingRequestsProvider } from "./lib/pairingRequests";
import { Section } from "./Section";
import { AccessAdmin, ScheduleAdmin } from "./sections/AccessAdmin";
import { ApiCredentials } from "./sections/ApiCredentials";
import { DevicePlayerBinding, devicePlayerBoundText } from "./sections/DevicePlayerBinding";
import { DeviceUploadGrants } from "./sections/DeviceUploadGrants";
import { JellyfinCompat } from "./sections/JellyfinCompat";
import { LibraryRequests } from "./sections/LibraryRequests";
import { ProfilesAccess } from "./sections/ProfilesAccess";
import { useBitratePresets } from "./sections/RemoteAccessBitrate";
import { SignInSecurity } from "./sections/SignInSecurity";
import { Webhooks } from "./sections/Webhooks";

function ConsoleStoryFrame({ children }: { children: ReactNode }) {
  return <div className="console-area mx-auto max-w-5xl space-y-8">{children}</div>;
}

const meta: Meta = {
  title: "Console/Access, Security & Integrations",
  tags: ["autodocs"],
  parameters: {
    register: "console",
    mockHandlers: {
      ...CONSOLE_OPS_MOCK_HANDLERS,
      "/api/console/request-bridge": ({ method }: { method: string }) => {
        if (method === "GET") {
          return {
            config: {
              enabled: true,
              mode: "seerr",
              seerrURL: "https://seerr.example.com",
              hasAPIKey: true,
              maskedAPIKey: "••••4821",
              autoApprove: false,
            },
            requests: [
              {
                id: "libreq-1",
                profileID: "profile-alex",
                profileName: "Alex",
                mediaType: "movie",
                externalID: "603",
                title: "The Matrix",
                year: 1999,
                posterURL: "",
                overview: "",
                seasons: [],
                status: "pending",
                inLibrary: false,
                createdAt: "2026-12-15T10:00:00Z",
                updatedAt: "2026-12-15T10:00:00Z",
              },
              {
                id: "libreq-2",
                profileID: "profile-sam",
                profileName: "Sam",
                mediaType: "tv",
                externalID: "95396",
                title: "Severance",
                year: 2022,
                posterURL: "",
                overview: "",
                seasons: [1, 2],
                status: "available",
                inLibrary: true,
                localEntityID: "show-severance",
                createdAt: "2026-12-14T16:30:00Z",
                updatedAt: "2026-12-15T08:00:00Z",
              },
            ],
          };
        }
        return undefined;
      },
    },
  },
};

export default meta;

type Story = StoryObj;

export const AccessAdministration: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <PairingRequestsProvider>
        <AccessAdmin />
      </PairingRequestsProvider>
    </ConsoleStoryFrame>
  ),
};

export const ApiCredentialsManagement: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <ApiCredentials />
    </ConsoleStoryFrame>
  ),
};

function DevicePlayerBindingStory() {
  const t = useT();
  const [devices, setDevices] = useState<DeviceInfo[]>([STORY_UNBOUND_DEVICE, STORY_BOUND_DEVICE]);

  return (
    <Section heading="consoleDevicePlayerHeading" lead="consoleDevicePlayerBindLead">
      <div className="console-card console-card-pad divide-y divide-[var(--border-hairline)]">
        {devices.map((device) => {
          const boundText = devicePlayerBoundText(device, STORY_PLAYER_PROFILE_CHOICES, t);
          return (
            <div
              key={device.deviceID}
              className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0"
            >
              <div className="min-w-0 space-y-0.5">
                <p className="m-0 text-sm font-medium">{device.name}</p>
                {boundText && <p className="m-0 text-xs text-muted-foreground">{boundText}</p>}
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <DevicePlayerBinding
                  device={device}
                  players={STORY_PLAYER_PROFILE_CHOICES}
                  onChanged={() => {
                    setDevices((prev) => [...prev]);
                  }}
                />
              </div>
            </div>
          );
        })}
      </div>
    </Section>
  );
}

export const DevicePlayerBindingControls: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <DevicePlayerBindingStory />
    </ConsoleStoryFrame>
  ),
};

export const DeviceUploadGrantsList: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <DeviceUploadGrants />
    </ConsoleStoryFrame>
  ),
};

export const JellyfinCompatibility: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <JellyfinCompat />
    </ConsoleStoryFrame>
  ),
};

export const LibraryRequestsAdministration: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <LibraryRequests />
    </ConsoleStoryFrame>
  ),
};

export const ProfilesAccessAndSchedules: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <ProfilesAccess />
    </ConsoleStoryFrame>
  ),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    const trigger = await canvas.findByRole("combobox", { name: "Profile" });
    await userEvent.click(trigger);
    const option = await within(document.body).findByRole("option", { name: "Living Room Kids" });
    await userEvent.click(option);
    await waitFor(() => {
      expect(canvas.getByRole("button", { name: "Save library access" })).toBeInTheDocument();
    });
  },
};

export const ScheduleAdministration: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <ScheduleAdmin />
    </ConsoleStoryFrame>
  ),
};

function RemoteAccessBitrateStory() {
  const t = useT();
  const [bps, setBps] = useState(8_000_000);
  const bitrate = useBitratePresets();
  return (
    <Section heading="remoteAccessHeading" lead="accessHelpRemoteAccessLead">
      <Fieldset title="accessHelpRemoteCapLabel" help="accessHelpServerRemoteCapTip">
        <ControlRow
          label="accessHelpRemoteCapLabel"
          tip="accessHelpServerRemoteCapTip"
          control={
            <PresetSelect
              id="story-remote-bitrate-limit"
              value={bps}
              presets={bitrate.presets}
              format={bitrate.format}
              aria-label={t("accessHelpRemoteCapLabel")}
              onChange={setBps}
            />
          }
        />
      </Fieldset>
    </Section>
  );
}

export const RemoteAccessBitratePresets: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <RemoteAccessBitrateStory />
    </ConsoleStoryFrame>
  ),
};

export const SignInSecuritySettings: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <SignInSecurity />
    </ConsoleStoryFrame>
  ),
};

export const WebhooksAndDeliveries: Story = {
  render: () => (
    <ConsoleStoryFrame>
      <Webhooks />
    </ConsoleStoryFrame>
  ),
};
