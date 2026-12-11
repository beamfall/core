# Shared workbench widgets: status chips, tables, forms, server path picker — flow-diagram

Source revision: 38c8dcd39ec4b568fa8464cdf97ec538ce5562bc. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:bfaba6c9df1357a9d39b2c9607bf8f7f -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/components/beamfall/workbench/PathPickerField\.tsx:107; symbol: BLOCKING; span SHA256: ddde0d22bc7f824e0f3f7a44c6f10081a3bdf021d56e072d3fd6c02233d232e6.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow c2dbd86a641b4d403b46dde9ead7bab6
    Note over S,U: Source contains call Set in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 107 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 175 - order unresolved
    Note over S,U: Source contains call useId in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 176 - order unresolved
    Note over S,U: Source contains call hostDistributionClass in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 177 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 180 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 182 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 183 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 185 - order unresolved
    Note over S,U: Source contains call useRef in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 186 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 195 - order unresolved
    Note over S,U: Source contains call focus in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 200 - order unresolved
    Note over S,U: Source contains call getBeamfallHost in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 110 - order unresolved
    Note over S,U: Source contains call separatorOf in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 52 - order unresolved
    Note over S,U: Source contains call startsWith in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 53 - order unresolved
    Note over S,U: Source contains call endsWith in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 53 - order unresolved
    Note over S,U: Source contains call pathPickerRootFor in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 84 - order unresolved
    Note over S,U: Source contains call separatorOf in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 86 - order unresolved
    Note over S,U: Source contains call endsWith in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 88 - order unresolved
    Note over S,U: Source contains call slice in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 88 - order unresolved
    Note over S,U: Source contains call slice in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 89 - order unresolved
    Note over S,U: Source contains call split in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 89 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 89 - order unresolved
    Note over S,U: Source contains call push in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 91 - order unresolved
    Note over S,U: Source contains call pathPickerRootFor in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 70 - order unresolved
    Note over S,U: Source contains call slice in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 72 - order unresolved
    Note over S,U: Source contains call lastIndexOf in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 72 - order unresolved
    Note over S,U: Source contains call separatorOf in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 72 - order unresolved
    Note over S,U: Source contains call includes in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 47 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/components/beamfall/workbench/index.tsx at line 340 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/components/beamfall/workbench/index.tsx at line 345 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/components/beamfall/workbench/index.tsx at line 346 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/components/beamfall/workbench/index.tsx at line 348 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/components/beamfall/workbench/index.tsx at line 109 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/components/beamfall/workbench/index.tsx at line 145 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/components/beamfall/workbench/index.tsx at line 146 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/components/beamfall/workbench/index.tsx at line 191 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/components/beamfall/workbench/index.tsx at line 193 - order unresolved
    Note over S,U: Source contains call focusIfIdle in internal/web/app/src/components/beamfall/workbench/index.tsx at line 193 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/components/beamfall/workbench/index.tsx at line 202 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/components/beamfall/workbench/index.tsx at line 204 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/components/beamfall/workbench/index.tsx at line 208 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/components/beamfall/workbench/index.tsx at line 212 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/components/beamfall/workbench/index.tsx at line 217 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/components/beamfall/workbench/index.tsx at line 302 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/components/beamfall/workbench/index.tsx at line 306 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/components/beamfall/workbench/index.tsx at line 315 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/components/beamfall/workbench/index.tsx at line 316 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/components/beamfall/workbench/index.tsx at line 318 - order unresolved
    Note over S,U: Source contains call cn in internal/web/app/src/components/beamfall/workbench/index.tsx at line 270 - order unresolved
    Note over S,U: Source contains call cn in internal/web/app/src/components/beamfall/workbench/index.tsx at line 249 - order unresolved
    Note over S,U: Source contains call cn in internal/web/app/src/components/beamfall/workbench/index.tsx at line 139 - order unresolved
    Note over S,U: Source contains call cn in internal/web/app/src/components/beamfall/workbench/index.tsx at line 89 - order unresolved
    Note over S,U: Source contains call cn in internal/web/app/src/components/beamfall/workbench/index.tsx at line 55 - order unresolved
    Note over S,U: Source contains call from in internal/web/app/src/components/beamfall/workbench/index.tsx at line 125 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/components/beamfall/workbench/index.tsx at line 125 - order unresolved
    Note over S,U: Source contains call from in internal/web/app/src/components/beamfall/workbench/index.tsx at line 127 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/components/beamfall/workbench/index.tsx at line 127 - order unresolved
    Note over S,U: Source contains call setBusy in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 244 - order unresolved
    Note over S,U: Source contains call setFailed in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 245 - order unresolved
    Note over S,U: Source contains call addPathPickerRoot in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 247 - order unresolved
    Note over S,U: Source contains call load in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 249 - order unresolved
    Note over S,U: Source contains call setBusy in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 252 - order unresolved
    Note over S,U: Source contains call setFailed in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 253 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 255 - order unresolved
    Note over S,U: Source contains call setOpen in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 237 - order unresolved
    Note over S,U: Source contains call setBusy in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 238 - order unresolved
    Note over S,U: Source contains call focus in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 239 - order unresolved
    Note over S,U: Source contains call onChange in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 264 - order unresolved
    Note over S,U: Source contains call onSelect in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 265 - order unresolved
    Note over S,U: Source contains call close in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 266 - order unresolved
    Note over S,U: Source contains call setBusy in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 207 - order unresolved
    Note over S,U: Source contains call setFailed in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 208 - order unresolved
    Note over S,U: Source contains call fetchPathPicker in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 210 - order unresolved
    Note over S,U: Source contains call setView in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 222 - order unresolved
    Note over S,U: Source contains call setCurrent in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 223 - order unresolved
    Note over S,U: Source contains call setFailed in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 226 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 228 - order unresolved
    Note over S,U: Source contains call setBusy in internal/web/app/src/components/beamfall/workbench/PathPickerField.tsx at line 231 - order unresolved
    Note over S,U: Source contains call useShowAdvanced in internal/web/app/src/lib/advancedSettings.tsx at line 68 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/lib/advancedSettings.tsx at line 72 - order unresolved
    Note over S,U: Source contains call useId in internal/web/app/src/lib/advancedSettings.tsx at line 73 - order unresolved
    Note over S,U: Source contains call useAdvancedSettings in internal/web/app/src/lib/advancedSettings.tsx at line 74 - order unresolved
    Note over S,U: Source contains call cn in internal/web/app/src/lib/advancedSettings.tsx at line 76 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/lib/advancedSettings.tsx at line 78 - order unresolved
    Note over S,U: Source contains call getItem in internal/web/app/src/lib/advancedSettings.tsx at line 19 - order unresolved
    Note over S,U: Source contains call listener in internal/web/app/src/lib/advancedSettings.tsx at line 31 - order unresolved
    Note over S,U: Source contains call setItem in internal/web/app/src/lib/advancedSettings.tsx at line 45 - order unresolved
    Note over S,U: Source contains call listener in internal/web/app/src/lib/advancedSettings.tsx at line 50 - order unresolved
    Note over S,U: Source contains call add in internal/web/app/src/lib/advancedSettings.tsx at line 35 - order unresolved
    Note over S,U: Source contains call delete in internal/web/app/src/lib/advancedSettings.tsx at line 38 - order unresolved
    Note over S,U: Source contains call useSyncExternalStore in internal/web/app/src/lib/advancedSettings.tsx at line 54 - order unresolved
    Note over S,U: Source contains call useAdvancedSettings in internal/web/app/src/lib/advancedSettings.tsx at line 61 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/lib/advancedSettings.tsx at line 62 - order unresolved
    Note over S,U: Source contains call setKept in internal/web/app/src/lib/advancedSettings.tsx at line 63 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/Segmented.tsx at line 20 - order unresolved
    Note over S,U: Source contains call onChange in internal/web/app/src/areas/console/Segmented.tsx at line 26 - order unresolved
    Note over S,U: Source contains call useLocation in internal/web/app/src/components/chrome/SectionMenu.tsx at line 25 - order unresolved
    Note over S,U: Source contains call useId in internal/web/app/src/components/chrome/SectionMenu.tsx at line 26 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/components/chrome/SectionMenu.tsx at line 35 - order unresolved
    Note over S,U: Source contains call setOpenAt in internal/web/app/src/components/chrome/SectionMenu.tsx at line 39 - order unresolved
    Note over S,U: Source contains call focus in internal/web/app/src/components/chrome/SectionMenu.tsx at line 40 - order unresolved
    Note over S,U: Source contains call contains in internal/web/app/src/components/chrome/SectionMenu.tsx at line 43 - order unresolved
    Note over S,U: Source contains call setOpenAt in internal/web/app/src/components/chrome/SectionMenu.tsx at line 43 - order unresolved
```
