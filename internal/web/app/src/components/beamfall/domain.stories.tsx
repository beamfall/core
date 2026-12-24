import type { Meta, StoryObj } from "@storybook/react-vite";
import { useContext, useState } from "react";
import { Label } from "@/components/ui/label";
import { SessionContext } from "@/lib/sessionContext";
import {
  createAvatarSvgDataUri,
  STORY_LIBRARIES,
  STORY_MEDIA_DETAILS,
  STORY_PROFILES,
} from "@/storybook/fixtures";
import { CinemaBackdrop } from "./CinemaBackdrop";
import { CredentialHelpLink } from "./CredentialHelpLink";
import { EntityMultiPicker, EntityPicker } from "./EntityPicker";
import { DeleteLibraryButton } from "./LibraryDelete";
import { LibraryIconPicker } from "./LibraryIconPicker";
import { RescanAllButton, RescanButton, RescanStatus } from "./LibraryRescan";
import { MediaMetadataEditor } from "./MediaMetadataEditor";
import { MetadataAttributionText } from "./MetadataAttributionText";
import { PinEntryForm } from "./PinEntryForm";
import { PinField } from "./PinField";
import { PinSetupForm } from "./PinSetupForm";
import { AvatarChooser } from "./profile/AvatarChooser";
import { AVATAR_PICTURES, AVATAR_TONES, avatarToken } from "./profile/avatar";
import { type AvatarSize, ProfileAvatar } from "./profile/ProfileAvatar";
import { ProfilePhotoEditor } from "./profile/ProfilePhotoEditor";
import { QrCode } from "./QrCode";
import { RestrictionsPin } from "./RestrictionsPin";
import { ServerActivity } from "./ServerActivity";
import { SourceHealthNote } from "./SourceHealthNote";
import { PathPickerField } from "./workbench/PathPickerField";

const meta: Meta = {
  title: "Domain/Shared Components",
  tags: ["autodocs"],
};

export default meta;

type Story = StoryObj;

const AVATAR_SIZES: readonly AvatarSize[] = ["sm", "md", "lg", "xl"];

const TONE_NAMES = ["Amber", "Aqua", "Green", "Blue", "Violet", "Red", "Teal", "Silver"] as const;

export const ProfileAvatars: Story = {
  render: () => (
    <div className="space-y-8">
      <section className="space-y-3">
        <h2 className="m-0 text-sm font-medium text-[var(--text-muted)]">
          Sizes (sm, md, lg, xl) &amp; Picture Fallback
        </h2>
        <div className="flex flex-wrap items-end gap-6">
          {AVATAR_SIZES.map((size) => (
            <div key={size} className="flex flex-col items-center gap-2">
              <ProfileAvatar
                profile={{ id: `profile-${size}`, name: "Maya Lin" }}
                choice={{ picture: "film", tone: 0 }}
                size={size}
              />
              <span className="text-dense text-[var(--text-muted)]">{size}</span>
            </div>
          ))}
          <div className="flex flex-col items-center gap-2">
            <ProfileAvatar
              profile={{
                id: "profile-photo",
                name: "Maya Lin",
                pictureURL: createAvatarSvgDataUri("Maya Lin", "profile-photo"),
              }}
              choice={{ picture: "star", tone: 3 }}
              size="xl"
            />
            <span className="text-dense text-[var(--text-muted)]">uploaded picture</span>
          </div>
          <div className="flex flex-col items-center gap-2">
            <ProfileAvatar
              profile={{ id: "profile-initial", name: "Soren Vega" }}
              choice={{ picture: null, tone: 4 }}
              size="xl"
            />
            <span className="text-dense text-[var(--text-muted)]">initial</span>
          </div>
        </div>
      </section>

      <section className="space-y-3">
        <h2 className="m-0 text-sm font-medium text-[var(--text-muted)]">All 8 Profile Tones</h2>
        <div className="grid grid-cols-2 gap-4 sm:grid-cols-4 md:grid-cols-8">
          {AVATAR_TONES.map((_tone, index) => {
            const pic = AVATAR_PICTURES[index % AVATAR_PICTURES.length];
            return (
              <div
                key={TONE_NAMES[index]}
                className="flex flex-col items-center gap-2 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-3"
              >
                <ProfileAvatar
                  profile={{
                    id: `tone-${index}`,
                    name: TONE_NAMES[index],
                    avatar: avatarToken({ picture: pic.id, tone: index }),
                  }}
                  size="lg"
                />
                <span className="text-dense text-[var(--text-secondary)]">{TONE_NAMES[index]}</span>
              </div>
            );
          })}
        </div>
      </section>
    </div>
  ),
};

