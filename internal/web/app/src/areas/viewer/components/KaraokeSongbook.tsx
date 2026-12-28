import { Play, Plus, Search, X } from "lucide-react";
import {
  type FormEvent,
  Fragment,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { useNavigate } from "react-router";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { local, memberKey } from "@/lib/circleDirectory";
import { displayString } from "@/lib/display";
import { type PartySession, partyAdd } from "@/lib/graphql";
import type { SourceItem } from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import type { StringKey } from "@/strings";
import { useHideChanges } from "../actions";
import { karaokeInitial } from "../lib/karaoke";
import {
  DEFAULT_BROWSE_STATE,
  fetchLibraryItems,
  LIBRARY_BROWSE_PAGE,
  type LibraryBrowseState,
  type LibraryItemsField,
  limitBrowseQuery,
} from "../lib/libraryBrowse";
import { mediaPath } from "../lib/mediaAddress";
import {
  resumeAt,
  type SongCatalog,
  type SongLetter,
  type SongPage,
  type SongStep,
  songsRemoved,
  SONG_WINDOW_PAGES as WINDOW_PAGES,
} from "../lib/mergedSongbook";
import { formatClockTime } from "../lib/transport";
import type { RunPartyOp } from "../party/usePartyHost";
import { LibraryLetterRail } from "./LibraryLetterRail";
import { groupSharedRecordings, SharedSongVersions } from "./SharedSongVersions";

// The karaoke Library's Songbook (CORE-3362): one search across artist and
// title, four orders, songs under letter and artist headings with the A to Z
// rail, and Play or Add for a singer on every song. The server sorts, filters
// and indexes the letters; this view only pages through the result.

type SongSort = "artist" | "title" | "plays" | "added";

const SORTS: { value: SongSort; label: StringKey }[] = [
  { value: "artist", label: "karaokeSortArtist" },
  { value: "title", label: "karaokeSortTitle" },
  { value: "plays", label: "karaokeSortPlays" },
  { value: "added", label: "karaokeSortAdded" },
];

/** The plugin's Sortable text field that holds a song's artist. */
const ARTIST_FIELD = "artist";
const SEARCH_DEBOUNCE_MS = 200;

/**
 * The filter chips (CORE-3369): the plugin's Filterable text fields and the
 * values that get a chip, in chip order. A value the Library lacks gets none.
 */
const FILTERS: { field: string; value: string; label: StringKey }[] = [
  { field: "singers", value: "duet", label: "karaokeFilterDuet" },
  { field: "vocals", value: "guide", label: "karaokeFilterGuide" },
  { field: "class", value: "cdg", label: "karaokeFormatCdg" },
  { field: "class", value: "lrc", label: "karaokeFormatLrc" },
  { field: "class", value: "video", label: "karaokeFormatVideo" },
  { field: "class", value: "ultrastar", label: "karaokeFormatUltrastar" },
];
const FACET_FIELDS = [...new Set(FILTERS.map((filter) => filter.field))];

function facetCount(fields: LibraryItemsField[], field: string, value: string): number {
  const facet = fields.find((entry) => entry.field === field);
  const index = facet ? facet.values.indexOf(value) : -1;
  return index < 0 ? 0 : (facet?.counts[index] ?? 0);
}
const RECENT_SINGERS = 6;

function browseState(sort: SongSort, query: string): LibraryBrowseState {
  if (sort === "plays" || sort === "added") {
    return { ...DEFAULT_BROWSE_STATE, query, sort, direction: "desc" };
  }
  return { ...DEFAULT_BROWSE_STATE, query, sort: "title", direction: "asc" };
}

type LoadedPage = { start: number; page: SongPage };
interface SongWindow {
  pages: LoadedPage[];
  estimated: boolean;
  /** The page read last. */
  latest: SongPage;

  /** Offset of the first loaded song in the whole result. */
  start: number;
  items: SourceItem[];
  total: number;
  letters: SongLetter[];
}

/** A jump under way. `letters` is the picked letter and those after it, until checked. */
type Jump = { offset: number; focusItem: boolean; letters?: string[] };

// The library can shrink or grow after the rail read its offsets. The picked
// letter may have moved, or gone: then the next one left, else the last, stands in.
function findLetter(letters: SongLetter[], wanted: string[]) {
  for (const letter of wanted) {
    const entry = letters.find((e) => e.letter === letter);
    if (entry) return entry;
  }
  return letters.at(-1);
}

// The app header's height: a row tucked under it is not "showing".
const STICKY_TOP = 72;
function firstVisibleSong(rows: ArrayLike<HTMLElement>) {
  let low = 0;
  let high = rows.length;
  while (low < high) {
    const mid = (low + high) >> 1;
    if (rows[mid].getBoundingClientRect().bottom > STICKY_TOP) high = mid;
    else low = mid + 1;
  }
  return rows[low];
}

export function KaraokeSongbook({
  catalog,
  libraryID,
  session,
  run,
}: {
  catalog?: SongCatalog;
  libraryID: string;
  /** The live party, null when none, undefined while it loads. */
  session: PartySession | null | undefined;
  run: RunPartyOp;
}) {
  const t = useT();
  const displayLocale = useDisplayLocale();
  const navigate = useNavigate();
  const searchRef = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLOListElement>(null);
  const sentinelRef = useRef<HTMLDivElement>(null);
  const searchID = useId();
  const [text, setText] = useState("");
  const [query, setQuery] = useState("");
  const [selectedSort, setSort] = useState<SongSort>("artist");
  const supportsPlaySort = catalog?.supportsPlaySort ?? true;
  const supported = (value: SongSort) =>
    value === "plays"
      ? supportsPlaySort
      : value === "added"
        ? catalog?.supportsAddedSort !== false
        : true;
  const sort = supported(selectedSort) ? selectedSort : "artist";
  const [choosing, choose] = useState<string>();
  const [result, setResult] = useState<SongWindow | null>(null);
  const [failed, setFailed] = useState(false);
  const [busy, setBusy] = useState(false);
  const [adding, setAdding] = useState<string | null>(null);
  const [retry, setRetry] = useState(0);
  // One value per field; choosing a field's other value replaces it.
  const [filters, setFilters] = useState<Record<string, string>>({});
  const filtered = Object.keys(filters).length > 0;
  // Counted before the field filters and kept across their reloads, so the
  // chips hold still (and keep the focus) while the list changes under them.
  const [fields, setFields] = useState<LibraryItemsField[]>([]);
  // The Library's song count, read with no search or filter. Facets count the
  // whole Library, so a chip whose count equals it filters nothing and is left
  // out; a search's total is not comparable.
  const [librarySongs, setLibrarySongs] = useState<{ libraryID: string; total: number } | null>(
    null,
  );
  const loadRef = useRef<AbortController | null>(null);
  const jumpRef = useRef<Jump | null>(null);

  const artistOf = (item: SourceItem) =>
    item.subtitle ? displayString(item.subtitle, displayLocale) : "";

  // The search follows typing after a short pause.
  useEffect(() => {
    const timer = window.setTimeout(
      () => setQuery(limitBrowseQuery(text.trim())),
      SEARCH_DEBOUNCE_MS,
    );
    return () => window.clearTimeout(timer);
  }, [text]);

  // "/" puts the cursor in the search, as in most song catalogs.
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== "/" || event.metaKey || event.ctrlKey || event.altKey) return;
      const target = event.target as HTMLElement | null;
      if (target?.closest("input, textarea, select, [contenteditable='true']")) return;
      event.preventDefault();
      searchRef.current?.focus();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  const anchor = useRef<{ element: HTMLElement; top: number; reset: boolean } | null>(null);
  useLayoutEffect(() => {
    const saved = anchor.current;
    anchor.current = null;
    if (!saved?.element.isConnected) {
      // A reload can leave out the song that was showing: start from its first one.
      if (saved?.reset)
        listRef.current?.querySelector("li[data-offset]")?.scrollIntoView({ block: "start" });
      return;
    }
    const delta = saved.element.getBoundingClientRect().top - saved.top;
    if (!delta) return;
    let parent = saved.element.parentElement;
    while (parent && parent !== document.body) {
      if (
        /auto|scroll/.test(getComputedStyle(parent).overflowY) &&
        parent.scrollHeight > parent.clientHeight
      ) {
        parent.scrollTop += delta;
        return;
      }
      parent = parent.parentElement;
    }
    window.scrollBy(0, delta);
  }, [result]);
  function load(offset: number, mode: "replace" | "append" | "prepend", recovering = false) {
    loadRef.current?.abort();
    const controller = new AbortController();
    loadRef.current = controller;
    if (mode !== "replace") jumpRef.current = null;
    setBusy(true);
    const limit = LIBRARY_BROWSE_PAGE;
    const start = mode === "prepend" ? Math.max(0, offset - limit) : offset;
    const edge =
      mode === "prepend"
        ? result?.pages[0].page.cursor?.before
        : mode === "append"
          ? result?.pages.at(-1)?.page.cursor?.after
          : undefined;
    const step: SongStep | undefined = edge
      ? { at: edge, back: mode === "prepend", from: result?.latest }
      : undefined;
    const read: SongCatalog["read"] = catalog?.read ?? fetchLibraryItems;
    read(
      {
        libraryID,
        state: browseState(sort, query),
        fieldSort: sort === "artist" ? ARTIST_FIELD : undefined,
        fieldFilters: filters,
        facetFields: mode === "replace" ? FACET_FIELDS : undefined,
        limit: mode === "prepend" ? offset - start : limit,
        offset: start,
      },
      controller.signal,
      step,
    )
      .then((page) => {
        if (controller.signal.aborted) return;
        const jump = jumpRef.current;
        if (mode === "replace" && jump?.letters) {
          const entry = findLetter(page.letters, jump.letters);
          const now = entry?.offset ?? 0;
          // Combined libraries can shift against each other and leave the sum as it was.
          const before = page.cursor?.before;
          const moved = !!before && !!entry?.at?.some((n, i) => n !== before[i]);
          // Check once, so a library that keeps changing cannot hold up the jump.
          jumpRef.current = { offset: now, focusItem: jump.focusItem };
          if (now !== offset || moved) {
            load(now, "replace");
            return;
          }
        }
        // Songs were removed, so the loaded ones may no longer meet this page.
        const removed = result && !catalog && mode !== "replace" ? songsRemoved(result, page) : 0;
        if (removed) {
          load(resumeAt(offset, removed), "replace", true);
          return;
        }
        const reset = recovering || !!page.reset;
        setFailed(false);
        if (mode === "replace") {
          setFields(page.facets.fields ?? []);
          if (!filtered && !query) setLibrarySongs({ libraryID, total: page.total });
        }
        if (
          result &&
          (reset ||
            mode === "prepend" ||
            (mode === "append" && result.pages.length === WINDOW_PAGES))
        ) {
          const rows = listRef.current?.querySelectorAll<HTMLElement>("li[data-offset]");
          const element = rows && firstVisibleSong(rows);
          if (element)
            anchor.current = { element, top: element.getBoundingClientRect().top, reset };
        }
        const loaded = { page, start: page.cursor?.before.reduce((n, v) => n + v, 0) ?? start };
        const pages =
          !result || mode === "replace" || reset
            ? [loaded]
            : mode === "append"
              ? [...result.pages, loaded].slice(-WINDOW_PAGES)
              : [loaded, ...result.pages].slice(0, WINDOW_PAGES);
        setResult({
          pages,
          start: pages[0].start,
          items: pages.flatMap((p) => p.page.items),
          letters: page.letters,
          total: page.total,
          estimated: !!page.cursor?.estimated,
          latest: page,
        });
      })
      .catch(() => {
        if (controller.signal.aborted) return;
        jumpRef.current = null;
        setFailed(true);
      })
      .finally(() => {
        if (loadRef.current === controller) setBusy(false);
      });
  }

  // A combined catalog is replaced when hides change, which starts it over already.
  const hideChanges = useHideChanges();
  const hides = catalog ? 0 : hideChanges;
  // A new search or order starts the result over from the top, as does a changed hide.
  useEffect(() => {
    jumpRef.current = null;
    setResult(null);
    setAdding(null);
    load(0, "replace");
    return () => loadRef.current?.abort();
  }, [catalog, libraryID, query, sort, filters, retry, hides]);

  const tail = result?.pages.at(-1);
  const end = tail
    ? (tail.page.cursor?.after.reduce((n, v) => n + v, 0) ?? tail.start + tail.page.items.length)
    : 0;
  const more =
    result !== null &&
    (tail?.page.cursor?.more ?? (end < result.total && !!tail?.page.items.length));

  // The next page loads as the end of the list comes into view.
  useEffect(() => {
    const sentinel = sentinelRef.current;
    if (
      !tail?.page.items.length ||
      !sentinel ||
      !more ||
      busy ||
      failed ||
      typeof IntersectionObserver === "undefined"
    )
      return;
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) load(end, "append");
      },
      { rootMargin: "600px 0px" },
    );
    observer.observe(sentinel);
    return () => observer.disconnect();
  }, [more, busy, failed, end]);

  // Scrubbing keeps focus on the rail. Keyboard selection moves it to the song.
  useLayoutEffect(() => {
    const jump = jumpRef.current;
    if (!jump || !result || result.start !== jump.offset) return;
    jumpRef.current = null;
    const row = listRef.current?.querySelector<HTMLElement>("li[data-offset]");
    row?.scrollIntoView({ block: "start" });
    if (jump.focusItem) row?.querySelector<HTMLElement>("button")?.focus({ preventScroll: true });
  }, [result]);

  // The rail highlights the letter of the first song showing below the sticky
  // header, so it follows the scroll rather than the loaded window's start.
  // Rows are in scroll order, so a binary search measures a handful of them
  // rather than every row in the window.
  const [topOffset, setTopOffset] = useState<number | null>(null);
  const showRail = (sort === "artist" || sort === "title") && (result?.letters.length ?? 0) > 0;
  useEffect(() => {
    if (!result || !showRail) return;
    let frame = 0;
    const rows = listRef.current?.querySelectorAll<HTMLElement>("li[data-offset]") ?? [];
    const measure = () => {
      frame = 0;
      const row = firstVisibleSong(rows);
      setTopOffset(row ? Number(row.dataset.offset) : null);
    };
    const schedule = () => {
      if (!frame) frame = requestAnimationFrame(measure);
    };
    measure();
    window.addEventListener("scroll", schedule, { capture: true, passive: true });
    window.addEventListener("resize", schedule, { passive: true });
    return () => {
      window.removeEventListener("scroll", schedule, { capture: true });
      window.removeEventListener("resize", schedule);
      if (frame) cancelAnimationFrame(frame);
    };
  }, [result, showRail]);

  function jump(offset: number, focusItem: boolean) {
    if (!result) return;
    // Offsets from the newest page fit the rows on screen only if the library
    // held still while they loaded.
    const index = JSON.stringify([result.total, result.letters]);
    const steady = result.pages.every(
      ({ page }) => JSON.stringify([page.total, page.letters]) === index,
    );
    if (!catalog && steady && offset >= result.start && offset < end) {
      if (jumpRef.current) {
        // This pick replaces the jump still loading.
        jumpRef.current = null;
        loadRef.current?.abort();
        loadRef.current = null;
        setBusy(false);
      }
      const row = listRef.current?.querySelector<HTMLElement>(`[data-offset="${offset}"]`);
      row?.scrollIntoView({ block: "start" });
      if (focusItem) row?.querySelector<HTMLElement>("button")?.focus({ preventScroll: true });
      return;
    }
    // The current window stays up until the jump lands, so the letter rail
    // keeps its focus.
    const letters = result.letters.filter((e) => e.offset >= offset).map((e) => e.letter);
    jumpRef.current = { offset, focusItem, letters };
    load(offset, "replace");
  }

  // Only the artist order groups: its letters come from the same artist field
  // the server indexes, while a title's index letter follows its sort title,
  // which the wire does not carry.
  const grouped = sort === "artist";
  const headingOf = (item: SourceItem) => (sort === "artist" ? artistOf(item) : item.title);
  // The artist order reads the letter off the song itself, so songs with no
  // artist (sorted last, outside the index) mark nothing. A title's index
  // letter follows its sort title, so that order looks it up in the index, as
  // does an artist initial the index spells differently.
  const topItem = result?.items[(topOffset ?? result.start) - result.start];
  const indexLetter =
    (topItem && catalog?.letter?.(topItem)) ??
    (result
      ? (result.letters.findLast((entry) => entry.offset <= (topOffset ?? result.start))?.letter ??
        null)
      : null);
  const artistLetter = topItem && artistOf(topItem) ? karaokeInitial(artistOf(topItem)) : null;
  const currentLetter = !grouped
    ? indexLetter
    : !artistLetter
      ? null
      : result?.letters.some((entry) => entry.letter === artistLetter)
        ? artistLetter
        : indexLetter;
  const partyHere = session ? session.libraryIDs.includes(libraryID) : false;

  const onSearchSubmit = (event: FormEvent) => {
    event.preventDefault();
    setQuery(limitBrowseQuery(text.trim()));
  };

  const sharedRecordings = catalog
    ? groupSharedRecordings(result?.items ?? [], artistOf)
    : undefined;
  return (
    <section className="bf-songbook" aria-labelledby={`${searchID}-title`}>
      <h2 id={`${searchID}-title`} className="sr-only">
        {t("karaokeSongbookPivot")}
      </h2>
      <form role="search" className="bf-songbook-search" onSubmit={onSearchSubmit}>
        <Search className="bf-songbook-search-icon" aria-hidden />
        <label htmlFor={`${searchID}-q`} className="sr-only">
          {t("karaokeSearchLabel")}
        </label>
        <Input
          ref={searchRef}
          id={`${searchID}-q`}
          type="search"
          value={text}
          autoComplete="off"
          placeholder={t("karaokeSearchPlaceholder")}
          onChange={(event) => setText(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === "Escape" && text) {
              event.preventDefault();
              setText("");
            }
          }}
        />
        {text ? (
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="bf-songbook-search-clear"
            aria-label={t("libraryBrowseSearchClear")}
            onClick={() => {
              setText("");
              searchRef.current?.focus();
            }}
          >
            <X aria-hidden />
          </Button>
        ) : (
          <kbd className="bf-songbook-kbd" aria-hidden>
            /
          </kbd>
        )}
      </form>
      <div className="bf-songbook-bar">
        <p className="bf-songbook-count" aria-live="polite">
          {result?.estimated && "≥ "}
          {result
            ? query || filtered
              ? t("karaokeMatchCount", { count: result.total })
              : t("karaokeSongCount", { count: result.total })
            : ""}
        </p>
        <fieldset className="bf-songbook-sorts">
          <legend className="sr-only">{t("karaokeSortLabel")}</legend>
          {SORTS.filter((option) => supported(option.value)).map((option) => (
            <button
              key={option.value}
              type="button"
              className="bf-songbook-sort"
              aria-pressed={sort === option.value}
              onClick={() => setSort(option.value)}
            >
              {t(option.label)}
            </button>
          ))}
        </fieldset>
      </div>
      {fields.length > 0 && (
        <FilterChips
          fields={fields}
          filters={filters}
          everySong={librarySongs?.libraryID === libraryID ? librarySongs.total : undefined}
          onToggle={(field, value) =>
            setFilters((current) => {
              const next = { ...current };
              if (next[field] === value) delete next[field];
              else next[field] = value;
              return next;
            })
          }
        />
      )}
      {session !== undefined && !partyHere && (
        <p className="bf-songbook-hint">{session ? t("karaokeOtherParty") : t("karaokeNoParty")}</p>
      )}

      {failed && !result ? (
        <div role="alert" className="bf-songbook-empty">
          <p>{t("karaokeLoadError")}</p>
          <Button variant="outline" size="sm" onClick={() => setRetry((n) => n + 1)}>
            {t("tryAgain")}
          </Button>
        </div>
      ) : !result ? (
        <div aria-busy="true" className="flex flex-col gap-2">
          <span className="sr-only">{t("loading")}</span>
          {Array.from({ length: 8 }, (_, i) => (
            <Skeleton key={i} className="h-12 w-full" />
          ))}
        </div>
      ) : result.total === 0 ? (
        <div className="bf-songbook-empty">
          <p>
            {query
              ? t("karaokeNoMatch", { query })
              : filtered
                ? t("karaokeFilterNoMatch")
                : t("karaokeLibraryEmpty")}
          </p>
          {filtered && (
            <Button variant="outline" size="sm" onClick={() => setFilters({})}>
              {t("karaokeFilterClear")}
            </Button>
          )}
        </div>
      ) : (
        <div className="bf-songbook-body">
          <div className="min-w-0 flex-1">
            {result.start > 0 && (
              <Button
                variant="ghost"
                size="sm"
                className="bf-songbook-more"
                disabled={busy}
                onClick={() => load(result.start, "prepend")}
              >
                {t("karaokeShowEarlier")}
              </Button>
            )}
            <ol ref={listRef} className="bf-songbook-list">
              {result.items.map((item, index) => {
                const recordings = sharedRecordings?.get(item);
                const offset = result.start + index;
                const previous = index > 0 ? result.items[index - 1] : undefined;
                const copy = catalog?.copy(item);
                const choices = catalog?.choices?.(item);
                const hostID = copy
                  ? copy.member.source === local
                    ? copy.member.id
                    : undefined
                  : catalog
                    ? undefined
                    : libraryID;
                const canAdd = !!hostID && !!session?.libraryIDs.includes(hostID) && !item.locked;
                const rowKey = copy
                  ? JSON.stringify([copy.member.source, copy.member.id, item.id])
                  : item.id;
                const heading = headingOf(item);
                const letter = karaokeInitial(heading);
                const newLetter =
                  grouped && (!previous || karaokeInitial(headingOf(previous)) !== letter);
                const newArtist =
                  sort === "artist" &&
                  (!previous ||
                    artistOf(previous).toLocaleLowerCase() !== heading.toLocaleLowerCase());
                return (
                  <Fragment key={rowKey}>
                    {newLetter && (
                      <li className="bf-songbook-letter" aria-hidden>
                        {letter}
                      </li>
                    )}
                    {newArtist && heading && (
                      <li className="bf-songbook-artist">
                        <h3>{heading}</h3>
                      </li>
                    )}
                    <SongRow
                      item={item}
                      offset={offset}
                      artist={sort === "artist" ? "" : artistOf(item)}
                      versions={
                        catalog &&
                        recordings && (
                          <SharedSongVersions catalog={catalog} recordings={recordings} />
                        )
                      }
                      canAdd={canAdd}
                      canPlay={
                        choices
                          ? choices.length > 0
                          : !catalog ||
                            (!!copy &&
                              (copy.member.source === local ||
                                copy.member.mode === "direct" ||
                                copy.member.mode === "fallback"))
                      }
                      adding={adding === rowKey}
                      onPlay={() => {
                        if (!catalog) return navigate(mediaPath("watch", item.id));
                        if (choices && choices.length > 1)
                          return choose((old) => (old === rowKey ? undefined : rowKey));
                        catalog.play(choices?.[0]?.item ?? item);
                      }}
                      onToggleAdd={() => setAdding((id) => (id === rowKey ? null : rowKey))}
                    >
                      {catalog && choosing === rowKey && choices && choices.length > 1 && (
                        <div className="flex flex-wrap gap-2">
                          {choices.map(({ member, item: choice }) => {
                            const source =
                              (member.source === local ? t("circleDevelopment") : member.source) +
                              " · " +
                              member.title;
                            return (
                              <Button
                                key={memberKey(member)}
                                variant="outline"
                                size="sm"
                                aria-label={t("circlePlayFrom", { title: item.title, source })}
                                onClick={() => {
                                  choose(undefined);
                                  catalog.play(choice);
                                }}
                              >
                                {source}
                              </Button>
                            );
                          })}
                        </div>
                      )}
                      {canAdd && adding === rowKey && session && (
                        <SingerPicker
                          session={session}
                          onCancel={() => setAdding(null)}
                          onAdd={async (who) => {
                            const ok = await run(
                              () => partyAdd({ mediaID: item.id, ...who }),
                              t("partyHostAdded", { title: item.title }),
                            );
                            if (ok) setAdding((id) => (id === rowKey ? null : id));
                          }}
                        />
                      )}
                    </SongRow>
                  </Fragment>
                );
              })}
            </ol>
            {more && (
              <div ref={sentinelRef} className="bf-songbook-more">
                <Button
                  variant="ghost"
                  size="sm"
                  disabled={busy}
                  onClick={() => load(end, "append")}
                >
                  {t("karaokeLoadMore")}
                </Button>
              </div>
            )}
            {failed && (
              <p role="alert" className="bf-songbook-hint">
                {t("karaokeLoadError")}
              </p>
            )}
          </div>
          {showRail && (
            <LibraryLetterRail letters={result.letters} current={currentLetter} onJump={jump} />
          )}
        </div>
      )}
    </section>
  );
}

