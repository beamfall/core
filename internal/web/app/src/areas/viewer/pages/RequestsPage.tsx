import { BookmarkPlus, Film, Inbox, Search, Tv } from "lucide-react";
import { type FormEvent, useCallback, useEffect, useMemo, useState } from "react";
import { Link, useSearchParams } from "react-router";
import { IconHeading, StatusChip, type StatusTone } from "@/components/beamfall/workbench";
import { AppShell } from "@/components/chrome/AppShell";
import { InlineAlert, PageContainer } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { useT } from "@/lib/i18n";
import {
  createLibraryRequest,
  deleteLibraryRequest,
  fetchLibraryRequests,
  fetchLibraryRequestsStatus,
  type LibraryRequestInfo,
  type LibraryRequestSearchResult,
  type LibraryRequestStatus,
  type LibraryRequestsStatusInfo,
  searchLibraryRequests,
} from "@/lib/libraryRequests";
import { useSession } from "@/lib/session";
import type { StringKey } from "@/strings";
import { ViewerActions } from "../components/ViewerActions";
import { mediaPath } from "../lib/mediaAddress";

type RequestTab = "mine" | "all";

const STATUS_TONE: Record<LibraryRequestStatus, StatusTone> = {
  pending: "iris",
  approved: "cyan",
  processing: "amber",
  available: "green",
  declined: "red",
};

const STATUS_LABEL: Record<LibraryRequestStatus, StringKey> = {
  pending: "requestsStatusPending",
  approved: "requestsStatusApproved",
  processing: "requestsStatusProcessing",
  available: "requestsStatusAvailable",
  declined: "requestsStatusDeclined",
};

function localItemHref(localEntityID?: string, localMediaID?: string): string | undefined {
  if (localEntityID) return `/entity/${encodeURIComponent(localEntityID)}`;
  if (localMediaID) return mediaPath("media", localMediaID);
  return undefined;
}