export const CinemaBackdrops: Story = {
  render: () => (
    <div
      data-register="cinema"
      className="relative isolate overflow-hidden rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-root)] p-10"
    >
      <CinemaBackdrop />
      <div className="mx-auto flex max-w-xl flex-col items-center gap-3 text-center">
        <span className="text-dense uppercase tracking-wider text-[var(--text-muted)]">
          Cinema Register Glow
        </span>
        <h2 className="m-0 text-2xl font-semibold text-[var(--text-primary)]">
          Projector Ambient Backdrop
        </h2>
        <p className="m-0 text-sm text-[var(--text-secondary)]">
          Static radial accent glow cast from the top edge of an isolated cinema container.
        </p>
      </div>
    </div>
  ),
};

export const QrCodes: Story = {
  render: () => (
    <div className="flex flex-wrap gap-6">
      <div className="flex min-w-0 max-w-full flex-col items-center gap-4 sm:flex-row rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
        <QrCode
          value="https://beamfall.example/pair?code=BF72-K904"
          label="Device activation QR code for BF72-K904"
          className="size-28 shrink-0 rounded-[var(--radius-sm)]"
        />
        <div className="min-w-0 max-w-full space-y-1 [overflow-wrap:anywhere]">
          <h2 className="m-0 text-base font-medium text-[var(--text-primary)]">
            Living Room TV Pairing
          </h2>
          <p className="m-0 text-dense text-[var(--text-muted)]">
            https://beamfall.example/pair?code=BF72-K904
          </p>
        </div>
      </div>

      <div className="flex min-w-0 max-w-full flex-col items-center gap-4 sm:flex-row rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
        <QrCode
          value="https://beamfall.example/remote/studio-a"
          label="Remote control session QR code"
          className="size-28 shrink-0 rounded-[var(--radius-sm)]"
        />
        <div className="min-w-0 max-w-full space-y-1 [overflow-wrap:anywhere]">
          <h2 className="m-0 text-base font-medium text-[var(--text-primary)]">
            Handheld Remote Link
          </h2>
          <p className="m-0 text-dense text-[var(--text-muted)]">
            https://beamfall.example/remote/studio-a
          </p>
        </div>
      </div>
    </div>
  ),
};

export const MetadataAttribution: Story = {
  render: () => (
    <div className="flex max-w-xl flex-col gap-4 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
      <div className="space-y-1">
        <span className="block text-dense text-[var(--text-muted)]">
          Verified HTTPS Provider Link
        </span>
        <MetadataAttributionText
          className="text-sm font-medium text-[var(--accent)] underline-offset-4 hover:underline"
          attribution={{
            providerName: { en: "TMDB" },
            text: { en: "Metadata & artwork provided by The Movie Database" },
            url: "https://www.themoviedb.org/movie/603",
          }}
        />
      </div>

      <div className="space-y-1">
        <span className="block text-dense text-[var(--text-muted)]">
          Non-HTTPS URL (Degrades to Plain Text)
        </span>
        <MetadataAttributionText
          className="text-sm text-[var(--text-secondary)]"
          attribution={{
            providerName: { en: "Local NFO" },
            text: { en: "Sidecar metadata imported from local archive" },
            url: "http://untrusted.local/nfo",
          }}
        />
      </div>
    </div>
  ),
};

