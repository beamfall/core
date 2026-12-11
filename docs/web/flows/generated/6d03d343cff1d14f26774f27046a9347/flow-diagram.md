# Viewer Profile settings: preferences toggles and avatar — flow-diagram

Source revision: 38c8dcd39ec4b568fa8464cdf97ec538ce5562bc. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:a97b335f727dff65e293f397bab4d272 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/viewer/lib/preferences\.ts:146; symbol: DOWNSTREAM\_AUDIO\_DEFAULT; span SHA256: 3771a4b3ebde3d18b22a870949ce024390336f24c946805d4f2275fab532ccc4.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 6d03d343cff1d14f26774f27046a9347
    Note over S,U: Source contains call get in internal/web/app/src/areas/viewer/lib/preferences.ts at line 189 - order unresolved
    Note over S,U: Source contains call get in internal/web/app/src/areas/viewer/lib/preferences.ts at line 193 - order unresolved
    Note over S,U: Source contains call includes in internal/web/app/src/areas/viewer/lib/preferences.ts at line 194 - order unresolved
    Note over S,U: Source contains call Map in internal/web/app/src/areas/viewer/lib/preferences.ts at line 242 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/viewer/lib/preferences.ts at line 242 - order unresolved
    Note over S,U: Source contains call parseSkipInterval in internal/web/app/src/areas/viewer/lib/preferences.ts at line 243 - order unresolved
    Note over S,U: Source contains call get in internal/web/app/src/areas/viewer/lib/preferences.ts at line 243 - order unresolved
    Note over S,U: Source contains call bool in internal/web/app/src/areas/viewer/lib/preferences.ts at line 245 - order unresolved
    Note over S,U: Source contains call bool in internal/web/app/src/areas/viewer/lib/preferences.ts at line 246 - order unresolved
    Note over S,U: Source contains call bool in internal/web/app/src/areas/viewer/lib/preferences.ts at line 247 - order unresolved
    Note over S,U: Source contains call bool in internal/web/app/src/areas/viewer/lib/preferences.ts at line 248 - order unresolved
    Note over S,U: Source contains call bool in internal/web/app/src/areas/viewer/lib/preferences.ts at line 249 - order unresolved
    Note over S,U: Source contains call bool in internal/web/app/src/areas/viewer/lib/preferences.ts at line 250 - order unresolved
    Note over S,U: Source contains call bool in internal/web/app/src/areas/viewer/lib/preferences.ts at line 251 - order unresolved
    Note over S,U: Source contains call bool in internal/web/app/src/areas/viewer/lib/preferences.ts at line 252 - order unresolved
    Note over S,U: Source contains call bool in internal/web/app/src/areas/viewer/lib/preferences.ts at line 253 - order unresolved
    Note over S,U: Source contains call speed in internal/web/app/src/areas/viewer/lib/preferences.ts at line 254 - order unresolved
    Note over S,U: Source contains call bool in internal/web/app/src/areas/viewer/lib/preferences.ts at line 255 - order unresolved
    Note over S,U: Source contains call skipChoice in internal/web/app/src/areas/viewer/lib/preferences.ts at line 256 - order unresolved
    Note over S,U: Source contains call get in internal/web/app/src/areas/viewer/lib/preferences.ts at line 256 - order unresolved
    Note over S,U: Source contains call skipChoice in internal/web/app/src/areas/viewer/lib/preferences.ts at line 257 - order unresolved
    Note over S,U: Source contains call get in internal/web/app/src/areas/viewer/lib/preferences.ts at line 257 - order unresolved
    Note over S,U: Source contains call get in internal/web/app/src/areas/viewer/lib/preferences.ts at line 258 - order unresolved
    Note over S,U: Source contains call downstreamAudio in internal/web/app/src/areas/viewer/lib/preferences.ts at line 259 - order unresolved
    Note over S,U: Source contains call parseStillWatchingAfter in internal/web/app/src/areas/viewer/lib/preferences.ts at line 260 - order unresolved
    Note over S,U: Source contains call get in internal/web/app/src/areas/viewer/lib/preferences.ts at line 260 - order unresolved
    Note over S,U: Source contains call bool in internal/web/app/src/areas/viewer/lib/preferences.ts at line 261 - order unresolved
    Note over S,U: Source contains call prePlayExtras in internal/web/app/src/areas/viewer/lib/preferences.ts at line 262 - order unresolved
    Note over S,U: Source contains call parseSkipInterval in internal/web/app/src/areas/viewer/lib/preferences.ts at line 232 - order unresolved
    Note over S,U: Source contains call find in internal/web/app/src/areas/viewer/lib/preferences.ts at line 233 - order unresolved
    Note over S,U: Source contains call skipIntervalOverrideKey in internal/web/app/src/areas/viewer/lib/preferences.ts at line 233 - order unresolved
    Note over S,U: Source contains call parsePlaybackSpeed in internal/web/app/src/areas/viewer/lib/preferences.ts at line 215 - order unresolved
    Note over S,U: Source contains call get in internal/web/app/src/areas/viewer/lib/preferences.ts at line 215 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/viewer/pages/ProfileSettingsPage.tsx at line 79 - order unresolved
    Note over S,U: Source contains call useSession in internal/web/app/src/areas/viewer/pages/ProfileSettingsPage.tsx at line 80 - order unresolved
    Note over S,U: Source contains call useViewerIdentity in internal/web/app/src/areas/viewer/pages/ProfileSettingsPage.tsx at line 81 - order unresolved
    Note over S,U: Source contains call find in internal/web/app/src/areas/viewer/pages/ProfileSettingsPage.tsx at line 83 - order unresolved
    Note over S,U: Source contains call useRegister in internal/web/app/src/areas/viewer/pages/ProfileSettingsPage.tsx at line 85 - order unresolved
    Note over S,U: Source contains call useExperienceLens in internal/web/app/src/areas/viewer/pages/ProfileSettingsPage.tsx at line 89 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/pages/ProfileSettingsPage.tsx at line 90 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/pages/ProfileSettingsPage.tsx at line 91 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/viewer/pages/ProfileSettingsPage.tsx at line 92 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/viewer/pages/ProfileSettingsPage.tsx at line 94 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/areas/viewer/pages/ProfileSettingsPage.tsx at line 99 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/viewer/pages/ProfileSettingsPage.tsx at line 106 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/viewer/pages/ProfileSettingsPage.tsx at line 790 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/viewer/pages/ProfileSettingsPage.tsx at line 794 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/components/beamfall/profile/AvatarChooser.tsx at line 29 - order unresolved
    Note over S,U: Source contains call useId in internal/web/app/src/components/beamfall/profile/AvatarChooser.tsx at line 30 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/components/beamfall/profile/AvatarChooser.tsx at line 31 - order unresolved
    Note over S,U: Source contains call resolveAvatar in internal/web/app/src/components/beamfall/profile/AvatarChooser.tsx at line 31 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/components/beamfall/profile/AvatarChooser.tsx at line 33 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/components/beamfall/profile/AvatarChooser.tsx at line 37 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/components/beamfall/profile/AvatarChooser.tsx at line 40 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/components/beamfall/profile/AvatarChooser.tsx at line 50 - order unresolved
    Note over S,U: Source contains call resolveAvatar in internal/web/app/src/components/beamfall/profile/AvatarChooser.tsx at line 51 - order unresolved
    Note over S,U: Source contains call setChoice in internal/web/app/src/components/beamfall/profile/AvatarChooser.tsx at line 52 - order unresolved
    Note over S,U: Source contains call useCallback in internal/web/app/src/areas/viewer/pages/ProfileSettingsPage.tsx at line 111 - order unresolved
    Note over S,U: Source contains call async in internal/web/app/src/areas/viewer/pages/ProfileSettingsPage.tsx at line 111 - order unresolved
    Note over S,U: Source contains call onSave in internal/web/app/src/components/beamfall/profile/AvatarChooser.tsx at line 63 - order unresolved
    Note over S,U: Source contains call avatarToken in internal/web/app/src/components/beamfall/profile/AvatarChooser.tsx at line 63 - order unresolved
    Note over S,U: Source contains call setChoice in internal/web/app/src/components/beamfall/profile/AvatarChooser.tsx at line 66 - order unresolved
    Note over S,U: Source contains call setChoice in internal/web/app/src/components/beamfall/profile/AvatarChooser.tsx at line 70 - order unresolved
    Note over S,U: Source contains call setChoice in internal/web/app/src/components/beamfall/profile/AvatarChooser.tsx at line 78 - order unresolved
    Note over S,U: Source contains call drain in internal/web/app/src/components/beamfall/profile/AvatarChooser.tsx at line 80 - order unresolved
    Note over S,U: Source contains call useDisplayLocale in internal/web/app/src/components/beamfall/MetadataAttributionText.tsx at line 24 - order unresolved
    Note over S,U: Source contains call displayString in internal/web/app/src/components/beamfall/MetadataAttributionText.tsx at line 25 - order unresolved
    Note over S,U: Source contains call isHttpsURL in internal/web/app/src/components/beamfall/MetadataAttributionText.tsx at line 27 - order unresolved
    Note over S,U: Source contains call URL in internal/web/app/src/components/beamfall/MetadataAttributionText.tsx at line 8 - order unresolved
```
