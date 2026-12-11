package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strings"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/capabilities"
	"github.com/beamfall/core/internal/store"
)

// compatHandshakePath is the compatibility handshake route; its wire shape is
// published in managementRouteContracts (CORE-1945).
const compatHandshakePath = "/api/compat/handshake"

type compatHandshakeResponse struct {
	Decision             string   `json:"decision"`
	DecisionID           string   `json:"decisionID,omitempty"`
	ReasonCode           string   `json:"reasonCode,omitempty"`
	DisabledCapabilities []string `json:"disabledCapabilities,omitempty"`
	MessageClass         string   `json:"messageClass"`
}

func (s *Server) compatHandshake(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !compatHasCredential(r) {
		writeJSON(w, http.StatusOK, compatHandshakeResponse{
			Decision:     "bootstrap",
			MessageClass: compatMessageClass("bootstrap"),
		})
		return
	}
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writeScopeError(w, r, err, "invalid session")
		return
	}
	subject := compatSubject(scope)
	if subject == "" {
		writeError(w, r, http.StatusUnauthorized, "invalid session")
		return
	}
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBody)
	var contract capabilities.ClientContract
	if err := json.NewDecoder(r.Body).Decode(&contract); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	contract = normalizeCompatContract(contract)
	credentialClass := compatCredentialClass(r, scope)
	derivedSurface := capabilities.Surface("")
	bindNativeSurface := false
	if credentialClass == compatCredentialWeb {
		contract.Surface = "core-web-ui"
		contract = compatBindEmbeddedArtifact(contract)
		derivedSurface = capabilities.SurfaceCoreWebUI
	} else if credentialClass == compatCredentialNative && scope.DeviceID != "" {
		derivedSurface, err = s.persistedCompatSurface(r.Context(), scope)
		if err != nil {
			writeError(w, r, http.StatusServiceUnavailable, "device surface unavailable")
			return
		}
		if derivedSurface == capabilities.SurfaceCoreWebUI && capabilities.IsNativeSurface(capabilities.Surface(contract.Surface)) {
			derivedSurface = ""
			bindNativeSurface = true
		}
	}
	s.devBuilds.refresh()
	record, result, accepted, catalogedDevDigest, err := s.acceptCompatHandshake(r.Context(), scope, contract, derivedSurface, credentialClass == compatCredentialWeb, bindNativeSurface)
	if err != nil {
		writeError(w, r, http.StatusServiceUnavailable, "compatibility policy changed; retry")
		return
	}
	response := compatHandshakeResponse{
		Decision:             string(result.Decision),
		ReasonCode:           string(result.ReasonCode),
		DisabledCapabilities: append([]string(nil), result.DisabledCapabilities...),
		MessageClass:         compatMessageClass(string(result.Decision)),
	}
	if accepted {
		s.compat.clearRefused(subject)
		response.DecisionID = record.DecisionID
		s.logDevRebuildHandshake(r.Context(), scope, contract, catalogedDevDigest)
	} else {
		s.compat.markRefused(subject)
		s.logRefusedHandshake(r.Context(), scope, contract, derivedSurface, credentialClass == compatCredentialWeb, result)
	}
	writeJSON(w, http.StatusOK, response)
}

// acceptCompatHandshake evaluates and records one handshake. When it admits a
// dev build through the CORE-2573 rebuild exception, it also returns the
// digest the admitting catalog named for that record, taken from the same
// policy snapshot, so the audit line cannot be skipped or misattributed by a
// catalog reload after acceptance. Otherwise that digest is empty.
func (s *Server) acceptCompatHandshake(ctx context.Context, scope auth.Scope, contract capabilities.ClientContract, derivedSurface capabilities.Surface, embeddedUI bool, bindNativeSurface bool) (capabilities.Record, capabilities.Result, bool, string, error) {
	enrollment := compatEnrollment(scope)
	enrollment.EmbeddedUI = embeddedUI
	enrollment.Surface = derivedSurface
	distribution := enrollment.Distribution
	for range 3 {
		policy := s.compat.snapshot()
		if !embeddedUI {
			s.rebindVerifiedBuild(ctx, scope, contract, enrollment, policy.Builds)
		}
		evaluated, err := s.deviceBuildPolicy(ctx, scope, policy)
		if err != nil {
			return capabilities.Record{}, capabilities.Result{}, false, "", err
		}
		result := capabilities.Evaluate(contract, enrollment, evaluated)
		if result.Servable() && bindNativeSurface {
			if err := s.deviceSurfaces.BindDeviceSurface(ctx, scope.DeviceID, store.DeviceSurface(contract.Surface)); err != nil {
				return capabilities.Record{}, capabilities.Result{}, false, "", err
			}
			enrollment.Surface = capabilities.Surface(contract.Surface)
			result = capabilities.Evaluate(contract, enrollment, evaluated)
		}
		record, accepted, err := s.compat.registry.Accept(capabilities.BindingKey{
			Subject:         compatSubject(scope),
			Surface:         contract.Surface,
			Distribution:    distribution,
			AuthFingerprint: compatAuthFingerprint(scope),
			Generation:      policy.Generation,
		}, contract, result, s.compat.now(), compatDecisionTTL)
		if !errors.Is(err, capabilities.ErrStaleGeneration) {
			catalogedDevDigest := ""
			if err == nil && accepted && result.Servable() {
				catalogedDevDigest, _ = evaluated.Builds.DevRebuildDigest(contract)
			}
			return record, result, accepted, catalogedDevDigest, err
		}
	}
	return capabilities.Record{}, capabilities.Result{}, false, "", capabilities.ErrStaleGeneration
}

