# App shell chrome: header, library sidebar, account menu, phone layout — flow-diagram

Source revision: 38c8dcd39ec4b568fa8464cdf97ec538ce5562bc. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:d615ec7ce0e551eeb17c139b8e1f7423 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/components/chrome/AccountMenu\.tsx:26; symbol: AccountMenu; span SHA256: 2421adcc82a8bf626c0fdde81d625b02ae9e586d702913d26e4802e1304afb9c.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow e6c78d6d240525f99af728fe632d5b32
    Note over S,U: Source contains call useT in internal/web/app/src/components/chrome/AccountMenu.tsx at line 27 - order unresolved
    Note over S,U: Source contains call useLocation in internal/web/app/src/components/chrome/AccountMenu.tsx at line 28 - order unresolved
    Note over S,U: Source contains call useSession in internal/web/app/src/components/chrome/AccountMenu.tsx at line 29 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/components/chrome/AccountMenu.tsx at line 30 - order unresolved
    Note over S,U: Source contains call useId in internal/web/app/src/components/chrome/AccountMenu.tsx at line 31 - order unresolved
    Note over S,U: Source contains call useId in internal/web/app/src/components/chrome/AccountMenu.tsx at line 32 - order unresolved
    Note over S,U: Source contains call find in internal/web/app/src/components/chrome/AccountMenu.tsx at line 36 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/components/chrome/AccountMenu.tsx at line 37 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/components/chrome/AccountMenu.tsx at line 46 - order unresolved
    Note over S,U: Source contains call setOpen in internal/web/app/src/components/chrome/AccountMenu.tsx at line 47 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/components/chrome/AccountMenu.tsx at line 50 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/components/chrome/AppShell.tsx at line 217 - order unresolved
    Note over S,U: Source contains call useDisplayLocale in internal/web/app/src/components/chrome/AppShell.tsx at line 218 - order unresolved
    Note over S,U: Source contains call useLocation in internal/web/app/src/components/chrome/AppShell.tsx at line 219 - order unresolved
    Note over S,U: Source contains call useRegister in internal/web/app/src/components/chrome/AppShell.tsx at line 220 - order unresolved
    Note over S,U: Source contains call useSession in internal/web/app/src/components/chrome/AppShell.tsx at line 221 - order unresolved
    Note over S,U: Source contains call useServerConnectionState in internal/web/app/src/components/chrome/AppShell.tsx at line 222 - order unresolved
    Note over S,U: Source contains call useUnreadNotifications in internal/web/app/src/components/chrome/AppShell.tsx at line 226 - order unresolved
    Note over S,U: Source contains call getBeamfallHost in internal/web/app/src/components/chrome/AppShell.tsx at line 231 - order unresolved
    Note over S,U: Source contains call isBeamfallAppStoreHost in internal/web/app/src/components/chrome/AppShell.tsx at line 232 - order unresolved
    Note over S,U: Source contains call usePosterSizeRoot in internal/web/app/src/components/chrome/AppShell.tsx at line 234 - order unresolved
    Note over S,U: Source contains call useId in internal/web/app/src/components/chrome/AppShell.tsx at line 235 - order unresolved
    Note over S,U: Source contains call usePhoneLayout in internal/web/app/src/components/chrome/AppShell.tsx at line 236 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/components/chrome/AppShell.tsx at line 237 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/components/chrome/AppShell.tsx at line 238 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/components/chrome/AppShell.tsx at line 244 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/components/chrome/AppShell.tsx at line 245 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/components/chrome/AppShell.tsx at line 248 - order unresolved
    Note over S,U: Source contains call setWorkflowSurfaces in internal/web/app/src/components/chrome/AppShell.tsx at line 250 - order unresolved
    Note over S,U: Source contains call fetchPluginSurfaces in internal/web/app/src/components/chrome/AppShell.tsx at line 254 - order unresolved
    Note over S,U: Source contains call then in internal/web/app/src/components/chrome/AppShell.tsx at line 255 - order unresolved
    Note over S,U: Source contains call setWorkflowSurfaces in internal/web/app/src/components/chrome/AppShell.tsx at line 257 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/components/chrome/AppShell.tsx at line 257 - order unresolved
    Note over S,U: Source contains call isPluginSurfaceAllowedForHost in internal/web/app/src/components/chrome/AppShell.tsx at line 257 - order unresolved
    Note over S,U: Source contains call catch in internal/web/app/src/components/chrome/AppShell.tsx at line 259 - order unresolved
    Note over S,U: Source contains call setWorkflowSurfaces in internal/web/app/src/components/chrome/AppShell.tsx at line 260 - order unresolved
    Note over S,U: Source contains call useSidebarPrefs in internal/web/app/src/components/chrome/AppShell.tsx at line 267 - order unresolved
    Note over S,U: Source contains call push in internal/web/app/src/components/chrome/AppShell.tsx at line 282 - order unresolved
    Note over S,U: Source contains call push in internal/web/app/src/components/chrome/AppShell.tsx at line 283 - order unresolved
    Note over S,U: Source contains call useHeadingDocumentTitle in internal/web/app/src/components/chrome/AppShell.tsx at line 285 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/components/chrome/AppShell.tsx at line 285 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/components/chrome/AppShell.tsx at line 291 - order unresolved
    Note over S,U: Source contains call setDrawerOpen in internal/web/app/src/components/chrome/AppShell.tsx at line 292 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/components/chrome/AppShell.tsx at line 294 - order unresolved
    Note over S,U: Source contains call setDrawerOpen in internal/web/app/src/components/chrome/AppShell.tsx at line 295 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/components/chrome/AppShell.tsx at line 297 - order unresolved
    Note over S,U: Source contains call setDrawerGroup in internal/web/app/src/components/chrome/AppShell.tsx at line 298 - order unresolved
    Note over S,U: Source contains call getItem in internal/web/app/src/components/chrome/AppShell.tsx at line 53 - order unresolved
    Note over S,U: Source contains call matchMedia in internal/web/app/src/components/chrome/AppShell.tsx at line 59 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/components/chrome/AppShell.tsx at line 72 - order unresolved
    Note over S,U: Source contains call matchMedia in internal/web/app/src/components/chrome/AppShell.tsx at line 73 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/components/chrome/AppShell.tsx at line 75 - order unresolved
    Note over S,U: Source contains call matchMedia in internal/web/app/src/components/chrome/AppShell.tsx at line 77 - order unresolved
    Note over S,U: Source contains call setItem in internal/web/app/src/components/chrome/AppShell.tsx at line 65 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 1533 - order unresolved
    Note over S,U: Source contains call monogram in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 1533 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 1534 - order unresolved
    Note over S,U: Source contains call indexOf in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 1535 - order unresolved
    Note over S,U: Source contains call lastIndexOf in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 1535 - order unresolved
    Note over S,U: Source contains call monogram in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 1536 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 139 - order unresolved
    Note over S,U: Source contains call useDisplayLocale in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 140 - order unresolved
    Note over S,U: Source contains call useExperienceLens in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 141 - order unresolved
    Note over S,U: Source contains call useExperienceModeLabel in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 142 - order unresolved
    Note over S,U: Source contains call Map in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 143 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 143 - order unresolved
    Note over S,U: Source contains call Map in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 144 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 144 - order unresolved
    Note over S,U: Source contains call libraryIcon in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 144 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 145 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 146 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 147 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 151 - order unresolved
    Note over S,U: Source contains call matchesLibrary in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 151 - order unresolved
    Note over S,U: Source contains call setOpen in internal/web/app/src/components/chrome/AccountMenu.tsx at line 57 - order unresolved
    Note over S,U: Source contains call focus in internal/web/app/src/components/chrome/AccountMenu.tsx at line 58 - order unresolved
    Note over S,U: Source contains call contains in internal/web/app/src/components/chrome/AccountMenu.tsx at line 53 - order unresolved
    Note over S,U: Source contains call setOpen in internal/web/app/src/components/chrome/AccountMenu.tsx at line 53 - order unresolved
    Note over S,U: Source contains call setPhone in internal/web/app/src/components/chrome/AppShell.tsx at line 78 - order unresolved
    Note over S,U: Source contains call emit in internal/web/app/src/components/chrome/unreadNotifications.ts at line 40 - order unresolved
    Note over S,U: Source contains call now in internal/web/app/src/components/chrome/unreadNotifications.ts at line 50 - order unresolved
    Note over S,U: Source contains call fetchNotifications in internal/web/app/src/components/chrome/unreadNotifications.ts at line 54 - order unresolved
    Note over S,U: Source contains call then in internal/web/app/src/components/chrome/unreadNotifications.ts at line 55 - order unresolved
    Note over S,U: Source contains call now in internal/web/app/src/components/chrome/unreadNotifications.ts at line 58 - order unresolved
    Note over S,U: Source contains call finally in internal/web/app/src/components/chrome/unreadNotifications.ts at line 65 - order unresolved
    Note over S,U: Source contains call emit in internal/web/app/src/components/chrome/unreadNotifications.ts at line 68 - order unresolved
    Note over S,U: Source contains call revalidate in internal/web/app/src/components/chrome/unreadNotifications.ts at line 71 - order unresolved
    Note over S,U: Source contains call useSyncExternalStore in internal/web/app/src/components/chrome/unreadNotifications.ts at line 83 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/components/chrome/unreadNotifications.ts at line 87 - order unresolved
    Note over S,U: Source contains call revalidate in internal/web/app/src/components/chrome/unreadNotifications.ts at line 89 - order unresolved
    Note over S,U: Source contains call setDrawerGroup in internal/web/app/src/components/chrome/AppShell.tsx at line 319 - order unresolved
    Note over S,U: Source contains call setDrawerOpen in internal/web/app/src/components/chrome/AppShell.tsx at line 320 - order unresolved
    Note over S,U: Source contains call setCollapsed in internal/web/app/src/components/chrome/AppShell.tsx at line 323 - order unresolved
    Note over S,U: Source contains call writeCollapsedPref in internal/web/app/src/components/chrome/AppShell.tsx at line 324 - order unresolved
    Note over S,U: Source contains call displayString in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 250 - order unresolved
    Note over S,U: Source contains call get in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 252 - order unresolved
    Note over S,U: Source contains call get in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 253 - order unresolved
    Note over S,U: Source contains call withExperienceModeParam in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 260 - order unresolved
    Note over S,U: Source contains call nodePath in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 262 - order unresolved
    Note over S,U: Source contains call nodePath in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 264 - order unresolved
    Note over S,U: Source contains call pivotOfPath in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 264 - order unresolved
    Note over S,U: Source contains call rememberedLibraryPath in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 265 - order unresolved
    Note over S,U: Source contains call timelineField in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 268 - order unresolved
    Note over S,U: Source contains call get in internal/web/app/src/components/chrome/LibrarySidebar.tsx at line 283 - order unresolved
```
