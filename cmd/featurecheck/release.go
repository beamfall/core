package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// releaseReportSchemaVersion versions the JSON document `-json` writes. Bump
// it only for a change a tracker reading the document cannot ignore.
const releaseReportSchemaVersion = 1

// Release cell statuses. A cell is unassessable when its target root is
// absent, so nothing could have proven it; the release gate counts it as unproven.
const (
	cellProven       = "proven"
	cellMissing      = "missing"
	cellUnassessable = "unassessable"
)

// releaseCell is one (feature x surface) cell targeted at or before the
// release. Ticket is empty when the registry names none.
type releaseCell struct {
	Feature string `json:"feature"`
	Area    string `json:"area"`
	Surface string `json:"surface"`
	Release string `json:"release"`
	Status  string `json:"status"`
	Ticket  string `json:"ticket"`
}

// releaseSurface totals one surface's cells. Missing counts every unproven
// cell, unassessable ones included, and equals MissingTicketed +
// MissingUnticketed.
type releaseSurface struct {
	Surface           string `json:"surface"`
	Assessable        bool   `json:"assessable"`
	Targeted          int    `json:"targeted"`
	Proven            int    `json:"proven"`
	Missing           int    `json:"missing"`
	MissingTicketed   int    `json:"missingTicketed"`
	MissingUnticketed int    `json:"missingUnticketed"`
}

// releaseReport is the `-json` document: every surface in registry order, and
// every targeted cell sorted by surface, area and feature.
type releaseReport struct {
	SchemaVersion int              `json:"schemaVersion"`
	Release       string           `json:"release"`
	Generated     string           `json:"generated"`
	Surfaces      []releaseSurface `json:"surfaces"`
	Cells         []releaseCell    `json:"cells"`
}

// buildReleaseReport classifies every cell whose release is at or before the
// given version. It lists every surface, including those with no such cell,
// so a tracker shows each device.
func buildReleaseReport(release string, targets []string, features []feature, assessable map[string]bool, covered map[string]map[string]bool) releaseReport {
	report := releaseReport{SchemaVersion: releaseReportSchemaVersion, Release: release, Cells: []releaseCell{}}
	rows := map[string]*releaseSurface{}
	for _, surface := range targets {
		if surface == serverTarget {
			continue
		}
		report.Surfaces = append(report.Surfaces, releaseSurface{Surface: surface, Assessable: assessable[surface]})
	}
	for i := range report.Surfaces {
		rows[report.Surfaces[i].Surface] = &report.Surfaces[i]
	}
	order := map[string]int{}
	for i, surface := range targets {
		order[surface] = i
	}
	for _, f := range features {
		for _, surface := range targets {
			first, ok := f.release[surface]
			if !ok || compareVersions(first, release) > 0 {
				continue
			}
			cell := releaseCell{Feature: f.id, Area: f.area, Surface: surface, Release: first, Ticket: f.tickets[surface]}
			row := rows[surface]
			row.Targeted++
			switch {
			case !assessable[surface]:
				cell.Status = cellUnassessable
			case covered[surface][f.id]:
				cell.Status = cellProven
				row.Proven++
			default:
				cell.Status = cellMissing
			}
			if cell.Status != cellProven {
				row.Missing++
				if cell.Ticket == "" {
					row.MissingUnticketed++
				} else {
					row.MissingTicketed++
				}
			}
			report.Cells = append(report.Cells, cell)
		}
	}
	sort.Slice(report.Cells, func(i, j int) bool {
		a, b := report.Cells[i], report.Cells[j]
		if a.Surface != b.Surface {
			return order[a.Surface] < order[b.Surface]
		}
		if a.Area != b.Area {
			return a.Area < b.Area
		}
		return a.Feature < b.Feature
	})
	return report
}

// failures lists every unproven cell in the form the strict release gate
// prints. An absent target root cannot prove anything, so the gate is
// fail-closed.
func (r releaseReport) failures() []string {
	var failures []string
	for _, cell := range r.Cells {
		switch cell.Status {
		case cellUnassessable:
			failures = append(failures, fmt.Sprintf("%s @ %s (release %s; target root absent)", cell.Feature, cell.Surface, cell.Release))
		case cellMissing:
			failures = append(failures, fmt.Sprintf("%s @ %s (release %s)", cell.Feature, cell.Surface, cell.Release))
		}
	}
	sort.Strings(failures)
	return failures
}

func (r releaseReport) surface(name string) releaseSurface {
	for _, row := range r.Surfaces {
		if row.Surface == name {
			return row
		}
	}
	return releaseSurface{Surface: name}
}

