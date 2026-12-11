# Tasks (CORE-2983)

## 1. Specification and ratification

- [x] 1.1 Ratify ADR-0245 amending ADR-0003, ADR-0014, and ADR-0043 with reciprocal index edges
- [x] 1.2 Author OpenSpec proposal, spec delta, and task checklist for `date-histogram`, `index-rail`, and `map`
- [x] 1.3 Validate OpenSpec change strictly (`openspec validate --all --strict`)

## 2. Downstream implementation handoff (tracked in separate tickets)

- [x] 2.1a Library browse date histogram and seek (CORE-2984)
- [ ] 2.1b Declare `date-histogram` Source and `indexRail` Section hint in `plugin-sdk` and bundle validation
- [x] 2.2a Web date rail (CORE-2985)
- [ ] 2.2b tvOS date rail
- [ ] 2.3 Implement `map` Source spatial clustering and offline basemap post-1.0 (CORE-2994)

## 3. Gate and archive

- [ ] 3.1 Run `make gate` on the landing head (orchestrator)
- [ ] 3.2 Run `openspec archive core-2983-source-histogram-index-rail-map` after landing
