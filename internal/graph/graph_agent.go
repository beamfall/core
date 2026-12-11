package graph

// Agent API reads (CORE-2096, CORE-2097). agentCatalog lets an agent discover
// every top-level field and which credentials may run it, derived from the
// dispatcher registries so it can never drift from what execute() enforces.
// diagnosticsBundle gives an operator's agent the build, runtime statistics,
// filtered log lines and bounded text profiles in one read, without shell
// access to the host. Neither adds a route: both live on /api/graphql.

import (
	"context"
	"fmt"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/graphshape"
	"github.com/beamfall/core/internal/store"
)

// processStart approximates server start for diagnosticsBundle uptime: the
// graph package is initialised during process start-up.
var processStart = time.Now()

// agentCatalogGuide is the short orientation every catalog read carries.
const agentCatalogGuide = `Beamfall GraphQL for agents.
POST /api/graphql with {"query": "...", "variables": {...}} and "Authorization: Bearer <token>".
Mint a token offline with the server stopped: beamfall token create --name <n> --access cli|diagnostics|agent --expires 30d (an agent token needs --expires, at most 90 days).
Tiers: cli runs the operator CLI fields; diagnostics also runs every admin read plus jobCancel and jobRetry; agent also runs admin mutations except minting credentials and transferring ownership.
The server setting BEAMFALL_AGENT_ACCESS (or --agent-access) caps the tiers it accepts: off (the default) accepts only cli tokens and hides agentCatalog and diagnosticsBundle; diagnostics also accepts diagnostics tokens; agent accepts every tier. A token above the cap is refused with a message naming the setting. Each field's tokenTiers lists only the tiers this server accepts.
A token has no Profile: a Library it creates with createLibrary is granted to the server owner's Profile.
Each field below lists its kind, whether it needs an Admin Session, the token tiers that may run it, its arguments and its top-level result fields. Each argument reads "name: kind", marked optional when the field runs without it; an empty list means the field takes none. Select result fields in braces, for example: query { jobs { id status } }.
A refused field answers "admin session required". Every response carries an X-Beamfall-Request-Id header; pass it to serverLogs(requestId: ...) or diagnosticsBundle to find the matching log lines.
Debug: serverLogs(limit, contains, level, requestId) and diagnosticsBundle(limit, contains, level, requestId). diagnosticsBundle(profiles: ["goroutine","heap","allocs","block","mutex","threadcreate"]) also needs the server setting BEAMFALL_AGENT_ALLOW_PROFILES=true (or --agent-allow-profiles).`

// AgentCatalogInfo is the agentCatalog read on the wire.
type AgentCatalogInfo struct {
	Guide  string              `json:"guide"`
	Fields []AgentCatalogField `json:"fields"`
}

// AgentCatalogField describes one top-level GraphQL field.
type AgentCatalogField struct {
	Name         string   `json:"name"`
	Kind         string   `json:"kind"`
	AdminSession bool     `json:"adminSession"`
	ManagerRole  bool     `json:"managerRole"`
	TokenTiers   []string `json:"tokenTiers"`
	// ArgumentsKnown is false when the server has no argument metadata for the
	// field: Arguments is then empty because it is unknown, not because the
	// field takes none.
	ArgumentsKnown bool     `json:"argumentsKnown"`
	Arguments      []string `json:"arguments"`
	ResultFields   []string `json:"resultFields"`
}

var tokenTiers = []store.APITokenAccess{store.APITokenAccessCLI, store.APITokenAccessDiagnostics, store.APITokenAccessAgent}

