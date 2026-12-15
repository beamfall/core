import type * as React from "react";

import { cn } from "@/lib/utils";

export type PageContainerWidth = "narrow" | "medium" | "wide" | "full";

const WIDTH_CLASSES: Record<PageContainerWidth, string> = {
  narrow: "max-w-2xl",
  medium: "max-w-4xl",
  wide: "max-w-7xl",
  full: "w-full",
};

export interface PageContainerProps extends React.ComponentProps<"div"> {
  width?: PageContainerWidth;
}

/**
 * Standardized page width and vertical rhythm container for viewer/app pages.
 */
export function PageContainer({
  width = "wide",
  className,
  children,
  ...props
}: PageContainerProps) {
  return (
    <div
      data-slot="page-container"
      data-width={width}
      className={cn("mx-auto flex w-full flex-col gap-6", WIDTH_CLASSES[width], className)}
      {...props}
    >
      {children}
    </div>
  );
}
