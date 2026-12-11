# Console plugins: standing, lifecycle, config editor, provider keys — flow-diagram

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:5629adbba4881389c5b286a922a7c260 -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/console/sections/Plugins\.tsx:1368; symbol: ActionRow; span SHA256: 2a20e7df7d8ac823ea677063b20d2017cc11d6c03e2b7774889185c0c031b315.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow c7ebc2bb83d1a8f9f1bf2a9513e8f78e
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1381 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1382 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1383 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1384 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1147 - order unresolved
    Note over S,U: Source contains call displayString in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1148 - order unresolved
    Note over S,U: Source contains call displayString in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1149 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1152 - order unresolved
    Note over S,U: Source contains call String in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1152 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1154 - order unresolved
    Note over S,U: Source contains call String in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1154 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1156 - order unresolved
    Note over S,U: Source contains call String in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1156 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1160 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1162 - order unresolved
    Note over S,U: Source contains call join in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1163 - order unresolved
    Note over S,U: Source contains call onChange in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1171 - order unresolved
    Note over S,U: Source contains call onChange in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1182 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1185 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1189 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1191 - order unresolved
    Note over S,U: Source contains call displayString in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1193 - order unresolved
    Note over S,U: Source contains call onChange in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1216 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1229 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1234 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1243 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1259 - order unresolved
    Note over S,U: Source contains call displayString in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1264 - order unresolved
    Note over S,U: Source contains call displayString in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1269 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1274 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/sections/Plugins.tsx at line 447 - order unresolved
    Note over S,U: Source contains call useShowAdvanced in internal/web/app/src/areas/console/sections/Plugins.tsx at line 448 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Plugins.tsx at line 449 - order unresolved
    Note over S,U: Source contains call displayString in internal/web/app/src/areas/console/sections/Plugins.tsx at line 450 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/sections/Plugins.tsx at line 759 - order unresolved
    Note over S,U: Source contains call some in internal/web/app/src/areas/console/sections/Plugins.tsx at line 761 - order unresolved
    Note over S,U: Source contains call includes in internal/web/app/src/areas/console/sections/Plugins.tsx at line 761 - order unresolved
    Note over S,U: Source contains call some in internal/web/app/src/areas/console/sections/Plugins.tsx at line 762 - order unresolved
    Note over S,U: Source contains call includes in internal/web/app/src/areas/console/sections/Plugins.tsx at line 762 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Plugins.tsx at line 764 - order unresolved
    Note over S,U: Source contains call startsWith in internal/web/app/src/areas/console/sections/Plugins.tsx at line 766 - order unresolved
    Note over S,U: Source contains call slice in internal/web/app/src/areas/console/sections/Plugins.tsx at line 767 - order unresolved
    Note over S,U: Source contains call some in internal/web/app/src/areas/console/sections/Plugins.tsx at line 770 - order unresolved
    Note over S,U: Source contains call startsWith in internal/web/app/src/areas/console/sections/Plugins.tsx at line 774 - order unresolved
    Note over S,U: Source contains call slice in internal/web/app/src/areas/console/sections/Plugins.tsx at line 775 - order unresolved
    Note over S,U: Source contains call some in internal/web/app/src/areas/console/sections/Plugins.tsx at line 778 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Plugins.tsx at line 792 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Plugins.tsx at line 793 - order unresolved
    Note over S,U: Source contains call useEffect in internal/web/app/src/areas/console/sections/Plugins.tsx at line 795 - order unresolved
    Note over S,U: Source contains call setScopedResult in internal/web/app/src/areas/console/sections/Plugins.tsx at line 797 - order unresolved
    Note over S,U: Source contains call setScopeLoading in internal/web/app/src/areas/console/sections/Plugins.tsx at line 798 - order unresolved
    Note over S,U: Source contains call setScopeLoadFailed in internal/web/app/src/areas/console/sections/Plugins.tsx at line 799 - order unresolved
    Note over S,U: Source contains call AbortController in internal/web/app/src/areas/console/sections/Plugins.tsx at line 803 - order unresolved
    Note over S,U: Source contains call setScopeLoading in internal/web/app/src/areas/console/sections/Plugins.tsx at line 804 - order unresolved
    Note over S,U: Source contains call setScopeLoadFailed in internal/web/app/src/areas/console/sections/Plugins.tsx at line 805 - order unresolved
    Note over S,U: Source contains call fetchPluginConfig in internal/web/app/src/areas/console/sections/Plugins.tsx at line 806 - order unresolved
    Note over S,U: Source contains call then in internal/web/app/src/areas/console/sections/Plugins.tsx at line 807 - order unresolved
    Note over S,U: Source contains call setScopedResult in internal/web/app/src/areas/console/sections/Plugins.tsx at line 809 - order unresolved
    Note over S,U: Source contains call setScopeLoading in internal/web/app/src/areas/console/sections/Plugins.tsx at line 810 - order unresolved
    Note over S,U: Source contains call setScopeLoadFailed in internal/web/app/src/areas/console/sections/Plugins.tsx at line 811 - order unresolved
    Note over S,U: Source contains call catch in internal/web/app/src/areas/console/sections/Plugins.tsx at line 814 - order unresolved
    Note over S,U: Source contains call setScopedResult in internal/web/app/src/areas/console/sections/Plugins.tsx at line 816 - order unresolved
    Note over S,U: Source contains call setScopeLoading in internal/web/app/src/areas/console/sections/Plugins.tsx at line 817 - order unresolved
    Note over S,U: Source contains call setScopeLoadFailed in internal/web/app/src/areas/console/sections/Plugins.tsx at line 818 - order unresolved
    Note over S,U: Source contains call abort in internal/web/app/src/areas/console/sections/Plugins.tsx at line 821 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/sections/Plugins.tsx at line 589 - order unresolved
    Note over S,U: Source contains call useShowAdvanced in internal/web/app/src/areas/console/sections/Plugins.tsx at line 590 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/Plugins.tsx at line 621 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/sections/Plugins.tsx at line 624 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/Plugins.tsx at line 635 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/sections/Plugins.tsx at line 638 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/Plugins.tsx at line 649 - order unresolved
    Note over S,U: Source contains call map in internal/web/app/src/areas/console/sections/Plugins.tsx at line 652 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/sections/Plugins.tsx at line 685 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Plugins.tsx at line 686 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/sections/Plugins.tsx at line 687 - order unresolved
    Note over S,U: Source contains call displayString in internal/web/app/src/areas/console/sections/Plugins.tsx at line 688 - order unresolved
    Note over S,U: Source contains call isBeamfallAppStoreHost in internal/web/app/src/areas/console/sections/Plugins.tsx at line 216 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/sections/Plugins.tsx at line 220 - order unresolved
    Note over S,U: Source contains call useDisplayLocale in internal/web/app/src/areas/console/sections/Plugins.tsx at line 221 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/sections/Plugins.tsx at line 223 - order unresolved
    Note over S,U: Source contains call fetchConsoleConfigWithStanding in internal/web/app/src/areas/console/sections/Plugins.tsx at line 224 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/sections/Plugins.tsx at line 227 - order unresolved
    Note over S,U: Source contains call useAsync in internal/web/app/src/areas/console/sections/Plugins.tsx at line 228 - order unresolved
    Note over S,U: Source contains call useMemo in internal/web/app/src/areas/console/sections/Plugins.tsx at line 229 - order unresolved
    Note over S,U: Source contains call filter in internal/web/app/src/areas/console/sections/Plugins.tsx at line 230 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/ProviderKeys.tsx at line 61 - order unresolved
    Note over S,U: Source contains call useProviderKeyFieldLabel in internal/web/app/src/areas/console/ProviderKeys.tsx at line 62 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/ProviderKeys.tsx at line 63 - order unresolved
    Note over S,U: Source contains call useState in internal/web/app/src/areas/console/ProviderKeys.tsx at line 64 - order unresolved
    Note over S,U: Source contains call useId in internal/web/app/src/areas/console/ProviderKeys.tsx at line 70 - order unresolved
    Note over S,U: Source contains call displayString in internal/web/app/src/areas/console/sections/Plugins.tsx at line 1290 - order unresolved
    Note over S,U: Source contains call useT in internal/web/app/src/areas/console/ProviderKeys.tsx at line 45 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/ProviderKeys.tsx at line 47 - order unresolved
    Note over S,U: Source contains call t in internal/web/app/src/areas/console/sections/Plugins.tsx at line 144 - order unresolved
    Note over S,U: Source contains call setActionFailed in internal/web/app/src/areas/console/sections/Plugins.tsx at line 299 - order unresolved
    Note over S,U: Source contains call action in internal/web/app/src/areas/console/sections/Plugins.tsx at line 301 - order unresolved
    Note over S,U: Source contains call refresh in internal/web/app/src/areas/console/sections/Plugins.tsx at line 302 - order unresolved
    Note over S,U: Source contains call setActionFailed in internal/web/app/src/areas/console/sections/Plugins.tsx at line 305 - order unresolved
    Note over S,U: Source contains call useMemo in internal/web/app/src/areas/console/sections/Plugins.tsx at line 830 - order unresolved
    Note over S,U: Source contains call fieldValues in internal/web/app/src/areas/console/sections/Plugins.tsx at line 830 - order unresolved
    Note over S,U: Source contains call useMemo in internal/web/app/src/areas/console/sections/Plugins.tsx at line 451 - order unresolved
    Note over S,U: Source contains call groupProviderKeys in internal/web/app/src/areas/console/sections/Plugins.tsx at line 451 - order unresolved
    Note over S,U: Source contains call keys in internal/web/app/src/areas/console/sections/Plugins.tsx at line 311 - order unresolved
    Note over S,U: Source contains call graphql in internal/web/app/src/areas/console/sections/Plugins.tsx at line 313 - order unresolved
    Note over S,U: Source contains call graphql in internal/web/app/src/areas/console/sections/Plugins.tsx at line 318 - order unresolved
    Note over S,U: Source contains call refresh in internal/web/app/src/areas/console/sections/Plugins.tsx at line 323 - order unresolved
    Note over S,U: Source contains call trim in internal/web/app/src/areas/console/sections/Plugins.tsx at line 892 - order unresolved
    Note over S,U: Source contains call trim in internal/web/app/src/areas/console/sections/Plugins.tsx at line 893 - order unresolved
    Note over S,U: Source contains call setSaved in internal/web/app/src/areas/console/sections/Plugins.tsx at line 897 - order unresolved
    Note over S,U: Source contains call setFailed in internal/web/app/src/areas/console/sections/Plugins.tsx at line 898 - order unresolved
    Note over S,U: Source contains call push in internal/web/app/src/areas/console/sections/Plugins.tsx at line 901 - order unresolved
    Note over S,U: Source contains call Number in internal/web/app/src/areas/console/sections/Plugins.tsx at line 909 - order unresolved
    Note over S,U: Source contains call isFinite in internal/web/app/src/areas/console/sections/Plugins.tsx at line 911 - order unresolved
    Note over S,U: Source contains call setSaved in internal/web/app/src/areas/console/sections/Plugins.tsx at line 915 - order unresolved
    Note over S,U: Source contains call setFailed in internal/web/app/src/areas/console/sections/Plugins.tsx at line 916 - order unresolved
    Note over S,U: Source contains call setSaved in internal/web/app/src/areas/console/sections/Plugins.tsx at line 923 - order unresolved
    Note over S,U: Source contains call setFailed in internal/web/app/src/areas/console/sections/Plugins.tsx at line 924 - order unresolved
    Note over S,U: Source contains call RegExp in internal/web/app/src/areas/console/sections/Plugins.tsx at line 929 - order unresolved
    Note over S,U: Source contains call test in internal/web/app/src/areas/console/sections/Plugins.tsx at line 929 - order unresolved
    Note over S,U: Source contains call setSaved in internal/web/app/src/areas/console/sections/Plugins.tsx at line 930 - order unresolved
    Note over S,U: Source contains call setFailed in internal/web/app/src/areas/console/sections/Plugins.tsx at line 931 - order unresolved
    Note over S,U: Source contains call setSaved in internal/web/app/src/areas/console/sections/Plugins.tsx at line 935 - order unresolved
    Note over S,U: Source contains call setFailed in internal/web/app/src/areas/console/sections/Plugins.tsx at line 936 - order unresolved
    Note over S,U: Source contains call setBusy in internal/web/app/src/areas/console/sections/Plugins.tsx at line 942 - order unresolved
    Note over S,U: Source contains call setSaved in internal/web/app/src/areas/console/sections/Plugins.tsx at line 943 - order unresolved
    Note over S,U: Source contains call setFailed in internal/web/app/src/areas/console/sections/Plugins.tsx at line 944 - order unresolved
    Note over S,U: Source contains call onSave in internal/web/app/src/areas/console/sections/Plugins.tsx at line 947 - order unresolved
    Note over S,U: Source contains call refreshScopedView in internal/web/app/src/areas/console/sections/Plugins.tsx at line 948 - order unresolved
    Note over S,U: Source contains call onSave in internal/web/app/src/areas/console/sections/Plugins.tsx at line 950 - order unresolved
    Note over S,U: Source contains call setSaved in internal/web/app/src/areas/console/sections/Plugins.tsx at line 952 - order unresolved
    Note over S,U: Source contains call setFailed in internal/web/app/src/areas/console/sections/Plugins.tsx at line 954 - order unresolved
    Note over S,U: Source contains call setBusy in internal/web/app/src/areas/console/sections/Plugins.tsx at line 956 - order unresolved
    Note over S,U: Source contains call publishMutation in internal/web/app/src/areas/console/sections/Plugins.tsx at line 267 - order unresolved
    Note over S,U: Source contains call setPluginActive in internal/web/app/src/areas/console/sections/Plugins.tsx at line 267 - order unresolved
```
