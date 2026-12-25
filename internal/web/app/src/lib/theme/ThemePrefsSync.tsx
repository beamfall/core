import { useEffect, useRef } from "react";
import { fetchThemes } from "@/lib/graphql/themes";
import { fetchClientPrefs } from "@/lib/graphql/viewer";
import { useRegister } from "@/lib/register";
import { useSession } from "@/lib/session";
import { isAccent, isPluginSkinId, isPresetId, THEME_PREF_KEYS } from "./runtime";
import { THEME_DEFAULT_PRESET } from "./theme.generated";

/**
 * Applies the signed-in Profile's theme once per Profile (CORE-1179, CORE-1184): its preset
 * (theme.preset), its accent seed (theme.accent) and the saved theme theme.selected names, which
 * is read from core's themes. A Profile without a stored preset gets the default. Failures keep the
 * theme already on screen, which is the device's cached copy, so an offline device keeps the last
 * resolved theme. A choice made while the reads are in flight wins: the stale read is dropped
 * rather than overwriting the newer choice.
 */
export function ThemePrefsSync() {
  const { session } = useSession();
  const { preset, accent, savedTheme, setPreset, setAccent, setSavedTheme } = useRegister();
  const profileID = session?.profileID ?? null;
  const choice = `${preset}\n${accent}\n${savedTheme?.id ?? ""}`;
  const choiceRef = useRef(choice);
  choiceRef.current = choice;

  useEffect(() => {
    if (!profileID) return;
    let cancelled = false;
    const choiceAtStart = choiceRef.current;
    (async () => {
      const prefs = await fetchClientPrefs();
      const value = (key: string) => prefs.find((pref) => pref.key === key)?.value ?? "";
      const selected = value(THEME_PREF_KEYS.selected);
      const storedPreset = value(THEME_PREF_KEYS.preset);
      const storedAccent = value(THEME_PREF_KEYS.accent);
      const needsThemes = Boolean(selected) || isPluginSkinId(storedPreset);
      const themeList = needsThemes ? await fetchThemes() : [];
      const saved = selected ? themeList.find((theme) => theme.themeID === selected) : undefined;
      const pluginSkin =
        !saved && isPluginSkinId(storedPreset)
          ? themeList.find((theme) => theme.themeID === storedPreset)
          : undefined;
      if (cancelled || choiceRef.current !== choiceAtStart) return;
      setAccent(isAccent(storedAccent) ? storedAccent : "");
      if (saved) {
        setPreset(isPresetId(storedPreset) ? storedPreset : THEME_DEFAULT_PRESET);
        setSavedTheme({ id: saved.themeID, document: saved.document });
      } else if (pluginSkin) {
        setPreset(pluginSkin.themeID);
        setSavedTheme({ id: pluginSkin.themeID, document: pluginSkin.document });
      } else {
        setPreset(isPresetId(storedPreset) ? storedPreset : THEME_DEFAULT_PRESET);
        setSavedTheme(null);
      }
    })().catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [profileID, setPreset, setAccent, setSavedTheme]);

  return null;
}