function SongRow({
  item,
  offset,
  artist,
  versions,
  canAdd,
  canPlay,
  adding,
  onPlay,
  onToggleAdd,
  children,
}: {
  item: SourceItem;
  offset: number;
  /** Shown under the title when no artist heading names it. */
  artist: string;
  versions?: React.ReactNode;
  canAdd: boolean;
  canPlay: boolean;
  adding: boolean;
  onPlay: () => void;
  onToggleAdd: () => void;
  children?: React.ReactNode;
}) {
  const t = useT();
  const seconds = item.durationSeconds ?? 0;
  return (
    <li className="bf-song" data-offset={offset} data-adding={adding || undefined}>
      <div className="bf-song-row">
        <div className="bf-song-text">
          <span className="bf-song-title">{item.title}</span>
          {artist && <span className="bf-song-artist">{artist}</span>}
        </div>
        {seconds > 0 && <span className="bf-song-time">{formatClockTime(seconds)}</span>}
        <div className="bf-song-actions">
          {versions}
          <Button
            variant="ghost"
            size="sm"
            disabled={item.locked || !canPlay}
            aria-label={t("karaokePlaySong", { title: item.title })}
            onClick={onPlay}
          >
            <Play aria-hidden />
            <span className="bf-song-action-text">{t("partyHostPlay")}</span>
          </Button>
          {canAdd && (
            <Button
              variant={adding ? "secondary" : "outline"}
              size="sm"
              aria-expanded={adding}
              aria-label={t("karaokeAddSong", { title: item.title })}
              onClick={onToggleAdd}
            >
              <Plus aria-hidden />
              <span className="bf-song-action-text">{t("partyHostAdd")}</span>
            </Button>
          )}
        </div>
      </div>
      {children}
    </li>
  );
}