// agentCatalog lists every registered field. A token tier appears on a field
// only when the server's agent access ceiling admits that tier (CORE-4044), so
// the catalog never advertises a credential this server would refuse.
func agentCatalog(access auth.AgentAccess, allowProfiles bool) AgentCatalogInfo {
	fields := make([]AgentCatalogField, 0, len(fieldHandlerRegistry))
	for name, handler := range fieldHandlerRegistry {
		entry := AgentCatalogField{
			Name:           handler.wireName,
			Kind:           "query",
			AdminSession:   handler.roleGate&roleAdmin != 0,
			ManagerRole:    handler.roleGate&roleManager != 0,
			TokenTiers:     []string{},
			Arguments:      catalogArguments(name),
			ArgumentsKnown: catalogArgumentsKnown(name),
			ResultFields:   catalogResultFields(name),
		}
		if handler.kind == fieldMutation {
			entry.Kind = "mutation"
		}
		for _, tier := range tokenTiers {
			if !access.Permits(tier) {
				continue
			}
			if !entry.AdminSession || tokenTierAllows(tier, name) {
				entry.TokenTiers = append(entry.TokenTiers, string(tier))
			}
		}
		fields = append(fields, entry)
	}
	slices.SortFunc(fields, func(a, b AgentCatalogField) int { return strings.Compare(a.Name, b.Name) })
	guide := agentCatalogGuide + fmt.Sprintf("\nThis server: agent access %s; diagnostics profiles %s.", access, onOff(allowProfiles))
	return AgentCatalogInfo{Guide: guide, Fields: fields}
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// catalogArgumentsKnown reports whether fieldArgumentRegistry describes field.
// The conformance test keeps the registry in step with fieldHandlerRegistry,
// so every dispatched field reports true.
func catalogArgumentsKnown(field string) bool {
	_, ok := fieldArgumentRegistry[field]
	return ok
}

func catalogArguments(field string) []string {
	args := fieldArgumentRegistry[field]
	out := make([]string, 0, len(args))
	for _, arg := range args {
		text := arg.Name + ": " + arg.Kind
		forms := slices.Clone(arg.Enum)
		for _, prefix := range arg.Prefixes {
			forms = append(forms, prefix+"<name>")
		}
		if len(forms) > 0 {
			text += " (" + strings.Join(forms, "|") + ")"
		}
		if arg.Optional {
			text += " optional"
		}
		out = append(out, text)
	}
	return out
}

func catalogResultFields(field string) []string {
	result, ok := resultTypes[field]
	if !ok {
		return []string{}
	}
	shape := graphshape.Shape(result)
	out := make([]string, 0, len(shape.Children))
	for _, child := range shape.Children {
		out = append(out, child.Name)
	}
	return out
}

// serverLogFilter is the optional contains/level/requestId filter shared by
// serverLogs and diagnosticsBundle. Lines are kept in the slog text form
// (`level=INFO`, `requestID=...`).
type serverLogFilter struct {
	contains  string
	level     string
	requestID string
}

func serverLogFilterFrom(req request) serverLogFilter {
	return serverLogFilter{
		contains:  stringVar(req, "contains"),
		level:     strings.ToUpper(trimmedVariable(req, "level")),
		requestID: trimmedVariable(req, "requestId"),
	}
}

func (f serverLogFilter) active() bool {
	return f.contains != "" || f.level != "" || f.requestID != ""
}

func (f serverLogFilter) match(line string) bool {
	if f.contains != "" && !strings.Contains(line, f.contains) {
		return false
	}
	if f.level != "" && !logLineHasAttr(line, "level", f.level) {
		return false
	}
	if f.requestID != "" && !logLineHasAttr(line, "requestID", f.requestID) {
		return false
	}
	return true
}

// logLineHasAttr reports whether a slog text line carries key=value as one of
// its attributes. Keys and values may be Go-quoted; text inside a quoted key
// or value never counts as an attribute.
func logLineHasAttr(line, key, value string) bool {
	for rest := strings.TrimLeft(line, " "); rest != ""; rest = strings.TrimLeft(rest, " ") {
		name, after := slogToken(rest, true)
		if !strings.HasPrefix(after, "=") {
			rest = after // a bare word with no value
			continue
		}
		got, next := slogToken(after[1:], false)
		if name == key && got == value {
			return true
		}
		rest = next
	}
	return false
}

// slogToken reads one key or value from the start of s and returns it
// unquoted with the remaining text. A bare key stops at '=' or a space; a bare
// value stops at a space.
func slogToken(s string, isKey bool) (string, string) {
	if s == "" {
		return "", ""
	}
	if strings.HasPrefix(s, `"`) {
		end := len(s)
		for i := 1; i < len(s); i++ {
			if s[i] == '\\' {
				i++
			} else if s[i] == '"' {
				end = i + 1
				break
			}
		}
		raw := s[:end]
		if unquoted, err := strconv.Unquote(raw); err == nil {
			return unquoted, s[end:]
		}
		return strings.Trim(raw, `"`), s[end:]
	}
	stop := " "
	if isKey {
		stop = "= "
	}
	end := strings.IndexAny(s, stop)
	if end < 0 {
		end = len(s)
	}
	if end == 0 {
		// a stray '=' with no key: consume it so the scan advances
		return "", s[1:]
	}
	return s[:end], s[end:]
}

// filteredServerLogs returns up to limit of the most recent kept lines that
// match the filter, oldest first, with Library paths removed before the filter
// sees them. A filtered read scans the whole tail.
func (h *Handler) filteredServerLogs(ctx context.Context, limit int, filter serverLogFilter) ([]string, error) {
	scrub, err := h.libraryPathScrubber(ctx)
	if err != nil {
		return nil, err
	}
	if !filter.active() {
		lines := h.serverLogSource.Lines(limit)
		out := make([]string, 0, len(lines))
		for _, line := range lines {
			out = append(out, scrub(line))
		}
		return out, nil
	}
	matched := []string{}
	for _, line := range h.serverLogSource.Lines(h.serverLogSource.Capacity()) {
		if line = scrub(line); filter.match(line) {
			matched = append(matched, line)
		}
	}
	if len(matched) > limit {
		matched = matched[len(matched)-limit:]
	}
	return matched, nil
}

// diagnosticsProfiles is the closed set of runtime profiles a bundle may carry.
// CPU and trace profiles are excluded: they sample over time and would hold
// the request open.
var diagnosticsProfiles = []string{"allocs", "block", "goroutine", "heap", "mutex", "threadcreate"}

// diagnosticsProfileMaxBytes bounds each profile's text.
const diagnosticsProfileMaxBytes = 256 << 10

// diagnosticsLogDefault is how many log lines a bundle carries by default.
const diagnosticsLogDefault = 200

// DiagnosticsBundleInfo is the diagnosticsBundle read on the wire.
type DiagnosticsBundleInfo struct {
	Version       string                `json:"version"`
	Revision      string                `json:"revision"`
	GoVersion     string                `json:"goVersion"`
	OS            string                `json:"os"`
	Arch          string                `json:"arch"`
	StartedAt     string                `json:"startedAt"`
	UptimeSeconds int64                 `json:"uptimeSeconds"`
	Goroutines    int                   `json:"goroutines"`
	CPUs          int                   `json:"cpus"`
	Memory        DiagnosticsMemoryInfo `json:"memory"`
	Logs          ServerLogsInfo        `json:"logs"`
	Profiles      []DiagnosticsProfile  `json:"profiles"`
}

// DiagnosticsMemoryInfo is a subset of runtime.MemStats, in bytes.
type DiagnosticsMemoryInfo struct {
	HeapAlloc    uint64 `json:"heapAlloc"`
	HeapInuse    uint64 `json:"heapInuse"`
	HeapObjects  uint64 `json:"heapObjects"`
	StackInuse   uint64 `json:"stackInuse"`
	Sys          uint64 `json:"sys"`
	TotalAlloc   uint64 `json:"totalAlloc"`
	NumGC        uint32 `json:"numGC"`
	PauseTotalNs uint64 `json:"pauseTotalNs"`
}

// DiagnosticsProfile is one runtime profile in its text form.
type DiagnosticsProfile struct {
	Name      string `json:"name"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

func (h *Handler) diagnosticsBundle(ctx context.Context, req request) (DiagnosticsBundleInfo, error) {
	requested, err := diagnosticsProfileNames(req)
	if err != nil {
		return DiagnosticsBundleInfo{}, err
	}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	bundle := DiagnosticsBundleInfo{
		Version:       serverVersion(),
		Revision:      buildRevision(),
		GoVersion:     runtime.Version(),
		OS:            runtime.GOOS,
		Arch:          runtime.GOARCH,
		StartedAt:     processStart.UTC().Format(time.RFC3339),
		UptimeSeconds: int64(time.Since(processStart) / time.Second),
		Goroutines:    runtime.NumGoroutine(),
		CPUs:          runtime.NumCPU(),
		Memory: DiagnosticsMemoryInfo{
			HeapAlloc:    mem.HeapAlloc,
			HeapInuse:    mem.HeapInuse,
			HeapObjects:  mem.HeapObjects,
			StackInuse:   mem.StackInuse,
			Sys:          mem.Sys,
			TotalAlloc:   mem.TotalAlloc,
			NumGC:        mem.NumGC,
			PauseTotalNs: mem.PauseTotalNs,
		},
		Logs:     ServerLogsInfo{Lines: []string{}},
		Profiles: []DiagnosticsProfile{},
	}
	if h.serverLogSource != nil {
		limit := boundedIntVar(req, "limit", diagnosticsLogDefault, serverLogsMaxLimit)
		lines, err := h.filteredServerLogs(ctx, limit, serverLogFilterFrom(req))
		if err != nil {
			return DiagnosticsBundleInfo{}, err
		}
		bundle.Logs = ServerLogsInfo{Available: true, Capacity: h.serverLogSource.Capacity(), Lines: lines}
	}
	if len(requested) > 0 && !h.agentAllowProfiles {
		// Profiles expose heap contents and goroutine stacks; the operator
		// opts in separately from agent access (CORE-4044).
		return DiagnosticsBundleInfo{}, clientError("diagnostics profiles are off on this server; the operator must set BEAMFALL_AGENT_ALLOW_PROFILES=true (or --agent-allow-profiles)")
	}
	for _, name := range requested {
		bundle.Profiles = append(bundle.Profiles, profileText(name))
	}
	return bundle, nil
}

func diagnosticsProfileNames(req request) ([]string, error) {
	names, _ := newVars(req).StringList("profiles", "profile names")
	out := []string{}
	for _, name := range names {
		name = strings.ToLower(strings.TrimSpace(name))
		if !slices.Contains(diagnosticsProfiles, name) {
			return nil, clientError(fmt.Sprintf("unknown profile %q; allowed: %s", name, strings.Join(diagnosticsProfiles, ", ")))
		}
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out, nil
}

func buildRevision() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs.revision" {
			return setting.Value
		}
	}
	return ""
}
