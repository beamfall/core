package plugin

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
)

// ReservedOutboundPolicyConfigKey is the Core-owned plugin-config key used to
// persist the manifest declaration/operator approval intersection. Plugin
// manifests cannot claim it as an ordinary configuration field.
const ReservedOutboundPolicyConfigKey = "core-outbound-policy"

// OutboundDeclaration is the manifest-owned list of HTTPS origins an
// Integration Plugin may ask the Host API to contact. Origins are data, not
// executable policy: the Integration Host still requires an approved grant and
// applies its SSRF gate on every request and redirect.
type OutboundDeclaration struct {
	PluginID ID
	Origins  []string
}

// OutboundAllowlist is the immutable, activated source of plugin-declared
// outbound origins. It validates and normalizes manifest claims without a
// dependency from this package back to the Integration Host.
type OutboundAllowlist struct {
	byPlugin map[ID][]string
}

// OutboundPolicy is the server-owned policy for one plugin. Declared contains
// the manifest's claims; Approved is the operator-approved public HTTPS subset;
// LocalApproved contains operator-approved local/LAN origins (HTTP or HTTPS)
// entered explicitly at runtime without requiring a manifest claim.
type OutboundPolicy struct {
	PluginID      ID       `json:"pluginID"`
	Declared      []string `json:"declared"`
	Approved      []string `json:"approved"`
	LocalApproved []string `json:"localApproved,omitempty"`
}

// NewOutboundAllowlist validates and owns the declarations. An origin is exact:
// scheme + hostname + optional explicit port. Paths, queries, fragments,
// credentials, literal IPs, duplicates, and non-HTTPS schemes are refused so a
// manifest cannot smuggle request-specific data into the policy source.
func NewOutboundAllowlist(declarations []OutboundDeclaration) (*OutboundAllowlist, error) {
	a := &OutboundAllowlist{byPlugin: make(map[ID][]string, len(declarations))}
	for _, declaration := range declarations {
		pluginID := string(declaration.PluginID)
		if !slugPattern.MatchString(pluginID) {
			return nil, fmt.Errorf("plugin outbound declaration has invalid plugin ID %q", pluginID)
		}
		if _, exists := a.byPlugin[declaration.PluginID]; exists {
			return nil, fmt.Errorf("duplicate outbound declaration for plugin %q", pluginID)
		}
		seen := make(map[string]bool, len(declaration.Origins))
		origins := make([]string, 0, len(declaration.Origins))
		for _, raw := range declaration.Origins {
			origin, err := NormalizeOutboundOrigin(raw)
			if err != nil {
				return nil, fmt.Errorf("plugin %s outbound origin: %w", pluginID, err)
			}
			if seen[origin] {
				return nil, fmt.Errorf("plugin %s has duplicate outbound origin %q", pluginID, origin)
			}
			seen[origin] = true
			origins = append(origins, origin)
		}
		a.byPlugin[declaration.PluginID] = origins
	}
	return a, nil
}

// DeclaredOutbound returns a defensive copy of pluginID's exact declared
// origins. An undeclared plugin returns an empty list and therefore denies all.
func (a *OutboundAllowlist) DeclaredOutbound(_ context.Context, pluginID string) ([]string, error) {
	if a == nil {
		return nil, nil
	}
	return append([]string(nil), a.byPlugin[ID(pluginID)]...), nil
}

// NewOutboundPolicy validates and owns one declaration plus its operator
// approvals. An approval outside the declaration is rejected: plugin claim and
// operator consent are independent requirements.
func NewOutboundPolicy(declaration OutboundDeclaration, approvals []string) (OutboundPolicy, error) {
	return NewOutboundPolicyWithLocal(declaration, approvals, nil)
}