export const CredentialHelpLinks: Story = {
  render: () => (
    <div className="max-w-md space-y-3 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
      <h2 className="m-0 text-base font-semibold text-[var(--text-primary)]">
        Provider Credential Help &amp; Sign-up Links
      </h2>
      <CredentialHelpLink
        providerKey={{
          authRef: "tmdb-key",
          label: "TMDB",
          hosts: ["api.themoviedb.org"],
          required: true,
          status: "missing",
          pluginIDs: ["tmdb-metadata"],
          credentialHelp: {
            label: { en: "TMDB API Read Access Token" },
            helpLabel: { en: "How to get a TMDB API key" },
            helpURL: "https://developer.themoviedb.org/docs/getting-started",
            signupURL: "https://www.themoviedb.org/signup",
          },
        }}
      />
    </div>
  ),
};

export const EntityPickers: Story = {
  render: () => {
    const [singleId, setSingleId] = useState("film-meridian");
    const [multiIds, setMultiIds] = useState<string[]>(["film-meridian", "track-trains-1"]);
    return (
      <div className="grid max-w-3xl gap-6">
        <section className="space-y-2 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
          <Label htmlFor="story-entity-picker-single">Single Media Picker</Label>
          <EntityPicker
            id="story-entity-picker-single"
            kind="media"
            value={singleId}
            onChange={(id) => setSingleId(id)}
          />
        </section>

        <section className="space-y-2 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
          <Label htmlFor="story-entity-picker-multi">Multi Media Picker</Label>
          <EntityMultiPicker
            id="story-entity-picker-multi"
            kind="any"
            value={multiIds}
            onChange={setMultiIds}
          />
        </section>
      </div>
    );
  },
};

export const LibraryControlsAndActivity: Story = {
  parameters: {
    register: "console",
  },
  render: () => {
    const [deleted, setDeleted] = useState(false);
    const [iconChanges, setIconChanges] = useState(0);
    const library = STORY_LIBRARIES[0];

    return (
      <div className="mx-auto max-w-3xl space-y-6">
        <section className="space-y-4 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div>
              <h2 className="m-0 text-base font-semibold text-[var(--text-primary)]">
                {library.title}
              </h2>
              <p className="m-0 text-xs text-[var(--text-muted)]">
                Rescan triggers, live status, icon picker, and soft-delete confirmation
              </p>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <ServerActivity />
              <RescanAllButton libraries={STORY_LIBRARIES} />
              <RescanButton libraryID={library.id} roots={library.roots ?? []} />
              {!deleted && (
                <DeleteLibraryButton
                  library={{ id: library.id, title: library.title }}
                  onDeleted={() => setDeleted(true)}
                />
              )}
            </div>
          </div>

          {deleted && (
            <p className="m-0 text-sm text-[var(--text-secondary)]" role="status">
              Library moved to Recently deleted.
            </p>
          )}

          <RescanStatus libraryID={library.id} hasRoots={(library.roots ?? []).length > 0} />

          <div className="border-t border-[var(--border-hairline)] pt-4">
            <LibraryIconPicker
              library={{
                id: library.id,
                title: library.title,
                icon: library.icon ?? "film",
                defaultIcon: library.defaultIcon ?? "film",
              }}
              onChanged={() => setIconChanges((n) => n + 1)}
            />
            {iconChanges > 0 && (
              <p className="mb-0 mt-2 text-xs text-[var(--text-muted)]" role="status">
                Icon preference saved ({iconChanges}).
              </p>
            )}
          </div>
        </section>
      </div>
    );
  },
};

