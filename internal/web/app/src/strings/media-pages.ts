import { entityBrowseStrings } from "./entity-browse";
import { imageViewerStrings } from "./image-viewer";
import { karaokeStrings } from "./karaoke";
import { libraryTimelineStrings } from "./library-timeline";
import { liveTvStrings } from "./live-tv";
import { mediaDetailStrings } from "./media-detail";
import { slideshowStrings } from "./slideshow";

// Strings for the per-Media pages (detail, image viewer, slideshow, karaoke, timeline), bundled so
// catalog.ts registers them with one spread per locale. Add new media-page
// string modules here rather than to catalog.ts.
export const mediaPageStrings = {
  en: {
    ...mediaDetailStrings.en,
    ...entityBrowseStrings.en,
    ...karaokeStrings.en,
    ...imageViewerStrings.en,
    ...slideshowStrings.en,
    ...liveTvStrings.en,
    ...libraryTimelineStrings.en,
  },
  fr: {
    ...mediaDetailStrings.fr,
    ...entityBrowseStrings.fr,
    ...karaokeStrings.fr,
    ...imageViewerStrings.fr,
    ...slideshowStrings.fr,
    ...liveTvStrings.fr,
    ...libraryTimelineStrings.fr,
  },
  de: {
    ...mediaDetailStrings.de,
    ...entityBrowseStrings.de,
    ...karaokeStrings.de,
    ...imageViewerStrings.de,
    ...slideshowStrings.de,
    ...liveTvStrings.de,
    ...libraryTimelineStrings.de,
  },
  es: {
    ...mediaDetailStrings.es,
    ...entityBrowseStrings.es,
    ...karaokeStrings.es,
    ...imageViewerStrings.es,
    ...slideshowStrings.es,
    ...liveTvStrings.es,
    ...libraryTimelineStrings.es,
  },
  pt: {
    ...mediaDetailStrings.pt,
    ...entityBrowseStrings.pt,
    ...karaokeStrings.pt,
    ...imageViewerStrings.pt,
    ...slideshowStrings.pt,
    ...liveTvStrings.pt,
    ...libraryTimelineStrings.pt,
  },
} as const;
