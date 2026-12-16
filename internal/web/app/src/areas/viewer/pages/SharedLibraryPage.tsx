import { useEffect, useMemo, useRef, useState } from "react";
import { useParams } from "react-router";
import { AppShell } from "@/components/chrome/AppShell";
import { InlineAlert, PageContainer, PageHeader } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  type Catalog,
  type Entry,
  enabled,
  local,
  type Member,
  memberKey,
  peers,
  readPeer,
  resolveBinding,
  useDirectory,
} from "@/lib/circleDirectory";
import { fetchSourceItems } from "@/lib/graphql/viewer";
import { useT } from "@/lib/i18n";
import { ViewerActions } from "../components/ViewerActions";
import { Avatar, avatarKey, CircleCover, Player } from "./CirclesPage";

type Hit = { item: Entry; source: string; mode?: string; libraryTitle: string };
type Page = { items: Hit[]; more: boolean; failed?: boolean };
type Target = { source: string; id: string; title: string; pluginID?: string | null };
const limit = 36;
async function pageFor(m: Target, q: string, offset: number, signal: AbortSignal): Promise<Page> {
  if (m.source === local) {
    const items = await fetchSourceItems(
      {
        kind: "all-items",
        query: q,
        libraryID: m.id,
        entityID: "",
        fieldFilters: null,
        limit: limit + 1,
        offset,
      },
      signal,
    );
    return {
      items: items
        .slice(0, limit)
        .filter((i) => !i.locked && i.libraryID === m.id)
        .map((item) => ({ item, source: local, libraryTitle: m.title })),
      more: items.length > limit,
    };
  }
  const data: Catalog = await readPeer(m.source, m.id, q, offset, signal);
  if (m.id && (!data.libraries[m.id] || data.libraries[m.id].pluginID !== m.pluginID))
    throw Error();
  return {
    items: data.items.flatMap((item) => {
      const l = data.libraries[item.libraryID ?? ""];
      if (!l || (m.id && l.id !== m.id)) return [];
      return [{ item, source: m.source, mode: l.mode, libraryTitle: l.title }];
    }),
    more: data.more,
  };
}
export function grouped(hits: Hit[], sorted = true) {
  const map = new Map<string, Hit[]>();
  for (const hit of hits) {
    const key = hit.item.id.startsWith("media-sha256-")
      ? hit.item.id
      : JSON.stringify([hit.source, hit.item.libraryID, hit.item.id]);
    const row = map.get(key) ?? [];
    if (!row.some((h) => h.source === hit.source && h.item.libraryID === hit.item.libraryID))
      row.push(hit);
    map.set(key, row);
  }
  if (!sorted) return [...map.values()];
  return [...map.values()].sort(([a], [b]) =>
    a.item.title.localeCompare(b.item.title, undefined, { numeric: true }),
  );
}
export function nextPage(previous: Page[], action: "first" | "load" | "retry") {
  if (action === "first") return 0;
  const last = previous.at(-1);
  if (action === "retry") return last?.failed ? previous.length - 1 : null;
  return last?.more ? previous.length : null;
}
function usePages(targets: Target[], term: string) {
  const scope = JSON.stringify([targets, term]);
  const [request, dispatch] = useState<{ scope: string; action: "load" | "retry" }>();
  const [result, setResult] = useState<{ scope: string; pages: Record<string, Page[]> }>({
    scope: "",
    pages: {},
  });
  const pages = result.pages;

  const [pending, setPending] = useState(false);
  useEffect(() => {
    const action = request?.scope === scope ? request.action : "first";
    if (request && request.scope !== scope) {
      dispatch(undefined);
      return;
    }
    if (!targets.length) {
      setPending(false);
      setResult({ scope, pages: {} });
      return;
    }
    const ac = new AbortController();
    setPending(true);
    const timer = setTimeout(async () => {
      const next: Record<string, Page[]> = result.scope === scope ? { ...pages } : {};
      await Promise.all(
        targets.map(async (m) => {
          const key = JSON.stringify([m.source, m.id]);
          const previous = next[key] ?? [];
          const count = nextPage(previous, action);
          if (count === null) return;
          let page: Page;
          try {
            page = await pageFor(m, term, count * limit, ac.signal);
          } catch {
            page = { items: [], more: false, failed: true };
          }
          if (ac.signal.aborted) return;
          next[key] = [...previous.slice(0, count), page];
          setResult({ scope, pages: { ...next } });
        }),
      );
      if (ac.signal.aborted) return;
      setPending(false);
    }, 160);
    return () => {
      ac.abort();
      clearTimeout(timer);
    };
    // The serialized scope includes all source identities and the term. Results
    // arriving independently must not restart other in-flight reads.
  }, [scope, request]);
  // Keep previous hits while the query changes, but immediately drop any
  // source outside the selected or currently shared libraries.
  const groups = targets.map((m) => pages[JSON.stringify([m.source, m.id])] ?? []);
  const hits = groups.flatMap((g) => g.flatMap((p) => p.items));
  const failed = targets.filter((m) => pages[JSON.stringify([m.source, m.id])]?.at(-1)?.failed);
  return {
    hits,
    targets,
    failed,
    // Appending another page does not invalidate the current playback choice.
    stale: result.scope !== scope,
    pending: !!targets.length && (pending || result.scope !== scope),
    more: groups.some((g) => g.at(-1)?.more),
    load: () => dispatch({ scope, action: "load" }),
    retry: () => dispatch({ scope, action: "retry" }),
  };
}
export function usePeerSearch(term: string) {
  const targets =
    enabled && term ? peers.map(({ name }) => ({ source: name, id: "", title: name })) : [];
  return usePages(targets, term);
}
export function SharedResults({
  results,
  compact = false,
  initial,
}: {
  results: ReturnType<typeof usePages>;
  compact?: boolean;
  initial?: string;
}) {
  const t = useT();
  const [playing, setPlaying] = useState<Hit>();
  const [expanded, setExpanded] = useState(false);
  const rows = useMemo(() => grouped(results.hits, !compact), [results.hits, compact]);
  const available =
    playing &&
    results.targets.some(
      (m) => m.source === playing.source && (!m.id || m.id === playing.item.libraryID),
    );
  useEffect(() => {
    if (playing && !available) setPlaying(undefined);
  }, [playing, available]);
  const choice =
    (available ? playing : undefined) ??
    (initial && !results.stale
      ? results.hits.find(
          (h) => JSON.stringify([h.source, h.item.id]) === initial && h.mode !== "browse",
        )
      : undefined);
  const [closed, setClosed] = useState(false);
  const top = useRef<HTMLElement>(null);
  useEffect(() => {
    if (playing && !closed && top.current && top.current.getBoundingClientRect().top < 0)
      top.current.scrollIntoView({ block: "start" });
  }, [playing, closed]);
  return (
    <section ref={top} className="scroll-mt-20 space-y-4">
      {choice && !closed && (
        <Player
          key={choice.source + choice.item.id}
          choice={choice}
          image={localStorage.getItem(avatarKey(choice.source)) ?? undefined}
          close={() => {
            setPlaying(undefined);
            setClosed(true);
          }}
        />
      )}
      {results.failed.map((m) => (
        <InlineAlert key={m.source + m.id} tone="danger">
          {t("circleUnavailable", {
            source: m.source === local ? t("circleDevelopment") : m.source,
          })}{" "}
          <Button variant="ghost" disabled={results.pending} onClick={results.retry}>
            {t("circleRetry")}
          </Button>
        </InlineAlert>
      ))}
      {results.pending && (
        <p role="status" className="text-sm text-muted-foreground">
          {t("circleSearchingLibraries")}
        </p>
      )}
      {!compact && !rows.length && !results.pending && !results.failed.length && (
        <p>{t("circleNoMatchingTitles")}</p>
      )}
      <div
        className={
          compact
            ? "flex gap-4 overflow-x-auto pb-3"
            : "grid grid-cols-[repeat(auto-fill,minmax(min(100%,11rem),1fr))] gap-5"
        }
      >
        {(compact && !expanded ? rows.slice(0, 10) : rows).map((row) => {
          const { source, item, libraryTitle } = row[0];
          return (
            <article
              key={JSON.stringify([source, item.id, item.libraryID])}
              className={compact ? "w-44 shrink-0 space-y-2" : "min-w-0 space-y-2"}
            >
              <div className="relative rounded-lg bg-muted">
                <CircleCover
                  source={source}
                  id={item.id}
                  className={
                    (compact
                      ? "aspect-video"
                      : item.mediaClass === "audio"
                        ? "aspect-square"
                        : "aspect-[2/3]") + " w-full rounded-lg"
                  }
                />
              </div>
              <h3 className="wrap-anywhere font-semibold" title={item.title}>
                {item.title}
              </h3>
              <p className="wrap-anywhere text-sm text-muted-foreground">
                {[item.byline?.join(", "), item.year, libraryTitle].filter(Boolean).join(" · ")}
              </p>
              {row.map((hit) => (
                <Button
                  variant="outline"
                  className="h-auto w-full justify-start whitespace-normal"
                  key={JSON.stringify([hit.source, hit.item.libraryID])}
                  aria-label={t(hit.mode === "browse" ? "circleBrowseFrom" : "circlePlayFrom", {
                    title: hit.item.title,
                    source: hit.source === local ? t("circleDevelopment") : hit.source,
                  })}
                  disabled={results.stale || hit.mode === "browse"}
                  onClick={() => {
                    setPlaying(hit);
                    setClosed(false);
                  }}
                >
                  <Avatar
                    source={hit.source}
                    image={localStorage.getItem(avatarKey(hit.source)) ?? undefined}
                  />
                  <span className="wrap-anywhere">
                    {hit.source === local ? t("circleDevelopment") : hit.source}
                    {hit.mode === "browse" ? " · " + t("circleBrowseOnly") : ""}
                  </span>
                </Button>
              ))}
            </article>
          );
        })}
      </div>
      {compact && !expanded && rows.length > 10 ? (
        <Button variant="outline" onClick={() => setExpanded(true)}>
          {t("circleShowAll", { count: rows.length })}
        </Button>
      ) : (
        results.more && (
          <Button variant="outline" disabled={results.pending} onClick={results.load}>
            {t("circleLoadMore")}
          </Button>
        )
      )}
    </section>
  );
}
export function SharedLibraryPage() {
  const t = useT();
  const params = useParams();
  const { bindings, members, loading, offline, refresh } = useDirectory();
  const group = bindings.find((b) => b.id === params.group);
  const selected = group
    ? resolveBinding(group, members)
    : members.filter(
        (m) => m.source === params.source && m.id === params.library && m.source !== local,
      );
  return (
    <Collection
      key={JSON.stringify(params)}
      members={selected}
      title={group?.name ?? selected[0]?.title ?? t("circleSharedLibrary")}
      missing={(group?.keys.length ?? 1) > selected.length && !loading}
      loading={loading}
      refresh={refresh}
      offline={offline}
    />
  );
}
function Collection({
  members,
  title,
  missing,
  loading,
  refresh,
  offline,
}: {
  members: Member[];
  title: string;
  missing: boolean;
  loading: boolean;
  refresh: () => void;
  offline: string[];
}) {
  const t = useT();
  const [query, setQuery] = useState("");
  const [filter, setActive] = useState("");
  const active = members.some((m) => memberKey(m) === filter) ? filter : "";
  const results = usePages(
    active ? members.filter((m) => memberKey(m) === active) : members,
    query.trim(),
  );
  return (
    <AppShell actions={<ViewerActions />}>
      <PageContainer>
        <PageHeader
          title={title}
          subtitle={members
            .map((m) => (m.source === local ? t("circleDevelopment") : m.source) + " · " + m.title)
            .join("   /   ")}
        />
        {missing && (
          <InlineAlert tone="danger">
            {offline.length
              ? t("circleUnavailable", { source: offline.join(", ") })
              : t("circleUnshared")}
            <Button variant="ghost" onClick={refresh}>
              {t("circleRefresh")}
            </Button>
          </InlineAlert>
        )}
        {loading && !members.length ? (
          <p role="status">{t("circleLoadingLibraries")}</p>
        ) : (
          <>
            <div className="flex flex-wrap items-center gap-2">
              {members.length > 1 && (
                <>
                  <Button variant={!active ? "default" : "outline"} onClick={() => setActive("")}>
                    {t("circleAllServers")}
                  </Button>
                  {members.map((m) => (
                    <Button
                      key={memberKey(m)}
                      variant={active === memberKey(m) ? "default" : "outline"}
                      onClick={() => setActive(memberKey(m))}
                    >
                      {m.source === local ? t("circleDevelopment") : m.source} · {m.title}
                    </Button>
                  ))}
                </>
              )}
              <Input
                type="search"
                aria-label={t("circleSearchLibrary", { title })}
                className="min-w-48 flex-1"
                placeholder={t("circleSearchLibrary", { title })}
                value={query}
                onChange={(e) => setQuery(e.target.value)}
              />
            </div>
            <SharedResults key={JSON.stringify([query, active])} results={results} />
          </>
        )}
      </PageContainer>
    </AppShell>
  );
}
