import { ArrowLeft } from "lucide-react";
import * as React from "react";
import { Link } from "react-router";

import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

export type PageHeaderBack =
  | { label: string; to: string; onClick?: never }
  | { label: string; onClick: () => void; to?: never };

export interface PageHeaderProps extends Omit<React.ComponentProps<"header">, "title"> {
  back?: PageHeaderBack | React.ReactNode;
  title?: React.ReactNode;
  subtitle?: React.ReactNode;
  actions?: React.ReactNode;
}

function isBackConfig(value: PageHeaderProps["back"]): value is PageHeaderBack {
  return (
    typeof value === "object" &&
    value !== null &&
    !React.isValidElement(value) &&
    "label" in value &&
    typeof value.label === "string"
  );
}

/**
 * Standardized page header with consistent back slot, h1 title, optional
 * subtitle lead, and right-aligned actions slot.
 */
export function PageHeader({
  back,
  title,
  subtitle,
  actions,
  className,
  ...props
}: PageHeaderProps) {
  let backNode: React.ReactNode = null;
  if (back) {
    if (isBackConfig(back)) {
      backNode =
        back.to !== undefined ? (
          <Button variant="ghost" size="sm" asChild className="-ml-2 self-start">
            <Link to={back.to}>
              <ArrowLeft className="size-4" aria-hidden />
              {back.label}
            </Link>
          </Button>
        ) : (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="-ml-2 self-start"
            onClick={back.onClick}
          >
            <ArrowLeft className="size-4" aria-hidden />
            {back.label}
          </Button>
        );
    } else {
      backNode = back;
    }
  }

  return (
    <header
      data-slot="page-header"
      className={cn("flex flex-col gap-2 pt-2", className)}
      {...props}
    >
      {backNode && (
        <div data-slot="page-header-back" className="flex items-center">
          {backNode}
        </div>
      )}
      {(title || subtitle || actions) && (
        <div className="flex flex-col gap-3 sm:flex-row sm:items-end sm:justify-between sm:gap-4">
          <div className="flex min-w-0 flex-col gap-1.5 sm:flex-1">
            {title && <h1 className="bf-page-title">{title}</h1>}
            {subtitle && <p className="bf-lead max-w-2xl">{subtitle}</p>}
          </div>
          {actions && (
            <div
              data-slot="page-header-actions"
              className="flex flex-wrap items-center gap-2 sm:shrink-0"
            >
              {actions}
            </div>
          )}
        </div>
      )}
    </header>
  );
}