export const MetadataEditors: Story = {
  parameters: {
    register: "manage",
  },
  render: () => (
    <section className="mx-auto max-w-3xl space-y-4 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
      <h2 className="m-0 text-base font-semibold text-[var(--text-primary)]">
        Media Metadata &amp; Artwork Locks
      </h2>
      <MediaMetadataEditor
        mediaID="film-meridian"
        currentArtwork={STORY_MEDIA_DETAILS["film-meridian"].artworkSlots}
      />
    </section>
  ),
};

export const PathPickers: Story = {
  parameters: {
    register: "console",
  },
  render: () => {
    const [path, setPath] = useState("/media/cinema");
    return (
      <div className="max-w-xl rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
        <PathPickerField
          id="story-path-picker"
          label="Library root folder"
          role="libraryRoot"
          value={path}
          onChange={setPath}
        />
      </div>
    );
  },
};

export const ProfileAndPinControls: Story = {
  render: () => {
    const baseProfile = STORY_PROFILES[0];
    const [avatar, setAvatar] = useState(baseProfile.avatar);
    const [pictureURL, setPictureURL] = useState(baseProfile.pictureURL);
    const [pinSaved, setPinSaved] = useState(false);

    return (
      <div className="mx-auto max-w-3xl space-y-6">
        <section className="space-y-4 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
          <h2 className="m-0 text-base font-semibold text-[var(--text-primary)]">
            Profile Avatar Chooser
          </h2>
          <AvatarChooser
            profile={{ ...baseProfile, avatar, pictureURL }}
            onSave={async (token) => {
              setAvatar(token);
            }}
          />
        </section>

        <section className="space-y-4 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
          <h2 className="m-0 text-base font-semibold text-[var(--text-primary)]">
            Profile Photo Editor
          </h2>
          <ProfilePhotoEditor
            profile={{ ...baseProfile, avatar, pictureURL }}
            onChanged={async (nextUrl) => {
              setPictureURL(nextUrl);
            }}
          />
        </section>

        <section className="space-y-4 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
          <h2 className="m-0 text-base font-semibold text-[var(--text-primary)]">
            Parental &amp; Profile PIN Setup Form
          </h2>
          <PinSetupForm
            submitLabel="Save PIN"
            onSave={async () => {}}
            onSaved={() => setPinSaved(true)}
          />
          {pinSaved && (
            <p className="m-0 text-xs text-[var(--text-muted)]" role="status">
              PIN saved.
            </p>
          )}
        </section>
      </div>
    );
  },
};

export const PinEntry: Story = {
  render: () => {
    const [error, setError] = useState<string | null>(null);
    return (
      <div className="max-w-sm space-y-6">
        <PinEntryForm
          submitLabel="Unlock"
          error={error}
          onSubmitPin={() => setError("That PIN is not right.")}
        />
        <PinField id="story-pin" label="New PIN" hint="Use at least 6 letters or digits." />
      </div>
    );
  },
};

export const SourceHealthNotes: Story = {
  render: () => (
    <div className="space-y-3">
      <SourceHealthNote
        sourceHealth={{ state: "notAnswering", lastSuccessAt: "2026-12-14T22:10:00Z" }}
      />
      <SourceHealthNote sourceHealth={{ state: "notAnswering", lastSuccessAt: null }} />
    </div>
  ),
};

/** The Restrictions controls with the story session in one state. */
function RestrictionsState({ revealed, pinSet }: { revealed: boolean; pinSet: boolean }) {
  const base = useContext(SessionContext);
  if (!base?.session) return null;
  return (
    <SessionContext.Provider
      value={{ ...base, revealed, session: { ...base.session, revealed, revealPinSet: pinSet } }}
    >
      <RestrictionsPin setting="settings.restrictions.pin" librariesLink />
    </SessionContext.Provider>
  );
}

export const RestrictionsNoPin: Story = {
  render: () => <RestrictionsState revealed={false} pinSet={false} />,
};

export const RestrictionsLocked: Story = {
  render: () => <RestrictionsState revealed={false} pinSet />,
};

export const RestrictionsUnlocked: Story = {
  render: () => <RestrictionsState revealed pinSet />,
};
