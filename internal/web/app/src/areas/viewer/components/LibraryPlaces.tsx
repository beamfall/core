import { type RefObject, useEffect, useId, useMemo, useRef, useState } from "react";
import { Link } from "react-router";
import { Button } from "@/components/ui/button";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { useViewerIdentity } from "@/lib/session";
import { readViewerCache, writeViewerCache } from "@/lib/viewerCache";
import { artworkBucketURL, artworkSrcSet } from "../lib/artwork";
import { entityPath } from "../lib/entityAddress";
import { fetchPlaces, groupPlaces, type Place, type PlaceCountry, placeCover } from "../lib/places";
import "./library-places.css";

// The Places pivot of a Photos Library (CORE-2993, design photos.md W5): its
// places by country, then city, each a row with a cover, the city and how many
// photos it holds, opening the place's photos. The list is held per viewer, so
// a return paints at once while it reads afresh; a place the viewer has no
// photo of is never shown.

type PlaceRead = Pick<Place, "id" | "title"> & { mediaCount: number };

interface PlacesState {
  key: string;
  items: PlaceRead[] | null;
  failed: boolean;
}

export function LibraryPlaces({ libraryID }: { libraryID: string }) {
  const t = useT();
  const locale = useDisplayLocale();
  const identity = useViewerIdentity();
  const cacheKey = `library-places:${libraryID}`;
  const scope = `${identity ?? ""}\u0000${cacheKey}`;
  const [attempt, setAttempt] = useState(0);
  const [state, setState] = useState<PlacesState>(() => ({
    key: scope,
    items: readViewerCache<PlaceRead[]>(identity, cacheKey) ?? null,
    failed: false,
  }));

  useEffect(() => {
    void attempt;
    const controller = new AbortController();
    const cached = readViewerCache<PlaceRead[]>(identity, cacheKey) ?? null;
    setState({ key: scope, items: cached, failed: false });
    fetchPlaces(libraryID, controller.signal)
      .then((items) => {
        // Only what the list shows is kept: the id, the name and the count.
        const kept = items.map(({ id, title, mediaCount }) => ({ id, title, mediaCount }));
        writeViewerCache(identity, cacheKey, kept);
        setState({ key: scope, items: kept, failed: false });
      })
      .catch(() => {
        if (controller.signal.aborted) return;
        setState({ key: scope, items: cached, failed: cached === null });
      });
    return () => controller.abort();
  }, [identity, libraryID, cacheKey, scope, attempt]);

  const inScope = state.key === scope;
  const items = inScope ? state.items : null;
  const countries = useMemo(() => groupPlaces(items ?? [], locale), [items, locale]);

  if (inScope && state.failed) {
    return (
      <div role="alert" className="bf-empty flex flex-col gap-3">
        <p className="text-sm text-[var(--text-secondary)]">{t("libraryPlacesLoadFailed")}</p>
        <Button variant="outline" className="self-start" onClick={() => setAttempt((n) => n + 1)}>
          {t("jobRetryAction")}
        </Button>
      </div>
    );
  }
  if (items === null) {
    return (
      <p role="status" className="text-sm text-[var(--text-muted)]">
        {t("loading")}
      </p>
    );
  }
  if (countries.length === 0) {
    return (
      <p role="status" className="bf-empty text-sm text-[var(--text-secondary)]">
        {t("libraryPlacesEmpty")}
      </p>
    );
  }
  return (
    <section aria-label={t("libraryPlacesLabel")} className="bf-places">
      {countries.map((group) => (
        <PlaceCountrySection key={group.country} libraryID={libraryID} group={group} />
      ))}
    </section>
  );
}

function PlaceCountrySection({ libraryID, group }: { libraryID: string; group: PlaceCountry }) {
  const t = useT();
  const headingID = useId();
  return (
    <section aria-labelledby={headingID} className="bf-places-country">
      <h2 id={headingID} className="bf-places-heading">
        <span>{group.country || t("libraryPlacesOther")}</span>
        <span className="bf-places-count">
          {t("libraryPlacesPhotoCount", { count: group.count })}
        </span>
      </h2>
      <ul className="bf-places-list">
        {group.places.map((place) => (
          <li key={place.id}>
            <PlaceRow libraryID={libraryID} place={place} />
          </li>
        ))}
      </ul>
    </section>
  );
}

function PlaceRow({ libraryID, place }: { libraryID: string; place: Place }) {
  const t = useT();
  const ref = useRef<HTMLAnchorElement>(null);
  const cover = usePlaceCover(ref, libraryID, place.id);
  return (
    <Link ref={ref} to={entityPath(place.id, { title: place.title })} className="bf-place-row">
      <span className="bf-place-cover" aria-hidden="true">
        {cover && (
          <img
            src={artworkBucketURL(cover, "w320")}
            srcSet={artworkSrcSet(cover, ["w320", "w640"])}
            sizes="96px"
            alt=""
            loading="lazy"
            decoding="async"
          />
        )}
      </span>
      <span className="bf-place-text">
        <span className="bf-place-city">{place.city}</span>
        <span className="bf-places-count">
          {t("libraryPlacesPhotoCount", { count: place.count })}
        </span>
      </span>
    </Link>
  );
}

/**
 * A place's cover, read once its row nears the viewport; at once where the
 * browser has no IntersectionObserver. "" until then, and for a place whose
 * photos have no artwork.
 */
function usePlaceCover(
  ref: RefObject<HTMLElement | null>,
  libraryID: string,
  placeID: string,
): string {
  const [cover, setCover] = useState("");
  useEffect(() => {
    let live = true;
    const load = () => {
      void placeCover(libraryID, placeID).then((url) => {
        if (live) setCover(url);
      });
    };
    const node = ref.current;
    if (!node || typeof IntersectionObserver === "undefined") {
      load();
      return () => {
        live = false;
      };
    }
    const observer = new IntersectionObserver(
      (entries) => {
        if (!entries.some((entry) => entry.isIntersecting)) return;
        observer.disconnect();
        load();
      },
      { rootMargin: "400px 0px" },
    );
    observer.observe(node);
    return () => {
      live = false;
      observer.disconnect();
    };
  }, [ref, libraryID, placeID]);
  return cover;
}
