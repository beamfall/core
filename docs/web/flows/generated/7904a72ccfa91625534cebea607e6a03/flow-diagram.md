# Manage tags: tag tree, assign, bulk, trashed tags — flow-diagram

Source revision: f46bc60fb6d507edf2de0aa2b5fdd904126b0be5. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:a3e7b63e72224666c05bc986c9dadf3b -->
Static source inventory only; sequence and runtime ordering are unresolved\.

Source: internal/web/app/src/areas/manage/pages/TagsPage\.tsx:531; symbol: AssignSection; span SHA256: 5c8de97fe69eb0243a387088c2c4cbcce6bca2e7aa444e6e68a74e91e069e04e.

```mermaid
sequenceDiagram
    participant S as Static source
    participant U as Unresolved runtime
    Note over S,U: Lexical inventory only - no witnessed order
    Note over S: Flow 7904a72ccfa91625534cebea607e6a03
    Note over S,U: Source contains call useT at line 538 - order unresolved
    Note over S,U: Source contains call useState at line 540 - order unresolved
    Note over S,U: Source contains call useState at line 542 - order unresolved
    Note over S,U: Source contains call useState at line 543 - order unresolved
    Note over S,U: Source contains call useState at line 544 - order unresolved
    Note over S,U: Source contains call useRef at line 549 - order unresolved
    Note over S,U: Source contains call useT at line 693 - order unresolved
    Note over S,U: Source contains call useState at line 696 - order unresolved
    Note over S,U: Source contains call useState at line 699 - order unresolved
    Note over S,U: Source contains call useState at line 700 - order unresolved
    Note over S,U: Source contains call split at line 703 - order unresolved
    Note over S,U: Source contains call map at line 704 - order unresolved
    Note over S,U: Source contains call trim at line 704 - order unresolved
    Note over S,U: Source contains call filter at line 705 - order unresolved
    Note over S,U: Source contains call useT at line 135 - order unresolved
    Note over S,U: Source contains call useState at line 137 - order unresolved
    Note over S,U: Source contains call useState at line 138 - order unresolved
    Note over S,U: Source contains call useT at line 872 - order unresolved
    Note over S,U: Source contains call t at line 498 - order unresolved
    Note over S,U: Source contains call t at line 499 - order unresolved
    Note over S,U: Source contains call t at line 500 - order unresolved
    Note over S,U: Source contains call filter at line 71 - order unresolved
    Note over S,U: Source contains call get at line 75 - order unresolved
    Note over S,U: Source contains call push at line 76 - order unresolved
    Note over S,U: Source contains call set at line 77 - order unresolved
    Note over S,U: Source contains call Set at line 79 - order unresolved
    Note over S,U: Source contains call map at line 79 - order unresolved
    Note over S,U: Source contains call setEditing at line 238 - order unresolved
    Note over S,U: Source contains call setEditName at line 239 - order unresolved
    Note over S,U: Source contains call setEditParent at line 240 - order unresolved
    Note over S,U: Source contains call setEditFocus at line 241 - order unresolved
    Note over S,U: Source contains call useMemo at line 158 - order unresolved
    Note over S,U: Source contains call filter at line 158 - order unresolved
    Note over S,U: Source contains call useCallback at line 140 - order unresolved
    Note over S,U: Source contains call async at line 140 - order unresolved
    Note over S,U: Source contains call setError at line 141 - order unresolved
    Note over S,U: Source contains call setLoading at line 142 - order unresolved
    Note over S,U: Source contains call setTags at line 146 - order unresolved
    Note over S,U: Source contains call fetchTags at line 146 - order unresolved
    Note over S,U: Source contains call setError at line 148 - order unresolved
    Note over S,U: Source contains call t at line 148 - order unresolved
    Note over S,U: Source contains call setLoading at line 150 - order unresolved
    Note over S,U: Source contains call async at line 721 - order unresolved
    Note over S,U: Source contains call setError at line 722 - order unresolved
    Note over S,U: Source contains call setBusy at line 724 - order unresolved
    Note over S,U: Source contains call bulkAssignTags at line 726 - order unresolved
    Note over S,U: Source contains call setAffected at line 727 - order unresolved
    Note over S,U: Source contains call onChanged at line 728 - order unresolved
    Note over S,U: Source contains call setError at line 730 - order unresolved
    Note over S,U: Source contains call errorMessage at line 730 - order unresolved
    Note over S,U: Source contains call t at line 730 - order unresolved
    Note over S,U: Source contains call setBusy at line 732 - order unresolved
    Note over S,U: Source contains call async at line 581 - order unresolved
    Note over S,U: Source contains call run at line 584 - order unresolved
    Note over S,U: Source contains call assignTag at line 584 - order unresolved
    Note over S,U: Source contains call setAddTagID at line 584 - order unresolved
    Note over S,U: Source contains call async at line 444 - order unresolved
    Note over S,U: Source contains call onError at line 445 - order unresolved
    Note over S,U: Source contains call trim at line 446 - order unresolved
    Note over S,U: Source contains call setBusy at line 448 - order unresolved
    Note over S,U: Source contains call createTag at line 450 - order unresolved
    Note over S,U: Source contains call setName at line 451 - order unresolved
    Note over S,U: Source contains call setParentID at line 452 - order unresolved
    Note over S,U: Source contains call onChanged at line 453 - order unresolved
    Note over S,U: Source contains call onError at line 455 - order unresolved
    Note over S,U: Source contains call errorMessage at line 455 - order unresolved
    Note over S,U: Source contains call t at line 455 - order unresolved
    Note over S,U: Source contains call setBusy at line 457 - order unresolved
    Note over S,U: Source contains call async at line 260 - order unresolved
    Note over S,U: Source contains call onError at line 261 - order unresolved
    Note over S,U: Source contains call setBusy at line 262 - order unresolved
    Note over S,U: Source contains call deleteTag at line 264 - order unresolved
    Note over S,U: Source contains call onChanged at line 265 - order unresolved
    Note over S,U: Source contains call onError at line 267 - order unresolved
    Note over S,U: Source contains call errorMessage at line 267 - order unresolved
    Note over S,U: Source contains call t at line 267 - order unresolved
    Note over S,U: Source contains call setBusy at line 269 - order unresolved
    Note over S,U: Source contains call run at line 578 - order unresolved
    Note over S,U: Source contains call fetchTagAssignments at line 578 - order unresolved
    Note over S,U: Source contains call async at line 874 - order unresolved
    Note over S,U: Source contains call onError at line 875 - order unresolved
    Note over S,U: Source contains call restoreTag at line 877 - order unresolved
    Note over S,U: Source contains call onChanged at line 878 - order unresolved
    Note over S,U: Source contains call onError at line 880 - order unresolved
    Note over S,U: Source contains call t at line 880 - order unresolved
    Note over S,U: Source contains call async at line 244 - order unresolved
    Note over S,U: Source contains call onError at line 245 - order unresolved
    Note over S,U: Source contains call trim at line 246 - order unresolved
    Note over S,U: Source contains call setBusy at line 248 - order unresolved
    Note over S,U: Source contains call updateTag at line 250 - order unresolved
    Note over S,U: Source contains call setEditing at line 251 - order unresolved
    Note over S,U: Source contains call onChanged at line 252 - order unresolved
    Note over S,U: Source contains call onError at line 254 - order unresolved
    Note over S,U: Source contains call errorMessage at line 254 - order unresolved
    Note over S,U: Source contains call t at line 254 - order unresolved
    Note over S,U: Source contains call setBusy at line 256 - order unresolved
    Note over S,U: Source contains call run at line 589 - order unresolved
    Note over S,U: Source contains call unassignTag at line 589 - order unresolved
    Note over S,U: Source contains call useMemo at line 235 - order unresolved
    Note over S,U: Source contains call treeOrder at line 235 - order unresolved
    Note over S,U: Source contains call setAffected at line 708 - order unresolved
    Note over S,U: Source contains call setSelected at line 709 - order unresolved
    Note over S,U: Source contains call includes at line 709 - order unresolved
    Note over S,U: Source contains call filter at line 709 - order unresolved
    Note over S,U: Source contains call useMemo at line 159 - order unresolved
    Note over S,U: Source contains call filter at line 159 - order unresolved
    Note over S,U: Source contains call get at line 83 - order unresolved
    Note over S,U: Source contains call sort at line 83 - order unresolved
    Note over S,U: Source contains call localeCompare at line 83 - order unresolved
    Note over S,U: Source contains call has at line 85 - order unresolved
    Note over S,U: Source contains call add at line 86 - order unresolved
    Note over S,U: Source contains call push at line 87 - order unresolved
    Note over S,U: Source contains call visit at line 88 - order unresolved
    Note over S,U: Source contains call min at line 88 - order unresolved
```
