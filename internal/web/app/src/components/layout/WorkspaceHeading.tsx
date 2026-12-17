import { useId } from "react";
import { PageHeader, type PageHeaderProps } from "./PageHeader";

const strands = Array.from({ length: 32 }, (_, i) => i * 3);

/** A static print behind the title. Controls stay on the page surface in compact layouts. */
export function WorkspaceHeading({
  title,
  actions,
  compact = false,
}: Pick<PageHeaderProps, "title" | "actions"> & { compact?: boolean }) {
  const gradient = useId();
  return (
    <div className="bf-workspace-heading" data-compact={compact || undefined}>
      <svg aria-hidden="true" focusable="false" viewBox="0 0 640 130" preserveAspectRatio="none">
        <defs>
          <linearGradient id={gradient}>
            <stop stopColor="currentColor" stopOpacity="0" />
            <stop offset=".48" stopColor="currentColor" stopOpacity=".94" />
            <stop offset="1" stopColor="currentColor" stopOpacity=".24" />
          </linearGradient>
        </defs>
        {strands.map((y) => (
          <path
            key={y}
            fill="none"
            stroke={`url(#${gradient})`}
            vectorEffect="non-scaling-stroke"
            d={`M0 ${78 + y * 0.4} C210 ${175 - y * 1.4} 360 ${-92 + y * 1.62} 650 ${30 + y}`}
          />
        ))}
      </svg>
      <PageHeader title={title} actions={actions} />
    </div>
  );
}
