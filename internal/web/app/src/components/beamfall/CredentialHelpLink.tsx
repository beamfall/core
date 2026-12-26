import { isHttpsURL } from "@/components/beamfall/MetadataAttributionText";
import { displayString } from "@/lib/display";
import { useDisplayLocale, useT } from "@/lib/i18n";
import type { ProviderKey } from "@/lib/providerKeys";

/**
 * The field label for a provider key: the plugin's own credential name when it
 * declares one (CORE-1127, for example a subscriber PIN), else "<provider> API key".
 */
export function useProviderKeyFieldLabel(): (key: ProviderKey) => string {
  const t = useT();
  const locale = useDisplayLocale();
  return (key) =>
    displayString(key.credentialHelp?.label, locale) ||
    (key.label
      ? t(key.personal ? "pluginPersonalKeyName" : "pluginKeyField", { provider: key.label })
      : t("pluginKeyFieldGeneric"));
}

/** The provider's name for prose, never the credential ref (CORE-2190). */
export function useProviderKeyName(): (key: ProviderKey) => string {
  const t = useT();
  return (key) => key.label || t("pluginKeyProviderGeneric");
}

// CredentialHelpLink (CORE-1127): the plugin-declared page where an owner gets
// the credential. The text is plugin data rendered as text (ADR-0012 §5); only
// an https link renders, opening without an opener or referrer.
export function CredentialHelpLink({ providerKey }: { providerKey: ProviderKey }) {
  const t = useT();
  const locale = useDisplayLocale();
  const help = providerKey.credentialHelp;
  const label = displayString(help?.helpLabel, locale);
  const showHelp = Boolean(help?.helpURL && label && isHttpsURL(help.helpURL));
  const showSignup = Boolean(
    help?.signupURL && isHttpsURL(help.signupURL) && help.signupURL !== help.helpURL,
  );
  if (!showHelp && !showSignup) return null;
  return (
    <>
      {showHelp && help?.helpURL && (
        <a
          className="flex min-h-[24px] items-center text-xs underline underline-offset-2"
          href={help.helpURL}
          target="_blank"
          rel="noopener noreferrer"
        >
          {label}
        </a>
      )}
      {showSignup && help?.signupURL && (
        <a
          className="flex min-h-[24px] items-center text-xs underline underline-offset-2"
          href={help.signupURL}
          target="_blank"
          rel="noopener noreferrer"
        >
          {t("pluginKeySignup")}
        </a>
      )}
    </>
  );
}