// NewOutboundPolicyWithLocal validates and owns one declaration, its approved
// declared origins, and operator-approved local/LAN origins.
func NewOutboundPolicyWithLocal(declaration OutboundDeclaration, approvals, localApprovals []string) (OutboundPolicy, error) {
	allowlist, err := NewOutboundAllowlist([]OutboundDeclaration{declaration})
	if err != nil {
		return OutboundPolicy{}, err
	}
	declared, err := allowlist.DeclaredOutbound(context.Background(), string(declaration.PluginID))
	if err != nil {
		return OutboundPolicy{}, err
	}
	declaredSet := make(map[string]bool, len(declared))
	for _, origin := range declared {
		declaredSet[origin] = true
	}
	approvedSet := make(map[string]bool, len(approvals))
	for _, raw := range approvals {
		origin, err := NormalizeOutboundOrigin(raw)
		if err != nil {
			return OutboundPolicy{}, fmt.Errorf("plugin %s outbound approval: %w", declaration.PluginID, err)
		}
		if !declaredSet[origin] {
			return OutboundPolicy{}, fmt.Errorf("plugin %s outbound origin %q is approved but not declared", declaration.PluginID, origin)
		}
		if approvedSet[origin] {
			return OutboundPolicy{}, fmt.Errorf("plugin %s has duplicate outbound approval %q", declaration.PluginID, origin)
		}
		approvedSet[origin] = true
	}
	approved := make([]string, 0, len(approvedSet))
	for _, origin := range declared {
		if approvedSet[origin] {
			approved = append(approved, origin)
		}
	}
	localSeen := make(map[string]bool, len(localApprovals))
	localApproved := make([]string, 0, len(localApprovals))
	for _, raw := range localApprovals {
		origin, err := NormalizeLocalOutboundOrigin(raw)
		if err != nil {
			return OutboundPolicy{}, fmt.Errorf("plugin %s local outbound approval: %w", declaration.PluginID, err)
		}
		if localSeen[origin] {
			return OutboundPolicy{}, fmt.Errorf("plugin %s has duplicate local outbound approval %q", declaration.PluginID, origin)
		}
		localSeen[origin] = true
		localApproved = append(localApproved, origin)
	}
	return OutboundPolicy{
		PluginID:      declaration.PluginID,
		Declared:      declared,
		Approved:      approved,
		LocalApproved: localApproved,
	}, nil
}

// Reconcile installs a new manifest declaration set while retaining approval
// only for unchanged declared origins. Operator-configured LocalApproved origins
// stay preserved across worker updates.
func (p OutboundPolicy) Reconcile(declaration OutboundDeclaration) (OutboundPolicy, error) {
	allowlist, err := NewOutboundAllowlist([]OutboundDeclaration{declaration})
	if err != nil {
		return OutboundPolicy{}, err
	}
	declared, err := allowlist.DeclaredOutbound(context.Background(), string(declaration.PluginID))
	if err != nil {
		return OutboundPolicy{}, err
	}
	declaredSet := make(map[string]bool, len(declared))
	for _, origin := range declared {
		declaredSet[origin] = true
	}
	retained := make([]string, 0, len(p.Approved))
	for _, origin := range p.Approved {
		if declaredSet[origin] {
			retained = append(retained, origin)
		}
	}
	return NewOutboundPolicyWithLocal(declaration, retained, p.LocalApproved)
}

// Approve returns a policy with one exact declared origin operator-approved.
func (p OutboundPolicy) Approve(raw string) (OutboundPolicy, error) {
	origin, err := NormalizeOutboundOrigin(raw)
	if err != nil {
		return OutboundPolicy{}, err
	}
	if !contains(p.Declared, origin) {
		return OutboundPolicy{}, fmt.Errorf("plugin %s outbound origin %q is not declared", p.PluginID, origin)
	}
	if contains(p.Approved, origin) {
		return p, nil
	}
	approved := append(append([]string(nil), p.Approved...), origin)
	return NewOutboundPolicyWithLocal(OutboundDeclaration{PluginID: p.PluginID, Origins: p.Declared}, approved, p.LocalApproved)
}

// Revoke returns a policy with one origin no longer approved.
func (p OutboundPolicy) Revoke(raw string) (OutboundPolicy, error) {
	origin, err := NormalizeOutboundOrigin(raw)
	if err != nil {
		return OutboundPolicy{}, err
	}
	approved := make([]string, 0, len(p.Approved))
	for _, current := range p.Approved {
		if current != origin {
			approved = append(approved, current)
		}
	}
	return NewOutboundPolicyWithLocal(OutboundDeclaration{PluginID: p.PluginID, Origins: p.Declared}, approved, p.LocalApproved)
}