export function RequestsView() {
  const t = useT();
  const { session } = useSession();
  const [params, setParams] = useSearchParams();
  const initialQuery = params.get("q") ?? "";

  const [status, setStatus] = useState<LibraryRequestsStatusInfo | null>(null);
  const [requests, setRequests] = useState<LibraryRequestInfo[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadFailed, setLoadFailed] = useState(false);

  const [tab, setTab] = useState<RequestTab>("mine");
  const [searchInput, setSearchInput] = useState(initialQuery);
  const [searchResults, setSearchResults] = useState<LibraryRequestSearchResult[] | null>(null);
  const [searching, setSearching] = useState(false);
  const [searchFailed, setSearchFailed] = useState(false);
  const [submittingKey, setSubmittingKey] = useState<string | null>(null);
  const [cancellingId, setCancellingId] = useState<string | null>(null);
  const [actionFailed, setActionFailed] = useState(false);

  const runSearch = useCallback(async (q: string) => {
    const trimmed = q.trim();
    if (!trimmed) {
      setSearchResults(null);
      setSearchFailed(false);
      return;
    }
    setSearching(true);
    setSearchFailed(false);
    try {
      const results = await searchLibraryRequests(trimmed);
      setSearchResults(results);
    } catch {
      setSearchFailed(true);
    } finally {
      setSearching(false);
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    let active = true;
    setLoading(true);
    setLoadFailed(false);
    void (async () => {
      try {
        const nextStatus = await fetchLibraryRequestsStatus(controller.signal);
        if (!active) return;
        setStatus(nextStatus);
        if (!nextStatus.enabled) {
          setRequests([]);
          return;
        }
        const items = await fetchLibraryRequests(controller.signal);
        if (!active) return;
        setRequests(items);
        if (nextStatus.searchSupported && initialQuery.trim() !== "") {
          void runSearch(initialQuery);
        }
      } catch {
        if (!active || controller.signal.aborted) return;
        setLoadFailed(true);
      } finally {
        if (active) setLoading(false);
      }
    })();
    return () => {
      active = false;
      controller.abort();
    };
  }, [initialQuery, runSearch]);

  const myProfileID = session?.profileID ?? "";
  const myRequests = useMemo(
    () => (myProfileID ? requests.filter((r) => r.profileID === myProfileID) : requests),
    [requests, myProfileID],
  );
  const visibleRequests = tab === "mine" ? myRequests : requests;

  function handleSearchSubmit(event: FormEvent) {
    event.preventDefault();
    const trimmed = searchInput.trim();
    const nextParams = new URLSearchParams(params);
    if (trimmed) nextParams.set("q", trimmed);
    else nextParams.delete("q");
    setParams(nextParams, { replace: true });
    void runSearch(trimmed);
  }

  async function handleRequest(item: LibraryRequestSearchResult) {
    const key = `${item.mediaType}:${item.externalID}`;
    setSubmittingKey(key);
    setActionFailed(false);
    try {
      const res = await createLibraryRequest({
        mediaType: item.mediaType,
        externalID: item.externalID,
        tmdbID: item.tmdbID,
        title: item.title,
        year: item.year,
        posterURL: item.posterURL,
        overview: item.overview,
      });
      setRequests((prev) => {
        const without = prev.filter((r) => r.id !== res.request.id);
        return [res.request, ...without];
      });
      setSearchResults((prev) =>
        prev
          ? prev.map((entry) =>
              entry.mediaType === item.mediaType && entry.externalID === item.externalID
                ? {
                    ...entry,
                    requestID: res.request.id,
                    requestStatus: res.request.status,
                  }
                : entry,
            )
          : null,
      );
    } catch {
      setActionFailed(true);
    } finally {
      setSubmittingKey(null);
    }
  }

  async function handleCancel(id: string) {
    setCancellingId(id);
    setActionFailed(false);
    try {
      await deleteLibraryRequest(id);
      setRequests((prev) => prev.filter((r) => r.id !== id));
      setSearchResults((prev) =>
        prev
          ? prev.map((entry) =>
              entry.requestID === id
                ? { ...entry, requestID: undefined, requestStatus: undefined }
                : entry,
            )
          : null,
      );
    } catch {
      setActionFailed(true);
    } finally {
      setCancellingId(null);
    }
  }

  if (loading) {
    return (
      <PageContainer width="medium" className="max-w-4xl gap-4">
        <IconHeading icon={BookmarkPlus} title={t("requestsTitle")} />
        <div className="space-y-3" aria-busy="true">
          <Skeleton className="h-10 w-full rounded-[var(--radius-md)]" />
          <Skeleton className="h-28 w-full rounded-[var(--radius-lg)]" />
          <Skeleton className="h-28 w-full rounded-[var(--radius-lg)]" />
        </div>
      </PageContainer>
    );
  }

  if (loadFailed) {
    return (
      <PageContainer width="medium" className="max-w-4xl gap-4">
        <IconHeading icon={BookmarkPlus} title={t("requestsTitle")} />
        <InlineAlert tone="danger">{t("requestsLoadFailed")}</InlineAlert>
      </PageContainer>
    );
  }

  if (!status?.enabled) {
    return (
      <PageContainer width="medium" className="max-w-4xl gap-4">
        <IconHeading icon={BookmarkPlus} title={t("requestsTitle")} />
        <div className="bf-empty flex flex-col items-center gap-2 text-center">
          <Inbox className="size-8 text-[var(--text-muted)]" aria-hidden />
          <p className="m-0 text-base font-semibold text-[var(--text-primary)]">
            {t("requestsDisabledTitle")}
          </p>
          <p className="m-0 text-sm text-[var(--text-secondary)]">{t("requestsDisabledLead")}</p>
        </div>
      </PageContainer>
    );
  }

  return (
    <PageContainer width="medium" className="max-w-4xl gap-6">
      <div className="space-y-1">
        <IconHeading icon={BookmarkPlus} title={t("requestsTitle")} />
        <p className="m-0 text-sm text-[var(--text-secondary)]">{t("requestsSubtitle")}</p>
      </div>

      {actionFailed && <InlineAlert tone="danger">{t("requestsActionFailed")}</InlineAlert>}

      {status.searchSupported && (
        <section aria-label={t("requestsSearchLabel")} className="space-y-4">
          <form onSubmit={handleSearchSubmit} className="flex flex-wrap gap-2">
            <Input
              type="search"
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
              placeholder={t("requestsSearchPlaceholder")}
              aria-label={t("requestsSearchLabel")}
              className="min-w-52 flex-1"
            />
            <Button type="submit" disabled={searching || searchInput.trim() === ""}>
              <Search className="size-4" aria-hidden />
              {searching ? t("requestsSearching") : t("requestsSearchSubmit")}
            </Button>
          </form>

          {searchFailed && <InlineAlert tone="danger">{t("requestsSearchFailed")}</InlineAlert>}

          {searchResults === null && !searching && (
            <p className="m-0 text-sm text-[var(--text-secondary)]">{t("requestsSearchPrompt")}</p>
          )}

          {searchResults !== null && searchResults.length === 0 && !searching && (
            <div className="bf-empty">
              <p className="m-0 text-sm text-[var(--text-secondary)]">{t("requestsSearchEmpty")}</p>
            </div>
          )}

          {searchResults && searchResults.length > 0 && (
            <ul className="grid grid-cols-1 gap-3 md:grid-cols-2">
              {searchResults.map((item) => {
                const key = `${item.mediaType}:${item.externalID}`;
                const busy = submittingKey === key;
                const openHref = localItemHref(item.localEntityID, item.localMediaID);
                return (
                  <li
                    key={key}
                    className="flex gap-3 rounded-[var(--radius-lg)] border border-[var(--border-hairline)] bg-[var(--surface-raised)] p-3"
                  >
                    <div className="h-28 w-20 flex-none overflow-hidden rounded-[var(--radius-md)] bg-[var(--surface-subtle)]">
                      {item.posterURL ? (
                        <img
                          src={item.posterURL}
                          alt=""
                          className="h-full w-full object-cover"
                          loading="lazy"
                        />
                      ) : (
                        <div className="flex h-full w-full items-center justify-center text-[var(--text-muted)]">
                          {item.mediaType === "tv" ? (
                            <Tv className="size-6" aria-hidden />
                          ) : (
                            <Film className="size-6" aria-hidden />
                          )}
                        </div>
                      )}
                    </div>
                    <div className="flex min-w-0 flex-1 flex-col justify-between gap-2">
                      <div className="space-y-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <h3 className="m-0 truncate text-sm font-semibold text-[var(--text-primary)]">
                            {item.title}
                          </h3>
                          {item.year > 0 && (
                            <span className="text-xs text-[var(--text-secondary)]">
                              {item.year}
                            </span>
                          )}
                          <StatusChip tone="neutral">
                            {t(item.mediaType === "tv" ? "requestsTypeTV" : "requestsTypeMovie")}
                          </StatusChip>
                        </div>
                        {item.overview && (
                          <p className="m-0 line-clamp-2 text-xs text-[var(--text-secondary)]">
                            {item.overview}
                          </p>
                        )}
                      </div>
                      <div className="flex flex-wrap items-center gap-2">
                        {item.inLibrary ? (
                          <>
                            <StatusChip tone="green">{t("requestsBadgeInLibrary")}</StatusChip>
                            {openHref && (
                              <Link
                                to={openHref}
                                className="text-xs font-medium text-[var(--text-primary)] underline underline-offset-2"
                              >
                                {t("requestsActionOpenItem")}
                              </Link>
                            )}
                          </>
                        ) : item.requestStatus ? (
                          <StatusChip tone={STATUS_TONE[item.requestStatus] ?? "neutral"}>
                            {item.requestStatus === "pending"
                              ? t("requestsStatusRequested")
                              : t(STATUS_LABEL[item.requestStatus])}
                          </StatusChip>
                        ) : (
                          <Button
                            size="sm"
                            variant="secondary"
                            disabled={busy}
                            onClick={() => void handleRequest(item)}
                          >
                            {busy ? t("requestsActionRequesting") : t("requestsActionRequest")}
                          </Button>
                        )}
                      </div>
                    </div>
                  </li>
                );
              })}
            </ul>
          )}
        </section>
      )}

      <section aria-label={t("requestsTitle")} className="space-y-3">
        <div
          role="tablist"
          aria-label={t("requestsTitle")}
          className="inline-flex gap-1 rounded-[var(--radius-md)] border border-[var(--border-hairline)] bg-[var(--surface-subtle)] p-1"
        >
          {(
            [
              { id: "mine", label: "requestsTabMine" },
              { id: "all", label: "requestsTabAll" },
            ] as const
          ).map((entry) => {
            const active = tab === entry.id;
            return (
              <button
                key={entry.id}
                type="button"
                role="tab"
                aria-selected={active}
                className={
                  "rounded-[var(--radius-sm)] px-3 py-1.5 text-sm font-medium transition-colors " +
                  (active
                    ? "bg-[var(--surface-raised)] text-[var(--text-primary)] shadow-sm"
                    : "text-[var(--text-secondary)] hover:text-[var(--text-primary)]")
                }
                onClick={() => setTab(entry.id)}
              >
                {t(entry.label)}
              </button>
            );
          })}
        </div>

        {visibleRequests.length === 0 ? (
          <div className="bf-empty">
            <p className="m-0 text-sm text-[var(--text-secondary)]">
              {t(tab === "mine" ? "requestsEmptyMine" : "requestsEmptyAll")}
            </p>
          </div>
        ) : (
          <ul className="space-y-2">
            {visibleRequests.map((req) => {
              const openHref = localItemHref(req.localEntityID, req.localMediaID);
              const canCancel =
                req.status === "pending" && (!myProfileID || req.profileID === myProfileID);
              return (
                <li
                  key={req.id}
                  className="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-lg)] border border-[var(--border-hairline)] bg-[var(--surface-raised)] p-3"
                >
                  <div className="flex min-w-0 items-center gap-3">
                    <div className="h-14 w-10 flex-none overflow-hidden rounded-[var(--radius-sm)] bg-[var(--surface-subtle)]">
                      {req.posterURL ? (
                        <img
                          src={req.posterURL}
                          alt=""
                          className="h-full w-full object-cover"
                          loading="lazy"
                        />
                      ) : (
                        <div className="flex h-full w-full items-center justify-center text-[var(--text-muted)]">
                          {req.mediaType === "tv" ? (
                            <Tv className="size-4" aria-hidden />
                          ) : (
                            <Film className="size-4" aria-hidden />
                          )}
                        </div>
                      )}
                    </div>
                    <div className="min-w-0 space-y-0.5">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="truncate text-sm font-semibold text-[var(--text-primary)]">
                          {req.title}
                        </span>
                        {req.year > 0 && (
                          <span className="text-xs text-[var(--text-secondary)]">{req.year}</span>
                        )}
                        <StatusChip tone="neutral">
                          {t(req.mediaType === "tv" ? "requestsTypeTV" : "requestsTypeMovie")}
                        </StatusChip>
                      </div>
                      {tab === "all" && req.profileName && (
                        <p className="m-0 text-xs text-[var(--text-secondary)]">
                          {t("requestsRequestedBy", { name: req.profileName })}
                        </p>
                      )}
                      {req.note && (
                        <p className="m-0 text-xs text-[var(--text-secondary)]">{req.note}</p>
                      )}
                    </div>
                  </div>
                  <div className="flex flex-wrap items-center gap-2">
                    {req.inLibrary && (
                      <StatusChip tone="green">{t("requestsBadgeInLibrary")}</StatusChip>
                    )}
                    <StatusChip tone={STATUS_TONE[req.status] ?? "neutral"}>
                      {t(STATUS_LABEL[req.status])}
                    </StatusChip>
                    {openHref && req.inLibrary && (
                      <Link
                        to={openHref}
                        className="text-xs font-medium text-[var(--text-primary)] underline underline-offset-2"
                      >
                        {t("requestsActionOpenItem")}
                      </Link>
                    )}
                    {canCancel && (
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={cancellingId === req.id}
                        onClick={() => void handleCancel(req.id)}
                      >
                        {t("requestsActionCancel")}
                      </Button>
                    )}
                  </div>
                </li>
              );
            })}
          </ul>
        )}
      </section>
    </PageContainer>
  );
}

export function RequestsPage() {
  return (
    <AppShell actions={<ViewerActions />}>
      <RequestsView />
    </AppShell>
  );
}
