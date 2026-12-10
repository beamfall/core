import { Loader2, Plus, Rss, Search, X } from "lucide-react";
import { type KeyboardEvent, useRef, useState } from "react";
import { PathPickerField } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { searchFeeds } from "@/lib/graphql";
import type { FeedSearchResult } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { cn } from "@/lib/utils";
import type { StringKey } from "@/strings";

// What a feed Library starts with (CORE-4015): the feeds to follow, pasted or
// found by search, and the server folder episodes download to. Following
// needs that folder (graph followRoot), so it is required; the feeds are not,
// since more can be followed once the library exists.

export interface FeedDraftEntry {
  url: string;
  title: string;
}

export interface FeedDraft {
  feeds: FeedDraftEntry[];
  query: string;
  folder: string;
}

export function emptyFeedDraft(): FeedDraft {
  return { feeds: [], query: "", folder: "" };
}

export type FeedField = "query" | "folder";
export type FeedErrors = Partial<Record<FeedField, StringKey>>;

export function feedFieldID(prefix: string, field: FeedField): string {
  return `${prefix}-${field}`;
}

const SCHEME = /^[a-z][a-z0-9+.-]*:/i;

/**
 * Reads what was typed as a feed address: the address, null when it is a
 * name to search for, or "invalid" for an address that is not http(s).
 */
export function readFeedAddress(input: string): string | null | "invalid" {
  const text = input.trim();
  if (!SCHEME.test(text)) return null;
  try {
    const url = new URL(text);
    if ((url.protocol !== "http:" && url.protocol !== "https:") || !url.hostname) return "invalid";
    if (url.username || url.password) return "invalid";
    return url.toString();
  } catch {
    return "invalid";
  }
}

/** Adds an entry unless its address is already listed. */
export function withFeed(feeds: FeedDraftEntry[], entry: FeedDraftEntry): FeedDraftEntry[] {
  return feeds.some((feed) => feed.url === entry.url) ? feeds : [...feeds, entry];
}

type SearchState =
  | { state: "idle" }
  | { state: "busy"; query: string }
  | { state: "done"; query: string; results: FeedSearchResult[] }
  | { state: "failed" };