// printReleaseReport writes the human progress report: totals per surface,
// then the missing cells grouped by surface and area with their tickets.
func printReleaseReport(w io.Writer, r releaseReport) {
	var targeted, proven, ticketed, unticketed int
	for _, row := range r.Surfaces {
		targeted += row.Targeted
		proven += row.Proven
		ticketed += row.MissingTicketed
		unticketed += row.MissingUnticketed
	}
	fmt.Fprintf(w, "release %s feature progress: %d cell(s) targeted, %d proven, %d missing with a ticket, %d missing with no ticket\n\n",
		r.Release, targeted, proven, ticketed, unticketed)
	fmt.Fprintln(w, "PER-SURFACE:")
	for _, row := range r.Surfaces {
		state := ""
		if !row.Assessable {
			state = " (unassessable)"
		}
		fmt.Fprintf(w, "  %s%s: targeted=%d proven=%d missing-with-ticket=%d missing-no-ticket=%d\n",
			row.Surface, state, row.Targeted, row.Proven, row.MissingTicketed, row.MissingUnticketed)
	}
	fmt.Fprintln(w)

	var missing []releaseCell
	width := 0
	for _, cell := range r.Cells {
		if cell.Status == cellProven {
			continue
		}
		missing = append(missing, cell)
		width = max(width, len(cell.Feature))
	}
	fmt.Fprintf(w, "MISSING (%d cell(s), by surface/area):\n", len(missing))
	group := ""
	for i, cell := range missing {
		key := cell.Surface + "/" + cell.Area
		if key != group {
			group = key
			n := 0
			for _, other := range missing[i:] {
				if other.Surface+"/"+other.Area != key {
					break
				}
				n++
			}
			fmt.Fprintf(w, "  %s (%d):\n", key, n)
		}
		ticket := cell.Ticket
		if ticket == "" {
			ticket = "no ticket"
		}
		note := ""
		if cell.Status == cellUnassessable {
			note = " [target root absent]"
		}
		fmt.Fprintf(w, "    %-*s  %s%s\n", width, cell.Feature, ticket, note)
	}
}

// writeReleaseJSON writes the report as indented JSON with a trailing newline.
func writeReleaseJSON(w io.Writer, r releaseReport) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(r); err != nil {
		return err
	}
	_, err := w.Write(buf.Bytes())
	return err
}

// releaseRatchet is the optional `release` section of the coverage ratchet.
// Version names the release the numbers describe; each surface has a floor of
// proven cells and a ceiling on missing cells with no ticket. A surface with
// release cells and no entry has floor 0 and ceiling 0.
type releaseRatchet struct {
	Version  string                           `json:"version"`
	Surfaces map[string]releaseRatchetSurface `json:"surfaces"`
}

type releaseRatchetSurface struct {
	MinProven            int `json:"minProven"`
	MaxUnticketedMissing int `json:"maxUnticketedMissing"`
}

// checkReleaseRatchet returns the release ratchet failures. The floor is
// skipped for a surface whose target root is absent, like the other floors;
// the ceiling still applies because tickets live in the registry.
func checkReleaseRatchet(section releaseRatchet, targets []string, progress func(string) releaseReport, stdout io.Writer) []string {
	if !releaseRE.MatchString(section.Version) {
		return []string{fmt.Sprintf("release ratchet version %q is not a version (want X.Y or X.Y.Z)", section.Version)}
	}
	known := map[string]bool{}
	for _, tgt := range targets {
		known[tgt] = true
	}
	var failures []string
	for _, surface := range sortedSurfaceKeys(section.Surfaces) {
		entry := section.Surfaces[surface]
		switch {
		case surface == serverTarget || !known[surface]:
			failures = append(failures, fmt.Sprintf("release ratchet surface %q is not a registry surface", surface))
		case entry.MinProven < 0:
			failures = append(failures, fmt.Sprintf("release ratchet %s minProven is negative", surface))
		case entry.MaxUnticketedMissing < 0:
			failures = append(failures, fmt.Sprintf("release ratchet %s maxUnticketedMissing is negative", surface))
		}
	}
	if len(failures) > 0 {
		return failures
	}
	report := progress(section.Version)
	for _, row := range report.Surfaces {
		entry, recorded := section.Surfaces[row.Surface]
		if row.Targeted == 0 && !recorded {
			continue
		}
		label := "release " + section.Version + " " + row.Surface
		if !row.Assessable {
			// Without the target's tests every cell reads unproven, so neither
			// the floor nor the unticketed ceiling can be judged here. The
			// binding run is a full checkout.
			fmt.Fprintf(stdout, "RATCHET skip %s: target root absent\n", label)
			continue
		}
		if row.Proven < entry.MinProven {
			failures = append(failures, fmt.Sprintf("%s proven=%d below ratchet minProven=%d", label, row.Proven, entry.MinProven))
		} else {
			fmt.Fprintf(stdout, "RATCHET ok %s: proven=%d minProven=%d\n", label, row.Proven, entry.MinProven)
		}
		if row.MissingUnticketed > entry.MaxUnticketedMissing {
			failures = append(failures, fmt.Sprintf("%s missing-no-ticket=%d above ratchet maxUnticketedMissing=%d", label, row.MissingUnticketed, entry.MaxUnticketedMissing))
		} else {
			fmt.Fprintf(stdout, "RATCHET ok %s: missing-no-ticket=%d maxUnticketedMissing=%d\n", label, row.MissingUnticketed, entry.MaxUnticketedMissing)
		}
	}
	return failures
}

