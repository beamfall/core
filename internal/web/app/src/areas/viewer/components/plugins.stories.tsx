import type { Meta, StoryObj } from "@storybook/react-vite";
import { type ReactNode, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import type {
  FeedSubscription,
  PluginSurfaceActionResponse,
  PluginSurfaceDescriptor,
  PluginSurfaceItem,
  PluginSurfaceQueryResponse,
} from "@/lib/graphql/types";
import { createPosterSvgDataUri } from "@/storybook/fixtures";
import { FeedHealth } from "./feeds/FeedHealth";
import { FeedList } from "./feeds/FeedList";
import { FeedRouteSelect } from "./feeds/FeedRouteSelect";
import { PluginSurfaceRenderer } from "./PluginSurfaceRenderer";

const meta: Meta = {
  title: "Plugins/Plugin Surfaces",
  tags: ["autodocs"],
};

export default meta;

type Story = StoryObj;

type GraphQLHandler = (
  query: string,
  variables: Record<string, unknown>,
) => unknown | Promise<unknown>;

function MockGraphQL({ handler, children }: { handler: GraphQLHandler; children: ReactNode }) {
  const originalFetchRef = useRef<typeof fetch | null>(null);
  const handlerRef = useRef(handler);
  handlerRef.current = handler;

  const mockFetch = useMemo<typeof fetch>(() => {
    return async (input, init) => {
      const url =
        typeof input === "string" ? input : input instanceof Request ? input.url : String(input);
      if (url.endsWith("/api/graphql") && init?.body) {
        const parsed = JSON.parse(String(init.body)) as {
          query?: string;
          variables?: Record<string, unknown>;
        };
        const payload = await handlerRef.current(parsed.query ?? "", parsed.variables ?? {});
        return new Response(JSON.stringify(payload), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (originalFetchRef.current) {
        return originalFetchRef.current(input, init);
      }
      return new Response(JSON.stringify({ data: {} }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    };
  }, []);

  if (originalFetchRef.current === null && globalThis.fetch !== mockFetch) {
    originalFetchRef.current = globalThis.fetch;
  }
  globalThis.fetch = mockFetch;

  useLayoutEffect(() => {
    globalThis.fetch = mockFetch;
  }, [mockFetch]);

  useEffect(() => {
    globalThis.fetch = mockFetch;
    return () => {
      if (originalFetchRef.current && globalThis.fetch === mockFetch) {
        globalThis.fetch = originalFetchRef.current;
      }
    };
  }, [mockFetch]);

  return <>{children}</>;
}

const SAMPLE_SURFACE: PluginSurfaceDescriptor = {
  pluginID: "community.archive",
  surfaceID: "catalog-search",
  placement: "search",
  title: "Public Domain Archive",
  navLabel: "Archive",
  description: "Search curated public-domain films and audio recordings.",
  searchPlaceholder: "Search archive title or creator...",
  searchable: true,
  adminOnly: false,
  healthy: true,
  officialSigned: true,
  pluginProvenance: "First-Party",
  pluginTrustState: "Trusted",
};

const INITIAL_ITEMS: PluginSurfaceItem[] = [
  {
    id: "arc-1",
    title: "His Girl Friday (1940)",
    subtitle: "Howard Hawks · 92 min",
    description:
      "Restored 35mm transfer with verified English closed captions and multi-track audio.",
    imageURL: createPosterSvgDataUri("His Girl Friday", "1940 · 92 min", "arc-1"),
    badgeLabel: "Available",
    badgeTone: "success",
    mediaID: "media-archive-1",
    meta: [
      { label: "Format", value: "HEVC 1080p" },
      { label: "License", value: "Public Domain" },
    ],
    actions: [
      { id: "queue", label: "Queue import", tone: "primary" },
      {
        id: "tag",
        label: "Add note",
        promptLabel: "Curator note",
        confirmMessage: "Attach an operator note to this archive entry.",
      },
    ],
  },
  {
    id: "arc-2",
    title: "Voyage to the Moon (1902)",
    subtitle: "Georges Melies · 14 min",
    description: "Hand-tinted restoration from the archival print with orchestral accompaniment.",
    imageURL: createPosterSvgDataUri("Voyage to the Moon", "1902 · 14 min", "arc-2"),
    badgeLabel: "Queued",
    badgeTone: "accent",
    meta: [
      { label: "Format", value: "AV1 4K" },
      { label: "Size", value: "1.4 GB" },
    ],
    actions: [
      { id: "prioritize", label: "Move to front" },
      {
        id: "cancel",
        label: "Cancel",
        tone: "danger",
        confirmMessage: "Remove this item from the import queue?",
      },
    ],
  },
  {
    id: "arc-3",
    title: "The General (1926)",
    subtitle: "Buster Keaton · 78 min",
    description: "Silent era comedy feature with dual score tracks and intertitle subtitles.",
    imageURL: createPosterSvgDataUri("The General", "1926 · 78 min", "arc-3"),
    badgeLabel: "Checksum mismatch",
    badgeTone: "warning",
    meta: [
      { label: "Format", value: "MKV 1080p" },
      { label: "Source", value: "Mirror B" },
    ],
    actions: [{ id: "reverify", label: "Retry verify", tone: "primary" }],
  },
];

function InteractiveSurfaceStory() {
  const [query, setQuery] = useState("");
  const [autoSync, setAutoSync] = useState(true);
  const [items, setItems] = useState<PluginSurfaceItem[]>(INITIAL_ITEMS);

  const handler: GraphQLHandler = (op, vars) => {
    if (op.includes("PluginSurfaceQuery")) {
      const q = String(vars.query ?? "")
        .trim()
        .toLowerCase();
      const filter = String(vars.filter ?? "all");
      const filtered = items.filter((item) => {
        const matchesQuery =
          !q ||
          item.title.toLowerCase().includes(q) ||
          (item.subtitle?.toLowerCase().includes(q) ?? false);
        if (!matchesQuery) return false;
        if (filter === "available") return item.badgeLabel === "Available";
        if (filter === "queued") return item.badgeLabel === "Queued";
        return true;
      });
      const response: PluginSurfaceQueryResponse = {
        title: "Public Domain Archive",
        workflowSurfaceID: "archive-queue",
        emptyMessage: "No archive items match your current filter.",
        filters: [
          { id: "all", label: "All items" },
          { id: "available", label: "Available" },
          { id: "queued", label: "Queued" },
        ],
        headerToggles: [
          {
            id: "auto-sync",
            label: "Auto-sync curated releases",
            description: "Check verified archive collections nightly.",
            checked: autoSync,
            actionID: "toggle-auto-sync",
          },
        ],
        headerActions: [
          { id: "refresh-index", label: "Refresh catalog", tone: "primary" },
          {
            id: "add-url",
            label: "Submit identifier",
            promptLabel: "Archive identifier",
            confirmMessage: "Look up an external archive identifier.",
          },
        ],
        items: filtered,
      };
      return { data: { pluginSurfaceQuery: response } };
    }

    if (op.includes("InvokePluginSurfaceAction")) {
      const actionID = String(vars.actionID ?? "");
      if (actionID === "toggle-auto-sync") {
        const checked = Boolean((vars.payload as { checked?: boolean } | undefined)?.checked);
        setAutoSync(checked);
        const resp: PluginSurfaceActionResponse = {
          ok: true,
          message: checked ? "Auto-sync enabled." : "Auto-sync paused.",
          refresh: false,
        };
        return { data: { invokePluginSurfaceAction: resp } };
      }
      if (actionID === "queue") {
        const updated: PluginSurfaceItem = {
          ...INITIAL_ITEMS[0],
          badgeLabel: "Queued",
          badgeTone: "accent",
        };
        setItems((prev) => prev.map((it) => (it.id === updated.id ? updated : it)));
        return {
          data: {
            invokePluginSurfaceAction: {
              ok: true,
              message: "Queued for import.",
              refresh: false,
              item: updated,
            } satisfies PluginSurfaceActionResponse,
          },
        };
      }
      const note = typeof vars.note === "string" && vars.note ? ` (${vars.note})` : "";
      return {
        data: {
          invokePluginSurfaceAction: {
            ok: true,
            message: `Action "${actionID}" completed${note}.`,
            refresh: false,
          } satisfies PluginSurfaceActionResponse,
        },
      };
    }

    return { data: {} };
  };

  return (
    <MockGraphQL handler={handler}>
      <div className="space-y-4">
        <div className="max-w-sm space-y-1.5">
          <Label htmlFor="plugin-surface-search">Search plugin surface</Label>
          <Input
            id="plugin-surface-search"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={SAMPLE_SURFACE.searchPlaceholder}
          />
        </div>
        <PluginSurfaceRenderer surface={SAMPLE_SURFACE} query={query} showWorkflowLink />
      </div>
    </MockGraphQL>
  );
}

export const SearchAndActionSurface: Story = {
  render: () => <InteractiveSurfaceStory />,
};

export const EmptyStateSurface: Story = {
  render: () => (
    <MockGraphQL
      handler={(op) => {
        if (op.includes("PluginSurfaceQuery")) {
          return {
            data: {
              pluginSurfaceQuery: {
                title: "Public Domain Archive",
                emptyMessage: "No matching records were returned by this plugin.",
                filters: [
                  { id: "all", label: "All" },
                  { id: "hd", label: "HD only" },
                ],
                items: [],
              } satisfies PluginSurfaceQueryResponse,
            },
          };
        }
        return { data: {} };
      }}
    >
      <PluginSurfaceRenderer surface={SAMPLE_SURFACE} query="nonexistent-query" />
    </MockGraphQL>
  ),
};

export const ErrorStateSurface: Story = {
  render: () => (
    <MockGraphQL
      handler={() => ({
        errors: [{ message: "plugin surface backend unavailable" }],
      })}
    >
      <PluginSurfaceRenderer
        surface={{
          ...SAMPLE_SURFACE,
          title: "Unreachable Plugin Surface",
          description: "Simulates a GraphQL error while querying a plugin surface.",
        }}
      />
    </MockGraphQL>
  ),
};

const REFERENCE_NOW = new Date("2026-12-15T12:00:00Z");

export const FeedHealthStates: Story = {
  render: () => (
    <div className="max-w-xl space-y-4">
      <div className="rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
        <h3 className="m-0 mb-1 text-sm font-semibold">Healthy (polled recently)</h3>
        <FeedHealth
          health={{ healthStatus: "ok" }}
          lastPolledAt="2026-12-15T11:42:00Z"
          now={REFERENCE_NOW}
        />
      </div>
      <div className="rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
        <h3 className="m-0 mb-1 text-sm font-semibold">Pending first poll</h3>
        <FeedHealth health={{ healthStatus: "ok" }} lastPolledAt={null} now={REFERENCE_NOW} />
      </div>
      <div className="rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
        <h3 className="m-0 mb-1 text-sm font-semibold">Failing (timeout)</h3>
        <FeedHealth
          health={{
            healthStatus: "failing",
            lastErrorClass: "timeout",
            failingSince: "2026-12-14T09:15:00Z",
            nextPollAt: "2026-12-15T12:30:00Z",
          }}
          lastPolledAt="2026-12-14T08:00:00Z"
          now={REFERENCE_NOW}
        />
      </div>
      <div className="rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
        <h3 className="m-0 mb-1 text-sm font-semibold">Warning (prolonged failure)</h3>
        <FeedHealth
          health={{
            healthStatus: "warning",
            lastErrorClass: "unreachable",
            failingSince: "2026-12-06T09:15:00Z",
            nextPollAt: "2026-12-15T18:00:00Z",
          }}
          lastPolledAt="2026-12-06T08:00:00Z"
          now={REFERENCE_NOW}
        />
      </div>
      <div className="rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
        <h3 className="m-0 mb-1 text-sm font-semibold">Retired</h3>
        <FeedHealth
          health={{ healthStatus: "retired" }}
          lastPolledAt="2026-11-01T00:00:00Z"
          now={REFERENCE_NOW}
        />
      </div>
    </div>
  ),
};

const INITIAL_SUBSCRIPTIONS: FeedSubscription[] = [
  {
    id: "sub-orbit",
    libraryID: "lib-podcasts",
    title: "Orbital Telemetry Dispatch",
    downloadPolicy: "latest",
    downloadLatestN: 3,
    healthStatus: "ok",
    lastPolledAt: "2026-12-15T11:30:00Z",
    entryCount: 148,
    downloadedCount: 3,
    catalogBytes: 4_850_000_000,
  },
  {
    id: "sub-field",
    libraryID: "lib-podcasts",
    title: "Field Recordings Weekly",
    downloadPolicy: "new-only",
    downloadLatestN: 3,
    healthStatus: "warning",
    lastErrorClass: "timeout",
    failingSince: "2026-12-05T10:00:00Z",
    nextPollAt: "2026-12-15T15:00:00Z",
    lastPolledAt: "2026-12-05T09:00:00Z",
    entryCount: 64,
    downloadedCount: 12,
    catalogBytes: 1_920_000_000,
  },
];

function FeedSubscriptionsStory() {
  const [subscriptions, setSubscriptions] = useState<FeedSubscription[]>(INITIAL_SUBSCRIPTIONS);
  const [route, setRoute] = useState("queue-end");

  const handler: GraphQLHandler = (op, vars) => {
    if (op.includes("RefreshSubscription")) {
      const id = String(vars.id ?? "");
      return {
        data: {
          refreshSubscription: {
            id,
            title: subscriptions.find((s) => s.id === id)?.title ?? "Feed",
            healthStatus: "ok",
            lastErrorClass: null,
            failingSince: null,
            nextPollAt: null,
          },
        },
      };
    }
    if (op.includes("SetSubscriptionDownloadPolicy")) {
      const id = String(vars.id ?? "");
      const current = subscriptions.find((s) => s.id === id) ?? subscriptions[0];
      return {
        data: {
          setSubscriptionDownloadPolicy: {
            ...current,
            downloadPolicy: String(vars.policy ?? current.downloadPolicy),
          },
        },
      };
    }
    return { data: {} };
  };

  return (
    <MockGraphQL handler={handler}>
      <div className="max-w-3xl space-y-6">
        <FeedRouteSelect
          route={route}
          onChange={async (next) => {
            setRoute(next);
          }}
        />
        <FeedList
          libraryPath="/library/podcasts"
          subscriptions={subscriptions}
          canChangePolicy
          onChange={(updated) =>
            setSubscriptions((prev) => prev.map((sub) => (sub.id === updated.id ? updated : sub)))
          }
        />
      </div>
    </MockGraphQL>
  );
}

export const FeedSubscriptionsList: Story = {
  render: () => <FeedSubscriptionsStory />,
};

function RequestPreview({ placement }: { placement: "workflow" | "search" | "entity-detail" }) {
  const queue = placement === "workflow";
  const [items, setItems] = useState<PluginSurfaceItem[]>([
    {
      id: "a",
      title: "The Meridian Protocol",
      subtitle: "2026 · Film",
      badgeLabel: "Pending",
      badgeTone: "warning",
    },
    {
      id: "b",
      title: "Northern Array",
      subtitle: "Season 2 · Series",
      badgeLabel: "Available",
      badgeTone: "success",
    },
  ]);
  const surface: PluginSurfaceDescriptor = {
    pluginID: "beamfall.requests",
    surfaceID: queue ? "queue" : placement,
    placement,
    title: queue ? "Requests" : placement === "search" ? "Title Requests" : "Request Status",
    searchable: false,
    adminOnly: false,
    healthy: true,
  };
  const handler: GraphQLHandler = (op, vars) => {
    if (op.includes("InvokePluginSurfaceAction")) {
      const title = String(vars.note || "").trim();
      if (queue && !title) throw new Error("Enter a title to make a request.");
      if (queue)
        setItems((prev) => [
          { id: String(prev.length), title, badgeLabel: "Pending", badgeTone: "warning" },
          ...prev,
        ]);
      return {
        data: {
          invokePluginSurfaceAction: {
            ok: true,
            message: "Request queued for review.",
            refresh: queue,
          },
        },
      };
    }
    const response: PluginSurfaceQueryResponse = queue
      ? {
          title: surface.title,
          filters: ["All", "Pending", "Available"].map((label) => ({
            id: label.toLowerCase(),
            label,
          })),
          headerActions: [
            {
              id: "new",
              label: "New Request",
              tone: "primary",
              promptLabel: "Title to request (optional year, e.g. Arrival 2016)",
            },
          ],
          items: items.filter(
            (row) =>
              !vars.filter ||
              vars.filter === "all" ||
              row.badgeLabel?.toLowerCase() === vars.filter,
          ),
        }
      : {
          title: surface.title,
          items:
            placement === "entity-detail"
              ? items.slice(0, 1)
              : [
                  {
                    id: "manual",
                    title: "The Green Horizon",
                    subtitle: "2025 · Film",
                    badgeLabel: "Manual request",
                    actions: [
                      {
                        id: "request",
                        label: "Request",
                        tone: "primary",
                        promptLabel: "Note (optional)",
                      },
                    ],
                  },
                ],
        };
    return { data: { pluginSurfaceQuery: response } };
  };
  return (
    <MockGraphQL handler={handler}>
      <PluginSurfaceRenderer surface={surface} />
    </MockGraphQL>
  );
}
export const RequestQueue: Story = { render: () => <RequestPreview placement="workflow" /> };
export const RequestSearch: Story = { render: () => <RequestPreview placement="search" /> };
export const RequestDetail: Story = { render: () => <RequestPreview placement="entity-detail" /> };