export function FeedSourceFields({
  idPrefix,
  draft,
  errors,
  disabled,
  onChange,
}: {
  idPrefix: string;
  draft: FeedDraft;
  errors: FeedErrors;
  disabled: boolean;
  onChange: (next: FeedDraft, changed: FeedField | "feeds") => void;
}) {
  const t = useT();
  const [search, setSearch] = useState<SearchState>({ state: "idle" });
  const searchSeq = useRef(0);
  const queryID = feedFieldID(idPrefix, "query");
  const folderID = feedFieldID(idPrefix, "folder");
  const address = readFeedAddress(draft.query);
  const queryText = draft.query.trim();

  function addEntry(entry: FeedDraftEntry, clearQuery: boolean) {
    onChange(
      { ...draft, feeds: withFeed(draft.feeds, entry), query: clearQuery ? "" : draft.query },
      "feeds",
    );
  }

  async function addOrSearch() {
    if (!queryText) return;
    if (address === "invalid") {
      onChange(draft, "query");
      return;
    }
    if (address) {
      addEntry({ url: address, title: address }, true);
      setSearch({ state: "idle" });
      return;
    }
    const seq = ++searchSeq.current;
    setSearch({ state: "busy", query: queryText });
    try {
      const results = await searchFeeds(queryText);
      if (seq === searchSeq.current) setSearch({ state: "done", query: queryText, results });
    } catch {
      if (seq === searchSeq.current) setSearch({ state: "failed" });
    }
  }

  function onQueryKeyDown(e: KeyboardEvent<HTMLInputElement>) {
    if (e.key !== "Enter") return;
    // Enter adds or searches here; it must not submit the whole form.
    e.preventDefault();
    void addOrSearch();
  }

  const queryHintID = `${queryID}-hint`;
  const queryErrorID = `${queryID}-error`;
  const folderHintID = `${folderID}-hint`;
  const folderErrorID = `${folderID}-error`;
  const resultsID = `${idPrefix}-results`;
  const searching = search.state === "busy";

  return (
    <div className="flex flex-col gap-5">
      <fieldset className="m-0 flex min-w-0 flex-col gap-2 border-0 p-0" disabled={disabled}>
        <legend className="mb-1 p-0 text-sm font-medium">{t("feedSources")}</legend>
        <Label htmlFor={queryID} className="sr-only">
          {t("feedAddressLabel")}
        </Label>
        <div className="flex gap-2">
          <Input
            id={queryID}
            value={draft.query}
            autoComplete="off"
            inputMode="url"
            placeholder={t("feedAddressPlaceholder")}
            aria-describedby={cn(queryHintID, errors.query && queryErrorID)}
            aria-invalid={errors.query ? true : undefined}
            onChange={(e) => onChange({ ...draft, query: e.target.value }, "query")}
            onKeyDown={onQueryKeyDown}
            className="min-w-0 flex-1"
          />
          <Button
            type="button"
            variant="secondary"
            disabled={!queryText || searching}
            onClick={() => void addOrSearch()}
          >
            {searching ? (
              <Loader2 className="console-nav-icon animate-spin" aria-hidden />
            ) : address ? (
              <Plus className="console-nav-icon" aria-hidden />
            ) : (
              <Search className="console-nav-icon" aria-hidden />
            )}
            {address ? t("feedAdd") : t("search")}
          </Button>
        </div>
        <p id={queryHintID} className="m-0 text-xs text-muted-foreground">
          {t("feedSourcesHint")}
        </p>
        {errors.query && (
          <p id={queryErrorID} className="m-0 text-xs text-destructive">
            {t(errors.query)}
          </p>
        )}

        <div aria-live="polite" className="empty:hidden">
          {searching && <p className="m-0 text-xs text-muted-foreground">{t("feedSearching")}</p>}
          {search.state === "failed" && (
            <p className="m-0 text-xs text-muted-foreground">{t("feedSearchFailed")}</p>
          )}
          {search.state === "done" && search.results.length === 0 && (
            <p className="m-0 text-xs text-muted-foreground">
              {t("feedSearchNone", { query: search.query })}
            </p>
          )}
        </div>
        {search.state === "done" && search.results.length > 0 && (
          <section aria-labelledby={resultsID} className="space-y-1">
            <h4 id={resultsID} className="m-0 text-xs font-medium text-muted-foreground">
              {t("feedSearchResults", { query: search.query })}
            </h4>
            <ul className="m-0 max-h-56 list-none space-y-1 overflow-y-auto p-0">
              {search.results.map((result) => {
                const added = draft.feeds.some((feed) => feed.url === result.feedURL);
                return (
                  <li
                    key={result.feedURL}
                    className="flex items-center gap-3 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-2"
                  >
                    <FeedArt url={result.artworkURL} />
                    <span className="min-w-0 flex-1">
                      <span className="block break-words text-sm font-medium">{result.title}</span>
                    </span>
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      disabled={added}
                      aria-label={t("feedAddResult", { title: result.title })}
                      onClick={() => addEntry({ url: result.feedURL, title: result.title }, false)}
                    >
                      <Plus className="console-nav-icon" aria-hidden />
                      {t("feedAdd")}
                    </Button>
                  </li>
                );
              })}
            </ul>
          </section>
        )}

        {draft.feeds.length === 0 ? (
          <p className="m-0 rounded-md border border-dashed border-[var(--border-subtle)] px-3 py-2.5 text-xs text-muted-foreground">
            {t("feedListEmpty")}
          </p>
        ) : (
          <ul className="m-0 list-none space-y-1 p-0">
            {draft.feeds.map((feed) => (
              <li
                key={feed.url}
                className="flex items-center gap-2 rounded-md border border-primary/30 bg-primary/5 px-3 py-1.5"
              >
                <Rss aria-hidden className="size-4 shrink-0 text-primary" />
                <span className="min-w-0 flex-1 break-all text-sm" title={feed.url}>
                  {feed.title}
                </span>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  aria-label={t("feedRemove", { title: feed.title })}
                  title={t("feedRemove", { title: feed.title })}
                  onClick={() =>
                    onChange(
                      { ...draft, feeds: draft.feeds.filter((item) => item.url !== feed.url) },
                      "feeds",
                    )
                  }
                >
                  <X aria-hidden className="size-4" />
                </Button>
              </li>
            ))}
          </ul>
        )}
      </fieldset>

      <div className="space-y-1.5">
        <PathPickerField
          id={folderID}
          label={t("feedDownloadFolder")}
          role="libraryRoot"
          value={draft.folder}
          placeholder="/media/podcasts"
          disabled={disabled}
          describedBy={cn(folderHintID, errors.folder && folderErrorID)}
          invalid={Boolean(errors.folder)}
          onChange={(folder) => onChange({ ...draft, folder }, "folder")}
          inputClassName="min-w-0 flex-1 font-mono"
        />
        <p id={folderHintID} className="m-0 text-xs text-muted-foreground">
          {t("feedDownloadFolderHint")}
        </p>
        {errors.folder && (
          <p id={folderErrorID} className="m-0 text-xs text-destructive">
            {t(errors.folder)}
          </p>
        )}
      </div>
    </div>
  );
}

// Only the server's own artwork paths load: a directory's remote image would
// tell a third party who is browsing (as FeedFollowPanel does).
function FeedArt({ url }: { url?: string | null }) {
  const [broken, setBroken] = useState(false);
  if (!url?.startsWith("/") || broken) {
    return (
      <span className="flex size-10 shrink-0 items-center justify-center rounded bg-[var(--bg-raised)]">
        <Rss aria-hidden className="size-4 text-muted-foreground" />
      </span>
    );
  }
  return (
    <img
      src={url}
      alt=""
      loading="lazy"
      onError={() => setBroken(true)}
      className="size-10 shrink-0 rounded object-cover"
    />
  );
}
