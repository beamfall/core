// Theme Studio live preview (ADR-0231 D8, CORE-1185): sample home, detail, player chrome and
// settings pages drawn in one scheme of a resolved draft. The pane carries the resolver's palette
// as --tp-<role> properties and its knob scales, so it shows the draft beside the app's own theme
// without re-skinning the app. The pages are pictures, not controls: nothing in them is focusable.

import type { CSSProperties } from "react";
import { useT } from "@/lib/i18n";
import { type ResolvedTheme, THEME_ROLES, type ThemeScheme } from "@/lib/theme/resolver";
import "./ThemePreview.css";

export function ThemePreview({ theme, scheme }: { theme: ResolvedTheme; scheme: ThemeScheme }) {
  const t = useT();
  const palette = theme[scheme];
  const style: Record<string, string | number> = {
    "--tp-radius": theme.scales.radius,
    "--tp-space": theme.scales.spacing,
    "--tp-type": theme.scales.type,
    colorScheme: scheme,
  };
  for (const role of THEME_ROLES) style[`--tp-${role}`] = palette[role];
  const schemeName = t(scheme === "dark" ? "settingsSchemeDark" : "settingsSchemeLight");

  return (
    <figure
      className="theme-preview"
      style={style as CSSProperties}
      data-typeface={theme.knobs.typeface}
      data-material={theme.knobs.material}
      data-artwork-tint={theme.knobs.artworkTint}
      aria-label={t("themeStudioPreviewScheme", { scheme: schemeName })}
    >
      <figcaption className="theme-preview__label">{schemeName}</figcaption>

      <section className="theme-preview__page">
        <div className="theme-preview__label">{t("themeStudioPreviewHome")}</div>
        <div className="theme-preview__heading">{t("themeStudioPreviewShelf")}</div>
        <div className="theme-preview__shelf">
          {[0, 1, 2].map((n) => (
            <div key={n} className="grid gap-1">
              <div className="theme-preview__art" />
              <div className="theme-preview__progress">
                <span />
              </div>
            </div>
          ))}
        </div>
      </section>

      <section className="theme-preview__page">
        <div className="theme-preview__label">{t("themeStudioPreviewDetail")}</div>
        <div className="theme-preview__art theme-preview__art--wide" />
        <div className="theme-preview__heading">{t("themeStudioPreviewTitle")}</div>
        <div className="theme-preview__muted">{t("themeStudioPreviewMeta")}</div>
        <div className="theme-preview__row">
          <span className="theme-preview__cta theme-preview__focus">
            {t("themeStudioPreviewPlay")}
          </span>
          <span className="theme-preview__secondary">{t("themeStudioPreviewMore")}</span>
        </div>
      </section>

      <section className="theme-preview__chrome">
        <div className="theme-preview__label">{t("themeStudioPreviewPlayer")}</div>
        <div className="theme-preview__progress">
          <span />
        </div>
        <div className="theme-preview__row">
          <span className="theme-preview__pill theme-preview__pill--direct">
            {t("themeStudioPreviewDirect")}
          </span>
          <span className="theme-preview__pill theme-preview__pill--warning">
            {t("themeStudioPreviewWarning")}
          </span>
        </div>
      </section>

      <section className="theme-preview__page">
        <div className="theme-preview__label">{t("themeStudioPreviewSettings")}</div>
        <div className="theme-preview__setting">
          <span>{t("themeStudioPreviewSettingRow")}</span>
          <span className="theme-preview__switch">
            <span />
          </span>
        </div>
      </section>
    </figure>
  );
}
