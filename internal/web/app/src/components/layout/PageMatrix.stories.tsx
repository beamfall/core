import type { Meta, StoryObj } from "@storybook/react-vite";
import { Play, Plus, RefreshCw } from "lucide-react";
import { useState } from "react";
import { expect, userEvent, within } from "storybook/test";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import {
  DetailHeroLayout,
  PageContainer,
  type PageContainerWidth,
  PageHeader,
  StateView,
} from "./index";

const meta: Meta = {
  title: "Tier 2 / Page Matrix",
  tags: ["autodocs"],
};

export default meta;

interface MatrixPageArgs {
  width: PageContainerWidth;
  title: string;
  retryLabel: string;
}

function LoadingPage({ width }: { width: PageContainerWidth }) {
  return (
    <PageContainer width={width}>
      <PageHeader
        back={{ label: "Back to Library", to: "/library" }}
        title="Loading media item"
        subtitle="Fetching stream metadata and artwork from your Beamfall server."
      />
      <DetailHeroLayout
        aria-busy="true"
        artwork={<Skeleton className="aspect-[2/3] w-44 rounded-[var(--radius-card)]" />}
        eyebrow={<Skeleton className="h-3.5 w-24" />}
        titlePlaceholder={<Skeleton className="h-9 w-64 max-w-full" />}
        meta={
          <div className="flex gap-2">
            <Skeleton className="h-5 w-14" />
            <Skeleton className="h-5 w-16" />
          </div>
        }
        body={
          <div className="space-y-2">
            <Skeleton className="h-4 w-full max-w-xl" />
            <Skeleton className="h-4 w-4/5 max-w-lg" />
          </div>
        }
        actions={
          <div className="flex gap-2">
            <Skeleton className="h-9 w-24" />
            <Skeleton className="h-9 w-28" />
          </div>
        }
      />
    </PageContainer>
  );
}

function PopulatedPage({ width, title }: { width: PageContainerWidth; title: string }) {
  return (
    <PageContainer width={width}>
      <PageHeader
        back={{ label: "Back to Library", to: "/library" }}
        title={title}
        subtitle="Complete detail composition combining PageContainer, PageHeader, and DetailHeroLayout."
        actions={
          <>
            <Button variant="outline" size="sm">
              <RefreshCw aria-hidden />
              Refresh
            </Button>
            <Button size="sm">
              <Plus aria-hidden />
              Add to collection
            </Button>
          </>
        }
      />
      <DetailHeroLayout
        artwork={
          <div className="bf-detail-poster flex aspect-[2/3] w-44 items-end rounded-[var(--radius-card)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-3">
            <span className="text-xs font-medium text-[var(--text-muted)]">2:3 Poster</span>
          </div>
        }
        eyebrow={
          <span className="text-xs font-semibold text-[var(--text-secondary)]">
            Sci-Fi Anthology
          </span>
        }
        title="Orbital Horizon"
        meta={
          <div className="flex flex-wrap gap-2">
            <Badge variant="secondary">2026</Badge>
            <Badge variant="secondary">2h 14m</Badge>
            <Badge variant="outline">4K HDR10</Badge>
          </div>
        }
        body={
          <p className="m-0 max-w-2xl text-sm text-[var(--text-secondary)]">
            A crew stationed at the edge of the heliosphere decodes a recurring signal from a lost
            survey vessel.
          </p>
        }
        actions={
          <div className="flex flex-wrap gap-2">
            <Button>
              <Play aria-hidden />
              Play
            </Button>
            <Button variant="outline">Watchlist</Button>
          </div>
        }
      />
      <Card>
        <CardHeader>
          <CardTitle>Chapters &amp; Streams</CardTitle>
        </CardHeader>
        <CardContent className="text-sm text-[var(--text-secondary)]">
          Direct Play ready: HEVC 10-bit video, Atmos 7.1 audio, and 2 subtitle tracks.
        </CardContent>
      </Card>
    </PageContainer>
  );
}

