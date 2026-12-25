import { useCallback, useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { MetadataAttributionText } from "@/components/beamfall/MetadataAttributionText";
import {
  AvatarChooser,
  PROFILE_AVATAR_PREF_KEY,
  ProfilePhotoEditor,
} from "@/components/beamfall/profile";
import { RestrictionsPin, useRestrictionsLead } from "@/components/beamfall/RestrictionsPin";
import { CollapsibleCard } from "@/components/beamfall/workbench";
import { AppShell } from "@/components/chrome/AppShell";
import {
  type ExperienceMode,
  encodeLaunchExperiencePref,
  experienceModeLabel,
  type LaunchExperiencePref,
  type LaunchPolicy,
  parseLaunchExperiencePref,
  syncLocalLaunchExperience,
  useExperienceLens,
} from "@/components/chrome/experienceLens";
import { RevealSetting } from "@/components/chrome/SettingsMenuIntro";
import { InlineAlert, PageContainer, PageHeader, StateView } from "@/components/layout";
import { buttonVariants } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { LOCALE_DECLARATION } from "@/l10n/locales";
import { Advanced, AdvancedSettingsSwitch } from "@/lib/advancedSettings";
import {
  fetchClientPrefs,
  fetchMetadataCredits,
  fetchThemes,
  type MetadataAttribution,
  type ProfileTheme,
  setClientPref,
} from "@/lib/graphql";
import { offeredLocale, useI18n, useT } from "@/lib/i18n";
import { useRegister } from "@/lib/register";
import { useSession, useViewerIdentity } from "@/lib/session";
import {
  isAccent,
  isPluginSkinId,
  type SavedTheme,
  SCHEME_PREFERENCES,
  type SchemePreference,
  savedThemeName,
} from "@/lib/theme/runtime";
import { THEME_DEFAULT_ACCENT, THEME_PRESETS } from "@/lib/theme/theme.generated";
import type { StringKey } from "@/strings";
import { notifyEngagementChanged, useHiddenItems } from "../actions";
import { HomeFocusEditor } from "../components/HomeFocusEditor";
import { PhotoCullSettings } from "../components/PhotoCullSettings";
import { PosterSizeSettings } from "../components/PosterSizeSettings";
import {
  DOWNSTREAM_AUDIO_DEFAULT,
  DOWNSTREAM_AUDIO_MODES,
  type DownstreamAudioMode,
  encodeBool,
  encodeGaplessPlayback,
  PLAYBACK_SPEEDS,
  PRE_PLAY_EXTRAS,
  PREF_KEYS,
  type PrePlayExtras,
  resolvePreferences,
  SKIP_INTERVAL_DEFAULT,
  SKIP_INTERVALS,
  type SkipChoice,
  STILL_WATCHING_OFF,
  STILL_WATCHING_OPTIONS,
  type ViewerPreferences,
} from "../lib/preferences";
import { applySpoilerPref } from "../lib/spoilerGuard";
import { ProfileAdminSettings } from "./ProfileAdminSettings";

// Profile Settings (ADR-0082): the viewer-resident, self-service preference
// surface owned by the selected Profile. Every preference persists through the
// generic per-Profile clientPrefs seam under a canonical key (see
// lib/preferences.ts). Operator policy (stream caps, enforced filters, Library
// access, transcode policy) stays Console-owned and never appears here.
//
// Managed Profiles see only the harmless subset (ADR-0082 §37): playback
// auto-skip, default speed, "still watching", and reduced motion. Recommendations opt-in (which
// uses the Profile's activity) is adult-only here; My Data deletion, Reveal,
// and policy are intentionally absent for every Profile on this surface.
//
// Trim silence, skip interval and downstream audio are Advanced (CORE-1117): the
// header's switch shows them, and each stays visible while it is not at its
// default, so a setting in force is never out of sight.
const LANGUAGE_DEVICE = "device";
const OFFERED_LANGUAGES = LOCALE_DECLARATION.locales.filter((l) => l.status === "shipped");

// A language is named in itself, so a reader can find their own in any interface language.
function languageLabel(value: string, t: ReturnType<typeof useT>): string {
  const entry = OFFERED_LANGUAGES.find((l) => l.tag === value);
  return entry ? entry.nativeName : t("settingsLanguageDevice");
}

export function ProfileSettingsPage() {
  const t = useT();
  const { session, profiles, refreshProfiles, isManager } = useSession();
  const restrictionsLead = useRestrictionsLead();
  const viewerIdentity = useViewerIdentity();
  const profileID = session?.profileID || "";
  const profile = profiles.find((p) => p.id === profileID);
  const managed = session?.profile === "managed";
  const adult = session?.profile === "adult";
  const {
    schemePreference,
    setSchemePreference,
    preset,
    setPreset,
    accent,
    setAccent,
    savedTheme,
    setSavedTheme,
  } = useRegister();
  const { chosenLocale, setLocale } = useI18n();

  const [prefs, setPrefs] = useState<ViewerPreferences | null>(null);
  const [launchState, setLaunchState] = useState<LaunchExperiencePref | null>(null);
  const { modes: lensModes, launchPref: liveLaunchPref } = useExperienceLens();
  const [failed, setFailed] = useState(false);
  const [saveError, setSaveError] = useState(false);
  const [avatarError, setAvatarError] = useState(false);
  const [credits, setCredits] = useState<MetadataAttribution[]>([]);
  const [savedThemes, setSavedThemes] = useState<ProfileTheme[]>([]);
  const loadToken = useRef(0);

  const load = useCallback(async () => {
    const token = ++loadToken.current;
    const current = () => loadToken.current === token;
    setFailed(false);
    setPrefs(null);
    try {
      const list = await fetchClientPrefs();
      const next = resolvePreferences(list);
      if (current()) {
        setPrefs(next);
        const launchRow = list.find((p) => p.key === PREF_KEYS.experienceLaunch);
        if (launchRow?.value) {
          setLaunchState(parseLaunchExperiencePref(launchRow.value));
        } else {
          setLaunchState(liveLaunchPref);
        }
      }
    } catch {
      if (current()) setFailed(true);
    }
  }, [profileID]);

  useEffect(() => {
    void load();
  }, [load]);

  // The Profile's saved themes (CORE-1184). A failed read lists the presets alone.
  useEffect(() => {
    if (!profileID || managed) return;
    let cancelled = false;
    fetchThemes()
      .then((list) => {
        if (!cancelled) setSavedThemes(list);
      })
      .catch(() => undefined);
    return () => {
      cancelled = true;
    };
  }, [profileID, managed]);

  // Credits are server-wide and optional: a failed read just omits the section.
  useEffect(() => {
    const controller = new AbortController();
    fetchMetadataCredits(controller.signal)
      .then(setCredits)
      .catch(() => undefined);
    return () => controller.abort();
  }, []);

  // Persist one key, optimistically reflecting it locally. A failed write
  // surfaces an error and reloads the canonical state so the UI never drifts
  // from the server; it resolves false so state held outside prefs can roll back.
  const persist = useCallback(
    async (key: string, value: string, next: Partial<ViewerPreferences>) => {
      setSaveError(false);
      setPrefs((p) => (p ? { ...p, ...next } : p));
      try {
        await setClientPref(key, value);
        return true;
      } catch {
        setSaveError(true);
        await load();
        return false;
      }
    },
    [load],
  );

  // The theme is a preset or bfp: plugin skin (theme.preset), or one of the Profile's saved themes
  // (theme.selected, which wins over the preset while set). Only user-saved themes carry
  // SAVED_PREFIX; plugin skins are always preset-backed choices.
  const themeChoice =
    savedTheme && !isPluginSkinId(savedTheme.id) ? SAVED_PREFIX + savedTheme.id : preset;
  const showTheme = (choice: string) => {
    const theme = savedThemeFor(choice, savedThemes, savedTheme);
    if (theme) {
      setSavedTheme(theme);
      return;
    }
    const skin = pluginSkinFor(choice, savedThemes, savedTheme);
    if (skin) {
      setPreset(skin.id);
      setSavedTheme(skin);
      return;
    }
    setPreset(choice);
  };
  // A preset clears theme.selected only when it replaces a saved theme, so it stays one write.
  const writeTheme = async (choice: string, previous: string): Promise<boolean> => {
    if (choice.startsWith(SAVED_PREFIX)) {
      return persist(PREF_KEYS.themeSelected, choice.slice(SAVED_PREFIX.length), {});
    }
    if (isPluginSkinId(choice)) {
      if (previous.startsWith(SAVED_PREFIX) && !(await persist(PREF_KEYS.themeSelected, "", {}))) {
        return false;
      }
      return persist(PREF_KEYS.themePreset, choice, {});
    }
    if (!(await persist(PREF_KEYS.themePreset, choice, {}))) return false;
    return previous.startsWith(SAVED_PREFIX) ? persist(PREF_KEYS.themeSelected, "", {}) : true;
  };
  const pickTheme = useOrderedSave(themeChoice, showTheme, writeTheme);
  const pickAccent = useOrderedSave(accent, setAccent, (value) =>
    persist(PREF_KEYS.themeAccent, value, {}),
  );

  // The avatar is a per-Profile pref like the rest, but it is shown from the
  // Profile list (picker, header), so a save refreshes that list. Only the
  // write decides whether the save worked: a refresh that fails afterwards
  // leaves the choice saved, and the list catches up on its next load.
  const saveAvatar = useCallback(
    async (token: string) => {
      setAvatarError(false);
      try {
        await setClientPref(PROFILE_AVATAR_PREF_KEY, token);
      } catch (err) {
        setAvatarError(true);
        throw err;
      }
      await refreshProfiles().catch(() => undefined);
    },
    [refreshProfiles],
  );

  if (failed) {
    return (
      <AppShell>
        <PageContainer width="narrow">
          <StateView kind="error" title={t("settingsUnavailable")} />
        </PageContainer>
      </AppShell>
    );
  }
  if (!prefs) {
    return (
      <AppShell>
        <PageContainer width="narrow">
          <p className="bf-lead">…</p>
        </PageContainer>
      </AppShell>
    );
  }

  return (
    <AppShell>
      <PageContainer width="narrow">
        <RevealSetting />
        <PageHeader
          title={t("settingsTitle")}
          subtitle={t("settingsLead")}
          actions={!managed ? <AdvancedSettingsSwitch /> : undefined}
        />

        {saveError && <InlineAlert tone="danger">{t("settingsSaveFailed")}</InlineAlert>}

        {!managed && profile && (
          <section aria-label={t("avatarHeading")}>
            <CollapsibleCard title={t("avatarHeading")} lead={t("avatarLead")}>
              {avatarError && <InlineAlert tone="danger">{t("avatarSaveFailed")}</InlineAlert>}
              <ProfilePhotoEditor
                profile={profile}
                onChanged={() => refreshProfiles().catch(() => undefined)}
              />
              <div className="mt-6 border-t border-border pt-5">
                <AvatarChooser profile={profile} onSave={saveAvatar} preview={false} />
              </div>
            </CollapsibleCard>
          </section>
        )}

        {profileID && <HomeFocusEditor key={viewerIdentity ?? profileID} />}

        {/* Appearance (CORE-1179, CORE-1184): the scheme is this device's choice; the theme (a
            preset or a saved theme) and the accent roam with the Profile through theme.preset,
            theme.selected and theme.accent, and re-skin the app as soon as they are picked. */}
        {!managed && (
          <section aria-label={t("settingsAppearanceHeading")}>
            <CollapsibleCard
              title={t("settingsAppearanceHeading")}
              lead={t("settingsAppearanceLead")}
              defaultOpen
            >
              <div className="settings-row flex items-center justify-between gap-4">
                <Label htmlFor="settings-scheme">{t("settingsSchemeLabel")}</Label>
                <Select
                  value={schemePreference}
                  onValueChange={(v) => setSchemePreference(v as SchemePreference)}
                >
                  <SelectTrigger id="settings-scheme" className="w-44">
                    <SelectValue>{(v: SchemePreference) => t(SCHEME_LABELS[v])}</SelectValue>
                  </SelectTrigger>
                  <SelectContent>
                    {SCHEME_PREFERENCES.map((scheme) => (
                      <SelectItem key={scheme} value={scheme}>
                        {t(SCHEME_LABELS[scheme])}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
              <div className="settings-row flex items-center justify-between gap-4">
                <Label htmlFor="settings-theme">{t("settingsThemeLabel")}</Label>
                <Select value={themeChoice} onValueChange={(v) => pickTheme(v as string)}>
                  <SelectTrigger id="settings-theme" className="w-44">
                    <SelectValue>
                      {(v: string) => themeLabel(v, savedThemes, savedTheme, t)}
                    </SelectValue>
                  </SelectTrigger>
                  <SelectContent>
                    {THEME_PRESETS.map((p) => (
                      <SelectItem key={p.id} value={p.id}>
                        {t(p.nameKey as StringKey)}
                      </SelectItem>
                    ))}
                    {pluginSkinChoices(savedThemes, savedTheme).map((choice) => (
                      <SelectItem key={choice} value={choice}>
                        {themeLabel(choice, savedThemes, savedTheme, t)}
                      </SelectItem>
                    ))}
                    {savedThemeChoices(savedThemes, savedTheme).map((choice) => (
                      <SelectItem key={choice} value={choice}>
                        {themeLabel(choice, savedThemes, savedTheme, t)}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
              <AccentPicker accent={accent} onPick={pickAccent} />
              {/* Theme Studio (CORE-1185): author the Profile's own themes. */}
              <div className="settings-row flex items-center justify-end gap-4">
                <Link
                  to="/settings/themes"
                  className={buttonVariants({ variant: "outline", size: "sm" })}
                >
                  {t("themeStudioOpen")}
                </Link>
              </div>
              {/* Interface language (CORE-2124): roams with the Profile through profile.language,
                  and Core renders its own text in it. */}
              <div className="settings-row flex items-center justify-between gap-4">
                <Label htmlFor="settings-language">{t("settingsLanguageLabel")}</Label>
                <Select
                  value={chosenLocale ?? LANGUAGE_DEVICE}
                  onValueChange={(v) => {
                    const previous = chosenLocale;
                    const next = offeredLocale(v as string);
                    setLocale(next);
                    void persist(PREF_KEYS.interfaceLanguage, next ?? "", {}).then((saved) => {
                      if (!saved) setLocale(previous);
                    });
                  }}
                >
                  <SelectTrigger id="settings-language" className="w-44">
                    <SelectValue>{(v: string) => languageLabel(v, t)}</SelectValue>
                  </SelectTrigger>
                  <SelectContent>
                    {[LANGUAGE_DEVICE, ...OFFERED_LANGUAGES.map((l) => l.tag)].map((tag) => (
                      <SelectItem key={tag} value={tag}>
                        {languageLabel(tag, t)}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            </CollapsibleCard>
          </section>
        )}

        <section aria-label={t("settingsPosterSizeHeading")}>
          <CollapsibleCard
            title={t("settingsPosterSizeHeading")}
            lead={t("settingsPosterSizeLead")}
            defaultOpen
          >
            <PosterSizeSettings />
          </CollapsibleCard>
        </section>

        <section aria-label={t("lensLaunchHeading")}>
          <CollapsibleCard title={t("lensLaunchHeading")} lead={t("lensLaunchLead")} defaultOpen>
            <LaunchExperienceSettings
              value={launchState ?? liveLaunchPref}
              modes={lensModes}
              onChange={(next) => {
                setLaunchState(next);
                syncLocalLaunchExperience(next, profileID);
                void persist(PREF_KEYS.experienceLaunch, encodeLaunchExperiencePref(next), {});
              }}
            />
          </CollapsibleCard>
        </section>

        <section aria-label={t("settingsPlaybackHeading")}>
          <CollapsibleCard title={t("settingsPlaybackHeading")} defaultOpen>
            <div className="settings-row flex flex-col gap-3">
              <div className="flex flex-col gap-1">
                <span className="font-medium">{t("settingsAutoSkipHeading")}</span>
                <span className="text-sm text-[var(--text-muted)]">
                  {t("settingsAutoSkipLead")}
                </span>
              </div>
              <ToggleRow
                labelKey="settingsAutoSkipIntro"
                checked={prefs.autoSkipIntro}
                onChange={(on) =>
                  persist(PREF_KEYS.autoSkipIntro, encodeBool(on), {
                    autoSkipIntro: on,
                  })
                }
              />
              <ToggleRow
                labelKey="settingsAutoSkipRecap"
                checked={prefs.autoSkipRecap}
                onChange={(on) =>
                  persist(PREF_KEYS.autoSkipRecap, encodeBool(on), {
                    autoSkipRecap: on,
                  })
                }
              />
              <ToggleRow
                labelKey="settingsAutoSkipCredits"
                checked={prefs.autoSkipCredits}
                onChange={(on) =>
                  persist(PREF_KEYS.autoSkipCredits, encodeBool(on), {
                    autoSkipCredits: on,
                  })
                }
              />
              <ToggleRow
                labelKey="settingsAutoSkipAd"
                checked={prefs.autoSkipAd}
                onChange={(on) =>
                  persist(PREF_KEYS.autoSkipAd, encodeBool(on), {
                    autoSkipAd: on,
                  })
                }
              />
            </div>

            <div className="settings-row flex items-center justify-between gap-4">
              <Label htmlFor="settings-speed">{t("settingsPlaybackSpeedLabel")}</Label>
              <Select
                value={prefs.playbackSpeed}
                onValueChange={(v) =>
                  persist(PREF_KEYS.playbackSpeedDefault, v, {
                    playbackSpeed: v,
                  })
                }
              >
                <SelectTrigger id="settings-speed" className="w-28">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {/* A speed set on the audio stage's slider shows as its own choice. */}
                  {[...new Set<string>([...PLAYBACK_SPEEDS, prefs.playbackSpeed])]
                    .sort((a, b) => Number(a) - Number(b))
                    .map((s) => (
                      <SelectItem key={s} value={s}>
                        {s}×
                      </SelectItem>
                    ))}
                </SelectContent>
              </Select>
            </div>

            <div className="settings-row flex items-center justify-between gap-4">
              <div className="flex flex-col gap-1">
                <Label htmlFor="settings-still-watching">{t("settingsStillWatchingLabel")}</Label>
                <span className="text-sm text-[var(--text-muted)]">
                  {t("settingsStillWatchingLead")}
                </span>
              </div>
              <Select
                value={stillWatchingValue(prefs.stillWatchingAfter)}
                onValueChange={(v) =>
                  persist(PREF_KEYS.stillWatchingAfter, v, {
                    stillWatchingAfter: v === STILL_WATCHING_OFF ? 0 : Number(v),
                  })
                }
              >
                <SelectTrigger id="settings-still-watching" className="w-36">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {stillWatchingOptions(prefs.stillWatchingAfter).map((o) => (
                    <SelectItem key={o} value={o}>
                      {o === STILL_WATCHING_OFF
                        ? t("settingsStillWatchingNever")
                        : t("settingsStillWatchingAfter", { count: Number(o) })}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            {!managed && (
              <>
                <div className="settings-row flex flex-col gap-3">
                  <div className="flex flex-col gap-1">
                    <ToggleRow
                      labelKey="settingsPrePlay"
                      checked={prefs.prePlayEnabled}
                      onChange={(on) =>
                        persist(PREF_KEYS.prePlayEnabled, encodeBool(on), {
                          prePlayEnabled: on,
                        })
                      }
                    />
                    <span className="text-sm text-[var(--text-muted)]">
                      {t("settingsPrePlayLead")}
                    </span>
                  </div>
                  {prefs.prePlayEnabled ? (
                    <div className="flex items-center justify-between gap-4">
                      <Label htmlFor="settings-preplay-extras">
                        {t("settingsPrePlayExtrasLabel")}
                      </Label>
                      <Select
                        value={prefs.prePlayExtras}
                        onValueChange={(v) =>
                          persist(PREF_KEYS.prePlayExtras, v, {
                            prePlayExtras: v as PrePlayExtras,
                          })
                        }
                      >
                        <SelectTrigger id="settings-preplay-extras" className="w-28">
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          {PRE_PLAY_EXTRAS.map((n) => (
                            <SelectItem key={n} value={n}>
                              {n}
                            </SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                    </div>
                  ) : null}
                </div>

                <div className="settings-row flex flex-col gap-1">
                  <ToggleRow
                    labelKey="profileSettingsGaplessPlayback"
                    checked={prefs.gaplessPlayback}
                    onChange={(on) =>
                      persist(PREF_KEYS.gaplessPlayback, encodeGaplessPlayback(on), {
                        gaplessPlayback: on,
                      })
                    }
                  />
                  <span className="text-sm text-[var(--text-muted)]">
                    {t("profileSettingsGaplessPlaybackHint")}
                  </span>
                </div>

                <Advanced keep={prefs.trimSilence}>
                  <div className="settings-row flex flex-col gap-1">
                    <ToggleRow
                      labelKey="settingsTrimSilence"
                      checked={prefs.trimSilence}
                      onChange={(on) =>
                        persist(PREF_KEYS.trimSilence, encodeBool(on), {
                          trimSilence: on,
                        })
                      }
                    />
                    <span className="text-sm text-[var(--text-muted)]">
                      {t("settingsTrimSilenceLead")}
                    </span>
                  </div>
                </Advanced>

                {(
                  [
                    ["skipBack", "settingsSkipBackLabel"],
                    ["skipForward", "settingsSkipForwardLabel"],
                  ] as const
                ).map(([direction, label]) => (
                  <Advanced key={direction} keep={prefs[direction] !== SKIP_INTERVAL_DEFAULT}>
                    <div className="settings-row flex items-center justify-between gap-4">
                      <Label htmlFor={`settings-${direction}`}>{t(label)}</Label>
                      <Select
                        value={prefs[direction]}
                        onValueChange={(value) =>
                          persist(PREF_KEYS[direction], value, { [direction]: value as SkipChoice })
                        }
                      >
                        <SelectTrigger id={`settings-${direction}`} className="w-36">
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectItem value={SKIP_INTERVAL_DEFAULT}>
                            {t("settingsSkipMediaDefault")}
                          </SelectItem>
                          {SKIP_INTERVALS.map((seconds) => (
                            <SelectItem key={seconds} value={seconds}>
                              {t("secondsShort", { seconds })}
                            </SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                    </div>
                  </Advanced>
                ))}

                <Advanced keep={!prefs.smartRewind}>
                  <ToggleRow
                    labelKey="settingsSmartRewind"
                    checked={prefs.smartRewind}
                    onChange={(on) =>
                      persist(PREF_KEYS.smartRewind, on ? "on" : "off", { smartRewind: on })
                    }
                  />
                </Advanced>

                <Advanced keep={prefs.downstreamAudio !== DOWNSTREAM_AUDIO_DEFAULT}>
                  <div className="settings-row flex items-center justify-between gap-4">
                    <div className="flex flex-col gap-1">
                      <Label htmlFor="settings-downstream-audio">
                        {t("settingsDownstreamAudioLabel")}
                      </Label>
                      <span className="text-sm text-[var(--text-muted)]">
                        {t("settingsDownstreamAudioLead")}
                      </span>
                    </div>
                    <Select
                      value={prefs.downstreamAudio}
                      onValueChange={(v) =>
                        persist(PREF_KEYS.downstreamAudio, v, {
                          downstreamAudio: v as DownstreamAudioMode,
                        })
                      }
                    >
                      <SelectTrigger id="settings-downstream-audio" className="w-32">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {DOWNSTREAM_AUDIO_MODES.map((mode) => (
                          <SelectItem key={mode} value={mode}>
                            {t(
                              mode === "surround"
                                ? "settingsDownstreamAudioSurround"
                                : "settingsDownstreamAudioStereo",
                            )}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>
                </Advanced>
              </>
            )}
          </CollapsibleCard>
        </section>

        {!managed && (
          <section aria-label={t("hiddenItemsLabel")}>
            <CollapsibleCard title={t("hiddenItemsLabel")} defaultOpen>
              <div className="settings-row flex flex-col gap-1">
                <ToggleRow
                  labelKey="hideWatched"
                  checked={prefs.hideWatched}
                  onChange={(on) =>
                    void persist(PREF_KEYS.hideWatched, encodeBool(on), {
                      hideWatched: on,
                    }).then(notifyEngagementChanged)
                  }
                />
                <span className="text-sm text-[var(--text-muted)]">{t("hideWatchedLead")}</span>
              </div>
              <div className="settings-row flex flex-col gap-1">
                {/* On by default: the stored key turns the spoiler guard off (CORE-3057). */}
                <ToggleRow
                  labelKey="spoilerGuardSetting"
                  checked={!prefs.showUnplayedDetails}
                  onChange={(on) => {
                    const value = encodeBool(!on);
                    // The guard takes the save only for the identity that made it.
                    const owner = viewerIdentity;
                    void persist(PREF_KEYS.showUnplayedDetails, value, {
                      showUnplayedDetails: !on,
                    }).then((saved) => {
                      if (saved) applySpoilerPref(owner, PREF_KEYS.showUnplayedDetails, value);
                    });
                  }}
                />
                <span className="text-sm text-[var(--text-muted)]">{t("spoilerGuardLead")}</span>
              </div>
              <div className="settings-row flex flex-col gap-1">
                <ToggleRow
                  labelKey="offlinePackReclaimWatched"
                  checked={prefs.offlinePackReclaimWatched}
                  onChange={(on) =>
                    void persist(PREF_KEYS.offlinePackReclaimWatched, encodeBool(on), {
                      offlinePackReclaimWatched: on,
                    })
                  }
                />
                <span className="text-sm text-[var(--text-muted)]">
                  {t("offlinePackReclaimWatchedLead")}
                </span>
              </div>
              <HiddenItemsRow />
            </CollapsibleCard>
          </section>
        )}

        <section aria-label={t("settingsAccessibilityHeading")}>
          <CollapsibleCard title={t("settingsAccessibilityHeading")} defaultOpen>
            <div className="settings-row flex flex-col gap-1">
              <ToggleRow
                labelKey="settingsReduceMotion"
                checked={prefs.reduceMotion}
                onChange={(on) =>
                  persist(PREF_KEYS.reduceMotion, encodeBool(on), {
                    reduceMotion: on,
                  })
                }
              />
              <span className="text-sm text-[var(--text-muted)]">
                {t("settingsReduceMotionLead")}
              </span>
            </div>
          </CollapsibleCard>
        </section>

        {/* Browser-local culling flags (CORE-4759); every Profile may clear its own. */}
        <section aria-label={t("photoCullSettingsHeading")}>
          <CollapsibleCard title={t("photoCullSettingsHeading")}>
            <PhotoCullSettings />
          </CollapsibleCard>
        </section>

        {/* Recommendations opt-in uses the Profile's activity — adult-only on
            this self-service surface (managed-Profile recommendation policy is
            operator-owned, ADR-0082 §37). */}
        {!managed && (
          <section aria-label={t("settingsRecommendHeading")}>
            <CollapsibleCard title={t("settingsRecommendHeading")} defaultOpen>
              <div className="settings-row flex flex-col gap-1">
                <ToggleRow
                  labelKey="settingsRecommendOptIn"
                  checked={prefs.recommendOptIn}
                  onChange={(on) =>
                    persist(PREF_KEYS.recommendOptIn, encodeBool(on), {
                      recommendOptIn: on,
                    })
                  }
                />
                <span className="text-sm text-[var(--text-muted)]">
                  {t("settingsRecommendOptInLead")}
                </span>
              </div>
            </CollapsibleCard>
          </section>
        )}

        {/* The Restrictions PIN and an adult's own server-saved settings (CORE-5036).
            Restrictions needs a manager device, as its own page does. */}
        {adult && isManager && (
          <section aria-label={t("restrictionsTitle")}>
            <CollapsibleCard title={t("restrictionsTitle")} lead={t(restrictionsLead)} defaultOpen>
              <RestrictionsPin setting="settings.restrictions.pin" />
            </CollapsibleCard>
          </section>
        )}
        {adult && (
          <section aria-label={t("profileAdminSettingsTitle")}>
            <CollapsibleCard
              title={t("profileAdminSettingsTitle")}
              lead={t("profileAdminSettingsLead")}
              defaultOpen
            >
              <ProfileAdminSettings key={profileID} />
            </CollapsibleCard>
          </section>
        )}

        {credits.length > 0 && (
          <section aria-label={t("settingsCreditsHeading")}>
            <CollapsibleCard title={t("settingsCreditsHeading")} lead={t("settingsCreditsLead")}>
              <div className="settings-row flex flex-col gap-2">
                <ul className="m-0 flex list-none flex-col gap-1 p-0 text-sm">
                  {credits.map((credit) => (
                    <li key={`${JSON.stringify(credit.text)}|${credit.url}`}>
                      <MetadataAttributionText
                        attribution={credit}
                        className="text-[var(--text-primary)] underline underline-offset-2"
                      />
                    </li>
                  ))}
                </ul>
              </div>
            </CollapsibleCard>
          </section>
        )}

        {managed && <p className="text-sm text-[var(--text-muted)]">{t("settingsManagedNote")}</p>}
      </PageContainer>
    </AppShell>
  );
}

const FALLBACK_LAUNCH_MODES: readonly Pick<ExperienceMode, "id" | "labelKey" | "fallbackLabel">[] =
  [
    { id: "all", labelKey: "lensModeAll", fallbackLabel: "All" },
    { id: "watch", labelKey: "lensModeWatch", fallbackLabel: "Watch" },
    { id: "listen", labelKey: "lensModeListen", fallbackLabel: "Listen" },
  ];

function LaunchExperienceSettings({
  value,
  modes,
  onChange,
}: {
  value: LaunchExperiencePref;
  modes: readonly ExperienceMode[];
  onChange: (next: LaunchExperiencePref) => void;
}) {
  const t = useT();
  const modeOptions = modes.length > 1 ? modes : FALLBACK_LAUNCH_MODES;
  const fixedMode = modeOptions.some((m) => m.id === value.fixedMode) ? value.fixedMode : "all";
  const policies: { id: LaunchPolicy; title: StringKey; desc: StringKey }[] = [
    { id: "remember", title: "lensLaunchRemember", desc: "lensLaunchRememberDesc" },
    { id: "fixed", title: "lensLaunchFixed", desc: "lensLaunchFixedDesc" },
    { id: "ask", title: "lensLaunchAsk", desc: "lensLaunchAskDesc" },
  ];

  return (
    <div className="settings-row flex flex-col gap-3">
      <div
        role="radiogroup"
        aria-label={t("lensLaunchPolicyLabel")}
        className="flex flex-col gap-2"
      >
        {policies.map((option) => {
          const selected = value.policy === option.id;
          return (
            <label
              key={option.id}
              className="flex cursor-pointer items-start gap-3 rounded-[var(--radius-field)] border border-[var(--border-hairline)] px-3 py-2.5 transition-colors hover:border-[var(--border-hairline-hover)]"
            >
              <input
                type="radio"
                name="experience-launch-policy"
                value={option.id}
                checked={selected}
                onChange={() =>
                  onChange({
                    policy: option.id,
                    fixedMode,
                  })
                }
                className="mt-0.5 size-4 shrink-0 accent-[var(--accent)]"
              />
              <span className="flex flex-col gap-0.5">
                <span className="text-sm font-medium text-[var(--text-primary)]">
                  {t(option.title)}
                </span>
                <span className="text-xs text-[var(--text-muted)]">{t(option.desc)}</span>
              </span>
            </label>
          );
        })}
      </div>

      {value.policy === "fixed" && (
        <div className="flex items-center justify-between gap-4 pt-1">
          <Label htmlFor="settings-launch-mode">{t("lensLaunchFixedModeLabel")}</Label>
          <Select
            value={fixedMode}
            onValueChange={(nextMode) =>
              onChange({
                policy: "fixed",
                fixedMode: nextMode as string,
              })
            }
          >
            <SelectTrigger id="settings-launch-mode" className="w-44">
              <SelectValue>
                {(v: string) => {
                  const found = modeOptions.find((m) => m.id === v);
                  return found ? experienceModeLabel(found, t) : v;
                }}
              </SelectValue>
            </SelectTrigger>
            <SelectContent>
              {modeOptions.map((m) => (
                <SelectItem key={m.id} value={m.id}>
                  {experienceModeLabel(m, t)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
      )}
    </div>
  );
}

function ToggleRow({
  labelKey,
  checked,
  onChange,
}: {
  labelKey: StringKey;
  checked: boolean;
  onChange: (on: boolean) => void;
}) {
  const t = useT();
  const id = `settings-${labelKey}`;
  return (
    <div className="flex items-center justify-between gap-4">
      <Label htmlFor={id}>{t(labelKey)}</Label>
      <Switch id={id} checked={checked} onCheckedChange={onChange} />
    </div>
  );
}

const SCHEME_LABELS = {
  dark: "settingsSchemeDark",
  light: "settingsSchemeLight",
  system: "settingsSchemeSystem",
} as const satisfies Record<SchemePreference, StringKey>;

function presetLabel(id: string): StringKey {
  return (THEME_PRESETS.find((p) => p.id === id) ?? THEME_PRESETS[0]).nameKey as StringKey;
}

const SAVED_PREFIX = "saved:";

/** The saved theme a theme choice names: from the Profile's list, else the one on screen. */
function savedThemeFor(choice: string, list: ProfileTheme[], shown: SavedTheme | null) {
  if (!choice.startsWith(SAVED_PREFIX)) return null;
  const id = choice.slice(SAVED_PREFIX.length);
  const listed = list.find((theme) => theme.themeID === id);
  if (listed) return { id, document: listed.document };
  return shown?.id === id ? shown : null;
}

/** The bfp: plugin skin a theme choice names: from the server list, else the one on screen. */
function pluginSkinFor(choice: string, list: ProfileTheme[], shown: SavedTheme | null) {
  if (!isPluginSkinId(choice)) return null;
  const listed = list.find((theme) => theme.themeID === choice);
  if (listed) return { id: choice, document: listed.document };
  return shown?.id === choice ? shown : null;
}

/** The bfp: plugin-skin choices: preset-backed IDs, never prefixed with SAVED_PREFIX. */
function pluginSkinChoices(list: ProfileTheme[], shown: SavedTheme | null): string[] {
  const choices = list
    .filter((theme) => isPluginSkinId(theme.themeID))
    .map((theme) => theme.themeID);
  if (shown && isPluginSkinId(shown.id) && !choices.includes(shown.id)) {
    choices.push(shown.id);
  }
  return choices;
}

/** The saved-theme choices: the Profile's own saved list (excluding bfp: plugin skins). */
function savedThemeChoices(list: ProfileTheme[], shown: SavedTheme | null): string[] {
  const choices = list
    .filter((theme) => !isPluginSkinId(theme.themeID))
    .map((theme) => SAVED_PREFIX + theme.themeID);
  if (shown && !isPluginSkinId(shown.id) && !list.some((theme) => theme.themeID === shown.id)) {
    choices.push(SAVED_PREFIX + shown.id);
  }
  return choices;
}

/** A theme choice's name: plugin skin, preset, or saved theme's own name. */
function themeLabel(
  choice: string,
  list: ProfileTheme[],
  shown: SavedTheme | null,
  t: ReturnType<typeof useT>,
): string {
  const skin = pluginSkinFor(choice, list, shown);
  if (skin) return savedThemeName(skin.document) || skin.id;
  const theme = savedThemeFor(choice, list, shown);
  if (!theme) return t(presetLabel(choice));
  const position = savedThemeChoices(list, shown).indexOf(choice) + 1;
  return (
    savedThemeName(theme.document) || t("settingsThemeSavedUnnamed", { number: String(position) })
  );
}

/**
 * Saves a choice that is shown before the server confirms it. Saves can overlap (pick Moss, then
 * Tide before Moss resolves). Only the newest pick may roll back, and it rolls back to the newest
 * pick the server confirmed, never over a later success. Once the newest pick has failed, a
 * later-arriving success for an older pick is what the server holds, so it is shown. An older pick
 * that reaches the server after a newer one was saved is overwritten with the newer one again
 * (CORE-2153). `write` gets the choice and the one it replaces on screen (or, re-saving, the older
 * pick that overwrote it), and reports a failure itself.
 */
function useOrderedSave(
  shown: string,
  show: (value: string) => void,
  write: (value: string, previous: string) => Promise<boolean>,
): (value: string) => void {
  const state = useRef({ latest: 0, confirmed: 0, pending: 0, latestFailed: false, value: shown });
  useEffect(() => {
    // With no save in flight the shown value is the settled one (it may arrive from the server).
    if (state.current.pending === 0) state.current.value = shown;
  }, [shown]);
  return (value: string) => {
    const save = state.current;
    const seq = ++save.latest;
    save.pending += 1;
    save.latestFailed = false;
    show(value);
    void write(value, shown).then((saved) => {
      save.pending -= 1;
      if (saved && seq < save.confirmed) {
        void write(save.value, value);
      } else if (saved && seq > save.confirmed) {
        save.confirmed = seq;
        save.value = value;
        if (save.latestFailed) show(value);
      } else if (!saved && seq === save.latest) {
        save.latestFailed = true;
        show(save.value);
      }
    });
  };
}

/** The accents each preset carries, once each; high contrast keeps its own and is left out. */
const PRESET_ACCENTS = THEME_PRESETS.filter((p) => p.id !== "high-contrast").reduce<
  { accent: string; nameKey: StringKey }[]
>((out, p) => {
  const value = p.dark.accent.toLowerCase();
  if (!out.some((a) => a.accent === value))
    out.push({ accent: value, nameKey: p.nameKey as StringKey });
  return out;
}, []);

const SWATCH_CLASS =
  "flex h-8 min-w-8 cursor-pointer items-center justify-center rounded-full border border-[color-mix(in_srgb,var(--text-primary)_12%,transparent)] contrast-more:border-[var(--border-strong)] px-2 text-xs text-[var(--text-secondary)] peer-checked:ring-2 peer-checked:ring-[var(--focus-ring)] peer-focus-visible:outline-2 peer-focus-visible:outline-[var(--focus-ring)]";

/**
 * The accent picker (ADR-0231 D8): the theme's own accent, each preset's accent, or any colour.
 * The pick is an accent seed layered over the theme; the resolver keeps its text readable.
 */
function AccentPicker({ accent, onPick }: { accent: string; onPick: (value: string) => void }) {
  const t = useT();
  const custom = useRef<HTMLInputElement>(null);
  // A colour input reports every step of a drag as input; save only the committed pick.
  useEffect(() => {
    const input = custom.current;
    if (!input) return;
    const commit = () => {
      if (isAccent(input.value.toLowerCase())) onPick(input.value.toLowerCase());
    };
    input.addEventListener("change", commit);
    return () => input.removeEventListener("change", commit);
  }, [onPick]);
  const option = (value: string, name: string, swatch: boolean) => (
    <label key={value || "default"} className="relative">
      <input
        type="radio"
        name="settings-accent"
        value={value}
        checked={accent === value}
        onChange={() => onPick(value)}
        className="peer sr-only"
      />
      {swatch ? (
        <span className={SWATCH_CLASS} style={{ backgroundColor: value }}>
          <span className="sr-only">{name}</span>
        </span>
      ) : (
        <span className={SWATCH_CLASS}>{name}</span>
      )}
    </label>
  );
  return (
    <div className="settings-row flex flex-wrap items-center justify-between gap-4">
      <span id="settings-accent-label" className="text-sm leading-none font-medium">
        {t("settingsAccentLabel")}
      </span>
      <div
        role="radiogroup"
        aria-labelledby="settings-accent-label"
        className="flex flex-wrap items-center gap-2"
      >
        {option("", t("settingsAccentDefault"), false)}
        {PRESET_ACCENTS.map((p) => option(p.accent, t(p.nameKey), true))}
        <input
          ref={custom}
          key={accent}
          type="color"
          aria-label={t("settingsAccentCustom")}
          defaultValue={accent || THEME_DEFAULT_ACCENT}
          className="h-8 w-10 cursor-pointer rounded-[var(--radius-control)] border border-[color-mix(in_srgb,var(--text-primary)_12%,transparent)] contrast-more:border-[var(--border-strong)] bg-transparent"
        />
      </div>
    </div>
  );
}

function stillWatchingValue(after: number): string {
  return after > 0 ? String(after) : STILL_WATCHING_OFF;
}

// The offered choices, plus a value another client stored outside them (6..10).
function stillWatchingOptions(after: number): string[] {
  const options: string[] = [...STILL_WATCHING_OPTIONS];
  const current = stillWatchingValue(after);
  return options.includes(current) ? options : [...options, current];
}

/** How many items this Profile has hidden, with one control to show them all again. */
function HiddenItemsRow() {
  const t = useT();
  const { mutes, failed, unhideAll } = useHiddenItems();
  const [pending, setPending] = useState(false);
  const count = mutes?.length ?? 0;
  return (
    <div className="settings-row flex flex-col gap-2">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <span className="text-sm text-[var(--text-primary)]" aria-live="polite">
          {t("hiddenItemsCount", { count: String(count) })}
        </span>
        <button
          type="button"
          className="bf-item-action"
          disabled={pending || mutes === null || count === 0}
          onClick={() => {
            setPending(true);
            void unhideAll().finally(() => setPending(false));
          }}
        >
          {t("hiddenItemsUnhideAll")}
        </button>
      </div>
      <span className="text-sm text-[var(--text-muted)]">{t("hiddenItemsLead")}</span>
      {failed && (
        <span role="status" className="text-sm text-[var(--state-danger)]">
          {t("itemActionFailed")}
        </span>
      )}
    </div>
  );
}