/**
 * Who sings a song: one of the most recent singers in a tap, or a new name.
 * Recent first, so the singer the host just heard is at hand.
 */
function SingerPicker({
  session,
  onAdd,
  onCancel,
}: {
  session: PartySession;
  onAdd: (who: { participantID?: string; participantName?: string }) => Promise<void>;
  onCancel: () => void;
}) {
  const t = useT();
  const id = useId();
  const inputRef = useRef<HTMLInputElement>(null);
  const [name, setName] = useState("");
  const [sending, setSending] = useState(false);
  const recent = [...session.participants]
    .sort((a, b) => b.lastTurnAt.localeCompare(a.lastTurnAt))
    .slice(0, RECENT_SINGERS);

  useEffect(() => {
    if (recent.length === 0) inputRef.current?.focus();
    // Only on open.
  }, []);

  const send = async (who: { participantID?: string; participantName?: string }) => {
    setSending(true);
    try {
      await onAdd(who);
    } finally {
      setSending(false);
    }
  };

  return (
    <div className="bf-singer-picker">
      {recent.length > 0 && (
        <div className="flex flex-col gap-2">
          <p id={`${id}-recent`} className="bf-party-label">
            {t("karaokeRecentSingers")}
          </p>
          <ul className="bf-singer-chips" aria-labelledby={`${id}-recent`}>
            {recent.map((person) => (
              <li key={person.id}>
                <button
                  type="button"
                  className="bf-singer-chip"
                  disabled={sending}
                  onClick={() => void send({ participantID: person.id })}
                >
                  {person.name}
                  {person.waiting > 0 && (
                    <span className="bf-singer-waiting">
                      {t("karaokeSingerWaiting", { count: person.waiting })}
                    </span>
                  )}
                </button>
              </li>
            ))}
          </ul>
        </div>
      )}
      <form
        className="bf-singer-new"
        onSubmit={(event) => {
          event.preventDefault();
          if (name.trim()) void send({ participantName: name.trim() });
        }}
      >
        <label htmlFor={`${id}-name`} className="sr-only">
          {t("partyHostSingerName")}
        </label>
        <Input
          ref={inputRef}
          id={`${id}-name`}
          value={name}
          maxLength={40}
          autoComplete="off"
          placeholder={t("partyHostNewSinger")}
          onChange={(event) => setName(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === "Escape") {
              event.preventDefault();
              onCancel();
            }
          }}
        />
        <Button type="submit" size="sm" disabled={sending || !name.trim()}>
          {t("partyHostAddConfirm")}
        </Button>
        <Button type="button" variant="ghost" size="sm" onClick={onCancel}>
          {t("partyHostCancel")}
        </Button>
      </form>
    </div>
  );
}

function FilterChips({
  fields,
  filters,
  everySong,
  onToggle,
}: {
  fields: LibraryItemsField[];
  filters: Record<string, string>;
  /** The Library's song count, when known. */
  everySong?: number;
  onToggle: (field: string, value: string) => void;
}) {
  const t = useT();
  const chips = FILTERS.map((filter) => ({
    ...filter,
    count: facetCount(fields, filter.field, filter.value),
    pressed: filters[filter.field] === filter.value,
  })).filter((chip) => chip.pressed || (chip.count > 0 && chip.count !== everySong));
  if (chips.length === 0) return null;
  return (
    <fieldset className="bf-songbook-filters">
      <legend className="sr-only">{t("karaokeFilterLabel")}</legend>
      {chips.map((chip) => (
        <button
          key={`${chip.field}:${chip.value}`}
          type="button"
          className="bf-songbook-filter"
          aria-pressed={chip.pressed}
          aria-label={t("karaokeFilterChip", { label: t(chip.label), count: chip.count })}
          onClick={() => onToggle(chip.field, chip.value)}
        >
          {t(chip.label)}
          <span className="bf-songbook-filter-count" aria-hidden>
            {chip.count}
          </span>
        </button>
      ))}
    </fieldset>
  );
}