function EmptyPage({ width }: { width: PageContainerWidth }) {
  return (
    <PageContainer width={width}>
      <PageHeader
        back={{ label: "Back to Library", to: "/library" }}
        title="Collections"
        subtitle="Curated groups shared across profiles on this server."
      />
      <div className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)]">
        <StateView
          kind="empty"
          title="No collections yet"
          description="Create a manual or smart collection to organize items in this library."
          action={
            <Button variant="outline" size="sm">
              <Plus aria-hidden />
              Create collection
            </Button>
          }
        />
      </div>
    </PageContainer>
  );
}

function ErrorPage({ width, retryLabel }: { width: PageContainerWidth; retryLabel: string }) {
  const [retried, setRetried] = useState(0);
  return (
    <PageContainer width={width}>
      <PageHeader
        back={{ label: "Back to Library", to: "/library" }}
        title="Media Details"
        subtitle="Server response failed while loading this resource."
      />
      <div className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)]">
        <StateView
          kind="error"
          title="Could not load item"
          description={
            retried > 0
              ? `Retried ${retried} time(s). Server unreachable.`
              : "Check your server connection and try again."
          }
          onRetry={() => setRetried((count) => count + 1)}
          retryLabel={retryLabel}
        />
      </div>
    </PageContainer>
  );
}

export const Matrix: StoryObj<MatrixPageArgs> = {
  name: "Full-Page State Matrix",
  args: {
    width: "wide",
    title: "Media Detail",
    retryLabel: "Try again",
  },
  argTypes: {
    width: {
      control: "inline-radio",
      options: ["narrow", "medium", "wide", "full"],
      description: "PageContainer width tier applied across all four states",
    },
    title: { control: "text", description: "Populated page header title" },
    retryLabel: { control: "text", description: "Retry button label in the error state" },
  },
  render: (args) => (
    <div className="flex flex-col gap-10">
      <section aria-label="Loading page state" className="space-y-2">
        <Badge variant="outline">State 1 / Loading</Badge>
        <div className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] p-4">
          <LoadingPage width={args.width} />
        </div>
      </section>

      <section aria-label="Populated page state" className="space-y-2">
        <Badge variant="secondary">State 2 / Populated</Badge>
        <div className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] p-4">
          <PopulatedPage width={args.width} title={args.title} />
        </div>
      </section>

      <section aria-label="Empty page state" className="space-y-2">
        <Badge variant="outline">State 3 / Empty</Badge>
        <div className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] p-4">
          <EmptyPage width={args.width} />
        </div>
      </section>

      <section aria-label="Error page state" className="space-y-2">
        <Badge variant="destructive">State 4 / Error</Badge>
        <div className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] p-4">
          <ErrorPage width={args.width} retryLabel={args.retryLabel} />
        </div>
      </section>
    </div>
  ),
};

export const Loading: StoryObj<{ width: PageContainerWidth }> = {
  args: { width: "wide" },
  argTypes: {
    width: { control: "inline-radio", options: ["narrow", "medium", "wide", "full"] },
  },
  render: (args) => <LoadingPage width={args.width} />,
};

export const Populated: StoryObj<{ width: PageContainerWidth; title: string }> = {
  args: { width: "wide", title: "Media Detail" },
  argTypes: {
    width: { control: "inline-radio", options: ["narrow", "medium", "wide", "full"] },
    title: { control: "text" },
  },
  render: (args) => <PopulatedPage width={args.width} title={args.title} />,
};

export const Empty: StoryObj<{ width: PageContainerWidth }> = {
  args: { width: "medium" },
  argTypes: {
    width: { control: "inline-radio", options: ["narrow", "medium", "wide", "full"] },
  },
  render: (args) => <EmptyPage width={args.width} />,
};

export const ErrorState: StoryObj<{ width: PageContainerWidth; retryLabel: string }> = {
  name: "Error",
  args: { width: "medium", retryLabel: "Try again" },
  argTypes: {
    width: { control: "inline-radio", options: ["narrow", "medium", "wide", "full"] },
    retryLabel: { control: "text" },
  },
  render: (args) => <ErrorPage width={args.width} retryLabel={args.retryLabel} />,
  play: async ({ canvasElement, args }) => {
    const canvas = within(canvasElement);
    const retryBtn = canvas.getByRole("button", { name: args.retryLabel });
    await userEvent.click(retryBtn);
    await expect(
      canvas.getByText(/Retried 1 time\(s\)\. Server unreachable\./),
    ).toBeInTheDocument();
  },
};
