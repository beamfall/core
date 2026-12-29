import { useT } from "@/lib/i18n";

// Present the same manual actions with or without profile autoplay.
export function UpNextCard({
  title,
  countdown,
  onPlay,
  onDismiss,
}: {
  title: string;
  countdown: number | null;
  onPlay: () => void;
  onDismiss: () => void;
}) {
  const t = useT();
  return (
    <div className="bf-up-next" role="region" aria-label={t("upNext")}>
      <span className="bf-up-next-title">{t("upNext")}</span>
      {title && <span className="bf-up-next-media">{title}</span>}
      {countdown !== null && (
        <span className="bf-up-next-countdown" aria-live="polite">
          {t("upNextCountdownPrefix")}
          {countdown}
          {t("upNextCountdownSuffix")}
        </span>
      )}
      <div className="bf-up-next-actions">
        <button type="button" className="bf-control is-primary" onClick={onPlay}>
          {t("playNow")}
        </button>
        <button type="button" className="bf-control" onClick={onDismiss}>
          {t("dismiss")}
        </button>
      </div>
    </div>
  );
}