// recordReleaseRatchet rewrites the `release` section of the ratchet file from
// the measured counts. It refuses while a surface with release cells is
// unassessable, because its proven count would be recorded as zero.
func recordReleaseRatchet(path string, targets []string, report releaseReport) error {
	var blocked []string
	for _, row := range report.Surfaces {
		if row.Targeted > 0 && !row.Assessable {
			blocked = append(blocked, row.Surface)
		}
	}
	if len(blocked) > 0 {
		return fmt.Errorf("refusing to record release %s ratchet: target root absent for %s; check out the sibling repo(s) first", report.Release, strings.Join(blocked, ", "))
	}
	path = filepath.Clean(path)
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("reading ratchet: %w", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading ratchet: %w", err)
	}
	var ratchet ratchetFile
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields() // recording rewrites the file, so it must not drop fields it does not know
	if err := decoder.Decode(&ratchet); err != nil {
		return fmt.Errorf("parsing ratchet: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("parsing ratchet: unexpected data after the JSON document")
	}
	if ratchet.SchemaVersion != 1 {
		return fmt.Errorf("ratchet schemaVersion must be 1, got %d", ratchet.SchemaVersion)
	}
	if len(ratchet.Targets) == 0 {
		return errors.New("ratchet has no targets")
	}
	section := releaseRatchet{Version: report.Release, Surfaces: map[string]releaseRatchetSurface{}}
	for _, row := range report.Surfaces {
		section.Surfaces[row.Surface] = releaseRatchetSurface{MinProven: row.Proven, MaxUnticketedMissing: row.MissingUnticketed}
	}
	ratchet.Release = &section
	formatted, err := formatRatchetFile(ratchet, targets)
	if err != nil {
		return err
	}
	return os.WriteFile(path, formatted, info.Mode().Perm())
}

// formatRatchetFile renders the ratchet in the committed layout: one line per
// target and per release surface, targets in registry order.
func formatRatchetFile(ratchet ratchetFile, targets []string) ([]byte, error) {
	known := map[string]bool{}
	for _, tgt := range targets {
		known[tgt] = true
	}
	for tgt := range ratchet.Targets {
		if !known[tgt] {
			return nil, fmt.Errorf("ratchet target %q is not a registry target", tgt)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "{\n  \"schemaVersion\": %d,\n  \"targets\": {\n", ratchet.SchemaVersion)
	var lines []string
	for _, tgt := range targets {
		entry, ok := ratchet.Targets[tgt]
		if !ok {
			continue
		}
		fields := []string{fmt.Sprintf("\"minProven\": %d", entry.MinProven)}
		if entry.MaxUndecided != nil {
			fields = append(fields, fmt.Sprintf("\"maxUndecided\": %d", *entry.MaxUndecided))
		}
		if entry.MaxUnticketed != nil {
			fields = append(fields, fmt.Sprintf("\"maxUnticketed\": %d", *entry.MaxUnticketed))
		}
		lines = append(lines, fmt.Sprintf("    %q: { %s }", tgt, strings.Join(fields, ", ")))
	}
	b.WriteString(strings.Join(lines, ",\n"))
	b.WriteString("\n  }")
	if ratchet.MaxUnmappedFields != nil {
		fmt.Fprintf(&b, ",\n  \"maxUnmappedFields\": %d", *ratchet.MaxUnmappedFields)
	}
	if section := ratchet.Release; section != nil {
		fmt.Fprintf(&b, ",\n  \"release\": {\n    \"version\": %q,\n    \"surfaces\": {\n", section.Version)
		lines = lines[:0]
		for _, tgt := range targets {
			entry, ok := section.Surfaces[tgt]
			if !ok {
				continue
			}
			lines = append(lines, fmt.Sprintf("      %q: { \"minProven\": %d, \"maxUnticketedMissing\": %d }", tgt, entry.MinProven, entry.MaxUnticketedMissing))
		}
		b.WriteString(strings.Join(lines, ",\n"))
		b.WriteString("\n    }\n  }")
	}
	b.WriteString("\n}\n")
	return []byte(b.String()), nil
}

func sortedSurfaceKeys(m map[string]releaseRatchetSurface) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// stamped returns the report with its generated time set, UTC to the second.
func stamped(r releaseReport, now func() time.Time) releaseReport {
	if now == nil {
		now = time.Now
	}
	r.Generated = now().UTC().Format(time.RFC3339)
	return r
}