// ApproveLocal returns a policy with one validated local/LAN origin approved.
func (p OutboundPolicy) ApproveLocal(raw string) (OutboundPolicy, error) {
	origin, err := NormalizeLocalOutboundOrigin(raw)
	if err != nil {
		return OutboundPolicy{}, err
	}
	if contains(p.LocalApproved, origin) {
		return p, nil
	}
	local := append(append([]string(nil), p.LocalApproved...), origin)
	return NewOutboundPolicyWithLocal(OutboundDeclaration{PluginID: p.PluginID, Origins: p.Declared}, p.Approved, local)
}

// RevokeLocal returns a policy with one local/LAN origin revoked.
func (p OutboundPolicy) RevokeLocal(raw string) (OutboundPolicy, error) {
	origin, err := NormalizeLocalOutboundOrigin(raw)
	if err != nil {
		return OutboundPolicy{}, err
	}
	local := make([]string, 0, len(p.LocalApproved))
	for _, current := range p.LocalApproved {
		if current != origin {
			local = append(local, current)
		}
	}
	return NewOutboundPolicyWithLocal(OutboundDeclaration{PluginID: p.PluginID, Origins: p.Declared}, p.Approved, local)
}

// Allows reports whether an exact origin is both declared and operator-approved.
func (p OutboundPolicy) Allows(raw string) bool {
	origin, err := NormalizeOutboundOrigin(raw)
	if err != nil {
		return false
	}
	return contains(p.Declared, origin) && contains(p.Approved, origin)
}

// AllowsLocal reports whether an exact origin is operator-approved as a local/LAN origin.
func (p OutboundPolicy) AllowsLocal(raw string) bool {
	origin, err := NormalizeLocalOutboundOrigin(raw)
	if err != nil {
		return false
	}
	return contains(p.LocalApproved, origin)
}

// IsForbiddenLocalOutboundIP rejects link-local/cloud-metadata, unspecified,
// multicast, and canonical non-routable/special-purpose IP ranges even for
// operator-approved local/LAN origins.
func IsForbiddenLocalOutboundIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.WithZone("").Unmap()
	if !addr.IsValid() || addr.IsUnspecified() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() || addr.IsMulticast() {
		return true
	}
	if cloudMetadataIPv6Prefix.Contains(addr) ||
		thisNetworkPrefix.Contains(addr) ||
		sharedPrefix.Contains(addr) ||
		ipv6SiteLocalPrefix.Contains(addr) {
		return true
	}
	if ipv4CompatiblePrefix.Contains(addr) && !addr.IsLoopback() {
		return true
	}
	for _, prefix := range registryNeverRoutablePrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// NormalizeOutboundOrigin validates and canonicalizes one declared origin.
func NormalizeOutboundOrigin(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("invalid origin %q", raw)
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return "", fmt.Errorf("origin %q must use https", raw)
	}
	if parsed.User != nil || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("origin %q must contain only scheme and host", raw)
	}
	hostname := strings.ToLower(parsed.Hostname())
	if hostname == "" || net.ParseIP(hostname) != nil {
		return "", fmt.Errorf("origin %q must use a hostname, not a literal IP", raw)
	}
	port := parsed.Port()
	if port == "443" {
		port = ""
	}
	host := hostname
	if port != "" {
		host = net.JoinHostPort(hostname, port)
	}
	return "https://" + host, nil
}

// NormalizeLocalOutboundOrigin validates and canonicalizes one operator-approved
// local/LAN origin (HTTP or HTTPS, hostname or non-link-local IPv4/IPv6).
func NormalizeLocalOutboundOrigin(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("invalid local origin %q", raw)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("local origin %q must use http or https", raw)
	}
	if parsed.User != nil || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("local origin %q must contain only scheme and host", raw)
	}
	hostname := strings.ToLower(parsed.Hostname())
	if hostname == "" {
		return "", fmt.Errorf("local origin %q requires a host", raw)
	}
	if ip := net.ParseIP(hostname); ip != nil {
		if IsForbiddenLocalOutboundIP(ip) {
			return "", fmt.Errorf("local origin %q targets a disallowed IP range", raw)
		}
		hostname = ip.String()
	}
	port := parsed.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	host := hostname
	if port != "" {
		host = net.JoinHostPort(hostname, port)
	} else if ip := net.ParseIP(hostname); ip != nil && ip.To4() == nil {
		host = "[" + hostname + "]"
	}
	return scheme + "://" + host, nil
}
