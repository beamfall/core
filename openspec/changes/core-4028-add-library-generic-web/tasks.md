## 1. Step 1

- [ ] 1.1 Read `libraryTypes`; render grouped, described cards; error with retry; Continue disabled
  when nothing is selectable.

## 2. Step 2

- [ ] 2.1 Folder picker bounded by the declared range.
- [ ] 2.2 One renderer per field type; secret inputs write-only; url-list validation with field
  error, focus and `aria-describedby`.
- [ ] 2.3 Submit typed `createLibrary`; show refusals on fields; partial feed failure bound to the
  created Library with retry of refused values.

## 3. Cleanup and checks

- [ ] 3.1 Remove the hard-coded type tables, per-type strings and bespoke setup forms.
- [ ] 3.2 Vitest per renderer and for the flow; tsc and lint; screenshots of folder, feed and
  provider setup.
