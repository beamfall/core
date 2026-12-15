import { ArrowLeft } from "lucide-react";
import * as React from "react";
import { Link } from "react-router";

import { cn } from "@/lib/utils";

export type DetailHeroBack =
  | { label: string; to: string; onClick?: never }
  | { label: string; onClick: () => void; to?: never };

export interface DetailHeroLayoutProps extends Omit<React.ComponentProps<"section">, "title"> {
  /** Outer landmark tag: "section" (MediaDetailPage) or "header" (Entity / Collection / Playlist). */
  as?: "section" | "header";
  /** Full-bleed backdrop element rendered behind the scrim inside `.bf-detail-stage`. */
  backdrop?: React.ReactNode;
  /** Reserves backdrop vertical rhythm even before the backdrop image loads. */
  hasBackdrop?: boolean;
  /** Back action config or custom `.bf-detail-back` node rendered directly inside `.bf-detail-stage`. */
  back?: DetailHeroBack | React.ReactNode;
  /** Optional poster/artwork element (preserve `.bf-detail-poster` for View Transitions). */
  artwork?: React.ReactNode;
  /** Wide still lockup treatment (e.g. ordered episode/chapter thumbnail). */
  wideArtwork?: boolean;
  /** Optional eyebrow / parent breadcrumbs rendered directly above the title. */
  eyebrow?: React.ReactNode;
  /** Primary heading text/content (wrapped in `<h1 className="bf-page-title">`). */
  title?: React.ReactNode;
  /** Optional id for the `<h1>` element (used with `aria-labelledby`). */
  titleId?: string;
  /** Placeholder node (e.g. `<Skeleton>`) shown in place of `<h1>` while loading. */
  titlePlaceholder?: React.ReactNode;
  /** Optional subtitle / people / sibling nav directly below the title. */
  subtitle?: React.ReactNode;
  /** Optional metadata facts / chips / counts row. */
  meta?: React.ReactNode;
  /** Optional overview / description / field list below the heading block. */
  body?: React.ReactNode;
  /** Optional primary and secondary action controls. */
  actions?: React.ReactNode;
  /** Optional inline alert / retry block inside the hero copy column. */
  footer?: React.ReactNode;
  /** Compact horizontal layout mode (e.g. category/genre entity pages). */
  compact?: boolean;
  /** Custom row rendered instead of `.bf-detail-lockup` when `compact` is true. */
  compactContent?: React.ReactNode;
  /** Extra classes for `.bf-detail-lockup`. */
  lockupClassName?: string;
  /** Extra classes for `.bf-detail-copy`. */
  copyClassName?: string;
}

function isBackConfig(value: DetailHeroLayoutProps["back"]): value is DetailHeroBack {
  return (
    typeof value === "object" &&
    value !== null &&
    !React.isValidElement(value) &&
    "label" in value &&
    typeof value.label === "string"
  );
}

/**
 * Shared hero stage layout for detail pages (Media, Entity, Collection, Playlist):
 * aligns Back button, backdrop, artwork lockup (preserving `.bf-detail-poster` for
 * shared-element View Transitions), title, metadata, overview, and action rows.
 */
export function DetailHeroLayout({
  as = "section",
  backdrop,
  hasBackdrop = false,
  back,
  artwork,
  wideArtwork = false,
  eyebrow,
  title,
  titleId,
  titlePlaceholder,
  subtitle,
  meta,
  body,
  actions,
  footer,
  compact = false,
  compactContent,
  lockupClassName,
  copyClassName,
  className,
  ...props
}: DetailHeroLayoutProps) {
  let backNode: React.ReactNode = null;
  if (back) {
    if (isBackConfig(back)) {
      backNode =
        back.to !== undefined ? (
          <Link to={back.to} className="bf-detail-back">
            <ArrowLeft aria-hidden />
            {back.label}
          </Link>
        ) : (
          <button type="button" className="bf-detail-back" onClick={back.onClick}>
            <ArrowLeft aria-hidden />
            {back.label}
          </button>
        );
    } else {
      backNode = back;
    }
  }

  const Stage = as;
  const HeadingGroup = as === "header" ? "div" : "header";

  return (
    <Stage
      data-slot="detail-hero-layout"
      className={cn(
        "bf-detail-stage relative isolate flex flex-col",
        compact && "bf-entity-hero-compact",
        className,
      )}
      data-backdrop={!compact && (hasBackdrop || backdrop) ? "" : undefined}
      {...props}
    >
      {!compact && backdrop}
      {backNode}
      {compact ? (
        compactContent
      ) : (
        <div
          className={cn(
            "bf-detail-lockup mt-6 grid gap-6",
            !artwork && "grid-cols-1",
            lockupClassName,
          )}
          data-wide={wideArtwork ? "" : undefined}
        >
          {artwork}
          <div className={cn("bf-detail-copy flex min-w-0 flex-col gap-3", copyClassName)}>
            <HeadingGroup className="bf-detail-heading flex flex-col gap-2">
              {eyebrow}
              {title ? (
                <h1 id={titleId} className="bf-page-title m-0" dir="auto">
                  {title}
                </h1>
              ) : (
                titlePlaceholder
              )}
              {subtitle}
              {meta}
            </HeadingGroup>
            {body}
            {actions}
            {footer}
          </div>
        </div>
      )}
    </Stage>
  );
}
