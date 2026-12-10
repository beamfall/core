## MODIFIED Requirements

### Requirement: Remediation is offered only where it can help

The console SHALL show a dimension that does not apply as not applicable, with no drill-down and
no remediation buttons, and SHALL say that no plugin identifies the library when `no-scraper` is
non-zero. Whole-library remediation for a dimension that does not apply SHALL be refused.

#### Scenario: Plugin-less library in the console

- **WHEN** the owner opens library health for a library with no plugin
- **THEN** one note says no plugin identifies the library and that the unmatched, scrape-failure
  and missing-artwork checks do not apply, and no Fix match, Rescan or Fetch button is offered

## ADDED Requirements

### Requirement: Not-applicable cells stay quiet

When none of `unmatched`, `scrape-failure` and `missing-artwork` applies to a library, the console
SHALL show one note across those columns instead of a cell for each. Any other not-applicable cell
SHALL show an em dash whose accessible text is "Not applicable", explained once by a legend.

#### Scenario: No scraper dimension applies

- **WHEN** a library's counts carry none of `unmatched`, `scrape-failure` and `missing-artwork`
- **THEN** its row shows one note spanning those three columns and no "Not applicable" cell

#### Scenario: Single not-applicable dimension

- **WHEN** a library's plugin auto-identifies, so its counts carry no `no-scraper` key
- **THEN** the No scraper cell shows an em dash announced as "Not applicable" and a legend under
  the table explains the dash
