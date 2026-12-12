import { useEffect } from "react";
import { fetchClientPrefs } from "@/lib/graphql/viewer";
import { INTERFACE_LANGUAGE_PREF_KEY, offeredLocale, useI18n } from "@/lib/i18n";
import { useSession } from "@/lib/session";

/**
 * Applies the signed-in Profile's interface language (profile.language in profile_client_prefs)
 * once per Profile (CORE-2124): the app renders in it and every request names it in
 * Accept-Language. A Profile with no offered language stored follows the browser's languages. A
 * failed read keeps the language on screen.
 */
export function LanguagePrefsSync() {
  const { session } = useSession();
  const { setLocale } = useI18n();
  const profileID = session?.profileID ?? null;

  useEffect(() => {
    if (!profileID) return;
    let cancelled = false;
    fetchClientPrefs()
      .then((prefs) => {
        if (cancelled) return;
        setLocale(offeredLocale(prefs.find((p) => p.key === INTERFACE_LANGUAGE_PREF_KEY)?.value));
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [profileID, setLocale]);

  return null;
}