// logRefusedHandshake writes one line per refused handshake naming the build
// and the server-local provenance finding (CORE-2396, CORE-2295). The finding
// is audit detail: it never reaches the wire, where every provenance failure
// stays the coarse unknown-build reason (ADR-0063).
func (s *Server) logRefusedHandshake(ctx context.Context, scope auth.Scope, contract capabilities.ClientContract, derivedSurface capabilities.Surface, embeddedUI bool, result capabilities.Result) {
	enrollment := compatEnrollment(scope)
	enrollment.EmbeddedUI = embeddedUI
	enrollment.Surface = derivedSurface
	finding := "unavailable"
	if policy, err := s.deviceBuildPolicy(ctx, scope, s.compat.snapshot()); err == nil {
		finding = string(capabilities.VerifyBuildProvenance(contract, enrollment, policy.Builds))
	}
	// Only a prefix of the presented digest is logged: enough for the operator
	// to compare it with a catalog record, never the whole value, which may be
	// the valid claim of a cataloged build refused for another reason.
	slog.WarnContext(ctx, "compatibility handshake refused",
		"device", scope.DeviceID,
		"role", string(enrollment.Role),
		"distribution", string(enrollment.Distribution),
		"surface", contract.Surface,
		"build", contract.BuildID,
		"artifactHash", artifactHashPrefix(contract.ArtifactHash),
		"decision", string(result.Decision),
		"reason", string(result.ReasonCode),
		"finding", finding)
}

// logDevRebuildHandshake records a handshake admitted through the CORE-2573
// dev-rebuild exception: a device already mapped to an operator dev build
// presenting a digest the dev-build file does not name. It keeps the
// mismatch in the operator's audit trail (ADR-0063 compatibility evidence).
// cataloged is the digest acceptCompatHandshake took from the admitting
// snapshot; an empty one means the exception did not admit this handshake.
func (s *Server) logDevRebuildHandshake(ctx context.Context, scope auth.Scope, contract capabilities.ClientContract, cataloged string) {
	if cataloged == "" {
		return
	}
	slog.InfoContext(ctx, "compatibility handshake admitted a rebuilt dev build",
		"device", scope.DeviceID,
		"surface", contract.Surface,
		"build", contract.BuildID,
		"artifactHash", artifactHashPrefix(contract.ArtifactHash),
		"catalogedArtifactHash", artifactHashPrefix(cataloged))
}

func compatHasCredential(r *http.Request) bool {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		return true
	}
	if strings.TrimSpace(r.Header.Get("X-Beamfall-Session")) != "" {
		return true
	}
	if _, err := r.Cookie(auth.SessionCookie); err == nil {
		return true
	}
	return false
}

// compatBindEmbeddedArtifact supplies the server-known artifact digest for the
// Core Web UI compiled into this binary. That bundle is part of the server
// itself, so its digest is a server fact and the browser has nothing to attest;
// every other build id keeps the digest it presented. Callers apply this only
// to the web credential class, alongside the derived-surface pin — a native
// credential claiming the embedded build id still has to present the digest.
func compatBindEmbeddedArtifact(contract capabilities.ClientContract) capabilities.ClientContract {
	embedded := capabilities.EmbeddedUIContract()
	if contract.BuildID != embedded.BuildID {
		return contract
	}
	contract.ArtifactHash = embedded.ArtifactHash
	return contract
}

func normalizeCompatContract(contract capabilities.ClientContract) capabilities.ClientContract {
	contract.Surface = strings.TrimSpace(contract.Surface)
	contract.AppVersion = strings.TrimSpace(contract.AppVersion)
	contract.BuildID = strings.TrimSpace(contract.BuildID)
	contract.ArtifactHash = strings.ToLower(strings.TrimSpace(contract.ArtifactHash))
	contract.RenderingStamps = normalizedStrings(contract.RenderingStamps)
	contract.FixedVocabularies = normalizedStrings(contract.FixedVocabularies)
	contract.RequestedCapabilities = normalizedStrings(contract.RequestedCapabilities)
	return contract
}

func normalizedStrings(values []string) []string {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			set[value] = struct{}{}
		}
	}
	normalized := make([]string, 0, len(set))
	for value := range set {
		normalized = append(normalized, value)
	}
	sort.Strings(normalized)
	return normalized
}

func compatMessageClass(decision string) string {
	switch decision {
	case "bootstrap":
		return "compat-bootstrap"
	case "compatible":
		return "compat-compatible"
	case "degraded":
		return "compat-degraded"
	case "server-too-old":
		return "compat-server-too-old"
	case "server-installation-inconsistent":
		return "compat-server-installation-inconsistent"
	default:
		return "compat-client-too-old"
	}
}
