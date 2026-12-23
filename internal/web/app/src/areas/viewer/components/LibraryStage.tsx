import {
  ArrowUpRight,
  BookOpen,
  Camera,
  ChevronLeft,
  ChevronRight,
  Clapperboard,
  Disc3,
  Film,
  Mic2,
  Play,
  Podcast,
} from "lucide-react";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { useT } from "@/lib/i18n";
import { artworkBucketURL } from "../lib/artwork";
import { type RenderFocusAnchor, rememberRenderFocus } from "../lib/renderFocus";
import "@/components/chrome/library-stage.css";

const icons = {
  filmtv: Film,
  music: Disc3,
  podcasts: Podcast,
  audiobook: BookOpen,
  photos: Camera,
  archive: Clapperboard,
  karaoke: Mic2,
};
export type LibraryKind = keyof typeof icons;
export function libraryKind(id?: string | null): LibraryKind | undefined {
  return id && Object.hasOwn(icons, id) ? (id as LibraryKind) : undefined;
}
export interface Stage {
  kind: LibraryKind;
  label: string;
  index: number;
  total: number;
  focus?: RenderFocusAnchor;
  move: (offset: number) => void;
}
export function LibraryMark({ kind }: { kind: LibraryKind }) {
  const Icon = icons[kind];
  return (
    <span className="bf-library-mark" data-kind={kind} aria-hidden>
      <Icon size={21} />
    </span>
  );
}
export function LibraryStage({
  stage,
  title,
  byline,
  description,
  art,
  progress,
  open,
  play,
}: {
  stage: Stage;
  title: string;
  byline: string;
  description?: string;
  art: string;
  progress?: number;
  open: () => void;
  play?: () => void;
}) {
  const t = useT();
  const [failed, setFailed] = useState("");
  const Icon = icons[stage.kind];
  const cover = art && failed !== art;
  return (
    <div className="bf-library-stage" data-kind={stage.kind}>
      <div className="bf-stage-art" aria-hidden>
        <div className="bf-stage-print">
          <Icon strokeWidth={1.1} />
          {cover && (
            <img
              key={art}
              src={artworkBucketURL(art, "w640")}
              alt=""
              fetchPriority="high"
              onError={() => setFailed(art)}
              ref={(el) => {
                if (el?.complete && el.naturalWidth) el.dataset.loaded = "true";
              }}
              onLoad={(e) => {
                e.currentTarget.dataset.loaded = "true";
              }}
            />
          )}
        </div>
      </div>
      <div className="bf-stage-copy">
        <div className="bf-stage-kicker">
          <Icon aria-hidden size={16} />
          {stage.label}
        </div>
        <div aria-live="polite" aria-atomic="true">
          <h2 dir="auto">{title}</h2>
          {byline && <p dir="auto">{byline}</p>}
          {description && (
            <p className="bf-stage-summary" dir="auto">
              {description}
            </p>
          )}
          {progress !== undefined && (
            <div className="bf-stage-progress">
              <progress
                value={progress}
                max={100}
                aria-label={t("mediaDetailProgress", { percent: progress })}
              />
              {t("mediaDetailProgress", { percent: progress })}
            </div>
          )}
        </div>
      </div>
      <div className="bf-stage-actions">
        <Button
          type="button"
          data-focus-item={stage.focus ? "" : undefined}
          data-focus-navigation={stage.focus?.navigation}
          data-focus-section={stage.focus?.section}
          data-focus-id={stage.focus?.item}
          onFocus={() => {
            if (stage.focus) rememberRenderFocus(stage.focus);
          }}
          onClick={play ?? open}
        >
          {play ? <Play aria-hidden /> : <ArrowUpRight aria-hidden />}
          {play ? t(progress === undefined ? "play" : "cardResume") : t("cardOpen")}
        </Button>
        {play && (
          <Button type="button" variant="outline" onClick={open}>
            {t("cardOpen")}
            <ArrowUpRight aria-hidden />
          </Button>
        )}
        {stage.total > 1 && (
          <div className="bf-stage-paging">
            <Button
              type="button"
              size="icon"
              variant="ghost"
              aria-label={t("shelfScrollPrev")}
              onClick={() => stage.move(-1)}
            >
              <ChevronLeft aria-hidden />
            </Button>
            <span>
              {stage.index + 1} / {stage.total}
            </span>
            <Button
              type="button"
              size="icon"
              variant="ghost"
              aria-label={t("shelfScrollNext")}
              onClick={() => stage.move(1)}
            >
              <ChevronRight aria-hidden />
            </Button>
          </div>
        )}
      </div>
    </div>
  );
}
