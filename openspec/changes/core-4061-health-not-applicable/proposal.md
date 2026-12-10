# One note for a library whose plugin runs no checks

## Ticket

CORE-4061

## Why

The console's Library health table prints "Not applicable" in every cell whose dimension does not
apply. For a library no plugin identifies, three of six cells repeat it, so the one real count (for
example Broken 1 with Trash broken) is hard to spot and the table is wider than it needs to be.

## What changes

- The dimensions every library has (Broken, Duplicates) come first, followed by the three that
  depend on a plugin scraper (Unmatched, Scrape failures, Missing artwork), then No scraper.
- When none of the three scraper dimensions applies to a library, the row shows one note spanning
  those columns: "No plugin identifies this library, so these checks do not apply". The aggregate
  row does the same when no library has them.
- Any other not-applicable cell shows an em dash that screen readers announce as "Not applicable",
  with one legend line under the table. On phones, where each library is a stacked card,
  not-applicable rows are left out.
- Counts and remediation buttons are unchanged and stay the only prominent content.
