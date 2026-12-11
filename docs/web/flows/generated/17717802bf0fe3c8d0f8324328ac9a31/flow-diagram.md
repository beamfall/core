# Viewer media card: preview dwell, state overlay, card menu, artwork — flow-diagram

Source revision: 38c8dcd39ec4b568fa8464cdf97ec538ce5562bc. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:7ed54513f84204eb1d819ccf1fe69a28 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/viewer/components/MediaItemCard\.tsx:551; symbol: CardStateOverlay; span SHA256: 26335e262852cff9dc288f54e524fdb41d5b7de94e8e3b75867f868698d359ae.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 17717802bf0fe3c8d0f8324328ac9a31
    Note over S,U: Source contains call useNavigate in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 106 - order unresolved
    Note over S,U: Source contains call useCardImageSizes in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 107 - order unresolved
    Note over S,U: Source contains call useViewerIdentity in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 108 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 109 - order unresolved
    Note over S,U: Source contains call useDisplayLocale in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 110 - order unresolved
    Note over S,U: Source contains call useLocation in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 111 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 112 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 113 - order unresolved
    Note over S,U: Source contains call cardState in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 116 - order unresolved
    Note over S,U: Source contains call cardRating in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 117 - order unresolved
    Note over S,U: Source contains call cardHeading in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 119 - order unresolved
    Note over S,U: Source contains call useSpoilerGuard in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 123 - order unresolved
    Note over S,U: Source contains call isSpoilerCandidate in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 123 - order unresolved
    Note over S,U: Source contains call state in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 124 - order unresolved
    Note over S,U: Source contains call cardSubline in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 126 - order unresolved
    Note over S,U: Source contains call showsAudioEntityDetails in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 132 - order unresolved
    Note over S,U: Source contains call cardLabelTitle in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 140 - order unresolved
    Note over S,U: Source contains call some in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 152 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 157 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 158 - order unresolved
    Note over S,U: Source contains call artworkSlotURL in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 162 - order unresolved
    Note over S,U: Source contains call artworkSlotURL in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 163 - order unresolved
    Note over S,U: Source contains call artworkSlotURL in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 164 - order unresolved
    Note over S,U: Source contains call artworkSlotURL in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 166 - order unresolved
    Note over S,U: Source contains call artFrameClass in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 168 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 172 - order unresolved
    Note over S,U: Source contains call matchMedia in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 588 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 103 - order unresolved
    Note over S,U: Source contains call useViewerIdentity in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 104 - order unresolved
    Note over S,U: Source contains call useActivePlayingMediaID in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 105 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 106 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 107 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 108 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 109 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 110 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 114 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 115 - order unresolved
    Note over S,U: Source contains call useItemActions in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 122 - order unresolved
    Note over S,U: Source contains call useItemHide in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 126 - order unresolved
    Note over S,U: Source contains call useStartRadio in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 127 - order unresolved
    Note over S,U: Source contains call moreWithLead in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 145 - order unresolved
    Note over S,U: Source contains call find in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 146 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 151 - order unresolved
    Note over S,U: Source contains call setCreditRead in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 152 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 157 - order unresolved
    Note over S,U: Source contains call AbortController in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 159 - order unresolved
    Note over S,U: Source contains call fetchMedia in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 160 - order unresolved
    Note over S,U: Source contains call then in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 161 - order unresolved
    Note over S,U: Source contains call setCreditRead in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 163 - order unresolved
    Note over S,U: Source contains call catch in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 166 - order unresolved
    Note over S,U: Source contains call abort in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 169 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 172 - order unresolved
    Note over S,U: Source contains call clearTimeout in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 176 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 180 - order unresolved
    Note over S,U: Source contains call setQueueNotice in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 181 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/lib/cardState.ts at line 27 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/lib/cardState.ts at line 35 - order unresolved
    Note over S,U: Source contains call min in internal/web/app/src/areas/viewer/lib/cardState.ts at line 43 - order unresolved
    Note over S,U: Source contains call max in internal/web/app/src/areas/viewer/lib/cardState.ts at line 43 - order unresolved
    Note over S,U: Source contains call round in internal/web/app/src/areas/viewer/lib/cardState.ts at line 43 - order unresolved
    Note over S,U: Source contains call timeLeftLabel in internal/web/app/src/areas/viewer/lib/cardState.ts at line 44 - order unresolved
    Note over S,U: Source contains call max in internal/web/app/src/areas/viewer/lib/cardState.ts at line 96 - order unresolved
    Note over S,U: Source contains call ceil in internal/web/app/src/areas/viewer/lib/cardState.ts at line 96 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/lib/cardState.ts at line 98 - order unresolved
    Note over S,U: Source contains call floor in internal/web/app/src/areas/viewer/lib/cardState.ts at line 99 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/lib/cardState.ts at line 103 - order unresolved
    Note over S,U: Source contains call setTimeout in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 276 - order unresolved
    Note over S,U: Source contains call fetchPreviewInfo in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 278 - order unresolved
    Note over S,U: Source contains call then in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 279 - order unresolved
    Note over S,U: Source contains call setPreviewClip in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 281 - order unresolved
    Note over S,U: Source contains call catch in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 284 - order unresolved
    Note over S,U: Source contains call setPreviewClip in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 286 - order unresolved
    Note over S,U: Source contains call useCallback in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 174 - order unresolved
    Note over S,U: Source contains call clearTimeout in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 176 - order unresolved
    Note over S,U: Source contains call preloadPlayer in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 293 - order unresolved
    Note over S,U: Source contains call clearPreviewTimer in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 294 - order unresolved
    Note over S,U: Source contains call canStartPreview in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 295 - order unresolved
    Note over S,U: Source contains call beginPreviewDwell in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 298 - order unresolved
    Note over S,U: Source contains call stopPreview in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 201 - order unresolved
    Note over S,U: Source contains call useCallback in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 181 - order unresolved
    Note over S,U: Source contains call clearPreviewTimer in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 182 - order unresolved
    Note over S,U: Source contains call setPreviewClip in internal/web/app/src/areas/viewer/components/MediaItemCard.tsx at line 184 - order unresolved
    Note over S,U: Source contains call writeText in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 240 - order unresolved
    Note over S,U: Source contains call then in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 240 - order unresolved
    Note over S,U: Source contains call setCopied in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 242 - order unresolved
    Note over S,U: Source contains call clearTimeout in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 243 - order unresolved
    Note over S,U: Source contains call setTimeout in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 244 - order unresolved
    Note over S,U: Source contains call setCopied in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 244 - order unresolved
    Note over S,U: Source contains call setCopied in internal/web/app/src/areas/viewer/components/MediaItemCardMenu.tsx at line 246 - order unresolved
```
