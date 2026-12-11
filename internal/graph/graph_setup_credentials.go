package graph

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	sdk "github.com/beamfall/plugin-sdk"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// LibrarySetupValidator is a plugin's optional semantic setup check
// (ADR-0248), run by createLibrary after core accepts the setup and before
// anything is stored.
type LibrarySetupValidator = sdk.LibrarySetupValidator

// LibrarySetupCredentialInfo presents a setup field declared as an API
// credential (CORE-4277). Ref names the store entry, never a value; a
// server-scope field reports whether the server credential store holds one,
// with Status from the scraper credential status set. A library-scope field
// is kept with its Library and reports "not-required".
type LibrarySetupCredentialInfo struct {
	Ref         string              `json:"ref"`
	Scope       string              `json:"scope"`
	SignupURL   string              `json:"signupURL,omitempty"`
	SignupLabel plugin.LocaleString `json:"signupLabel,omitempty"`
	Degraded    plugin.LocaleString `json:"degraded,omitempty"`
	Configured  bool                `json:"configured"`
	Status      string              `json:"status"`
	Error       string              `json:"error,omitempty"`
}

// PluginClientAuthInfo presents a scraper's personal key (ClientAuth): its
// store ref, where the request carries it and whether it is set. Never a
// secret value.
type PluginClientAuthInfo struct {
	AuthRef              string                    `json:"authRef"`
	AuthStyle            string                    `json:"authStyle"`
	CredentialHelp       *PluginCredentialHelpInfo `json:"credentialHelp,omitempty"`
	CredentialConfigured bool                      `json:"credentialConfigured"`
	CredentialStatus     string                    `json:"credentialStatus"`
}

// SetSetupCredentialPairs wires the server setup credentials that are set
// together, keyed by declared ref with the partner's declared ref as value
// (a directory's key and secret). A setup that enters one of a pair without
// the other is refused.
func (h *Handler) SetSetupCredentialPairs(pairs map[string]string) {
	h.setupCredentialPairs = pairs
}

// SetLibrarySetupValidator wires pluginID's LibrarySetupValidator; nil
// removes it.
func (h *Handler) SetLibrarySetupValidator(pluginID plugin.ID, validator LibrarySetupValidator) {
	if validator == nil {
		delete(h.librarySetupValidators, pluginID)
		return
	}
	if h.librarySetupValidators == nil {
		h.librarySetupValidators = map[plugin.ID]LibrarySetupValidator{}
	}
	h.librarySetupValidators[pluginID] = validator
}

// serverSetupCredential reports a server-scope credential field, the kind
// core keeps in the server credential store rather than with the Library.
func serverSetupCredential(field sdk.LibrarySetupField) bool {
	return field.Credential != nil && field.Credential.EffectiveScope() == sdk.CredentialScopeServer
}

// setupCredentialInfo presents field's credential declaration; nil for a
// field that declares none.
func (h *Handler) setupCredentialInfo(field sdk.LibrarySetupField) *LibrarySetupCredentialInfo {
	credential := field.Credential
	if credential == nil {
		return nil
	}
	info := &LibrarySetupCredentialInfo{
		Ref:         credential.Ref,
		Scope:       string(credential.EffectiveScope()),
		SignupURL:   credential.SignupURL,
		SignupLabel: credential.SignupLabel,
		Degraded:    credential.Degraded,
		Status:      "not-required",
	}
	if serverSetupCredential(field) {
		status := h.scraperCredentialStatus(credential.Ref)
		info.Configured, info.Status, info.Error = status.configured, status.status, status.err
	}
	return info
}

// librarySetupCredential is a server credential entered in setup, stored
// once createLibrary accepts the setup. It holds a secret, so it redacts
// itself under fmt and slog.
type librarySetupCredential struct {
	ref   string
	value string
}

func (c librarySetupCredential) String() string {
	return "librarySetupCredential{" + c.ref + ": [redacted]}"
}
func (c librarySetupCredential) GoString() string           { return c.String() }
func (c librarySetupCredential) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(c.String())) }
func (c librarySetupCredential) LogValue() slog.Value       { return slog.StringValue(c.String()) }

// setupFieldsVisible resolves which of spec's fields input shows, exactly as
// the SDK validator does: in declaration order, from the first value given
// for each field, else the field's default.
func setupFieldsVisible(spec sdk.LibrarySetupSpec, input sdk.LibrarySetupInput) map[string]bool {
	given := map[string]string{}
	for _, value := range input.Values {
		if _, seen := given[value.Name]; !seen {
			given[value.Name] = value.Value
		}
	}
	defaults := map[string]string{}
	visible := map[string]bool{}
	for _, field := range spec.Fields {
		defaults[field.Name] = field.Default
		cond := field.VisibleWhen
		if cond == nil {
			visible[field.Name] = true
			continue
		}
		controller, ok := given[cond.Field]
		if !ok {
			controller = defaults[cond.Field]
		}
		visible[field.Name] = visible[cond.Field] && controller == cond.Equals
	}
	return visible
}

// resolveServerSetupCredentials prepares a setup's server-scope credential
// fields (CORE-4277). It returns the input the validators check, in which a
// visible server field left blank carries the stored value when the store
// holds a configured one and is dropped otherwise (so a required field is
// refused "required" and an optional one skipped), the values entered, to
// store once the setup is accepted, and the pair refusals: a field entered
// without its declared partner refuses the partner. A hidden field is left
// as given for the SDK to refuse.
func (h *Handler) resolveServerSetupCredentials(spec sdk.LibrarySetupSpec, input sdk.LibrarySetupInput) (sdk.LibrarySetupInput, []librarySetupCredential, []sdk.LibrarySetupRefusal, error) {
	visible := setupFieldsVisible(spec, input)
	values := append([]sdk.LibrarySetupValue(nil), input.Values...)
	drop := map[int]bool{}
	entered := map[string]bool{}
	var credentials []librarySetupCredential
	for _, field := range spec.Fields {
		if !serverSetupCredential(field) || !visible[field.Name] {
			continue
		}
		at := -1
		for i, value := range values {
			if value.Name == field.Name {
				at = i
				break
			}
		}
		if at >= 0 && (strings.TrimSpace(values[at].Value) != "" || len(values[at].Values) > 0 || len(values[at].Headers) > 0) {
			if h.scraperCredentials == nil {
				return sdk.LibrarySetupInput{}, nil, nil, clientError("scraper credentials are unavailable on this server")
			}
			values[at].Value = strings.TrimSpace(values[at].Value)
			entered[field.Name] = true
			credentials = append(credentials, librarySetupCredential{ref: field.Credential.Ref, value: values[at].Value})
			continue
		}
		stored := ""
		if h.scraperCredentialStatus(field.Credential.Ref).configured {
			stored, _ = h.scraperCredentials.Secret(field.Credential.Ref)
		}
		switch {
		case stored != "" && at >= 0:
			values[at] = sdk.LibrarySetupValue{Name: field.Name, Value: stored}
		case stored != "":
			values = append(values, sdk.LibrarySetupValue{Name: field.Name, Value: stored})
		case at >= 0:
			drop[at] = true
		}
	}
	checked := sdk.LibrarySetupInput{Folders: input.Folders, Values: values[:0:0]}
	for i, value := range values {
		if !drop[i] {
			checked.Values = append(checked.Values, value)
		}
	}
	return checked, credentials, h.setupCredentialPairRefusals(spec, visible, entered), nil
}

// setupCredentialPairRefusals refuses, as "required", the visible partner of
// each entered server credential that was not entered with it: a pair (the
// directory's key and secret) is set together or not at all.
func (h *Handler) setupCredentialPairRefusals(spec sdk.LibrarySetupSpec, visible, entered map[string]bool) []sdk.LibrarySetupRefusal {
	if len(h.setupCredentialPairs) == 0 || len(entered) == 0 {
		return nil
	}
	fieldOfRef := map[string]string{}
	for _, field := range spec.Fields {
		if serverSetupCredential(field) && visible[field.Name] {
			fieldOfRef[declaredCredentialRef(field.Credential.Ref)] = field.Name
		}
	}
	var refusals []sdk.LibrarySetupRefusal
	for _, field := range spec.Fields {
		if !entered[field.Name] {
			continue
		}
		partner, ok := fieldOfRef[h.setupCredentialPairs[declaredCredentialRef(field.Credential.Ref)]]
		if ok && !entered[partner] {
			refusals = append(refusals, sdk.LibrarySetupRefusal{Field: partner, Index: -1, Code: sdk.SetupRefusalRequired})
		}
	}
	return refusals
}

// declaredCredentialRef is the ref a plugin declared, before the registry
// scoped it to the plugin.
func declaredCredentialRef(ref string) string {
	if _, declared, err := plugin.ParseScopedCredentialRef(ref); err == nil {
		return declared
	}
	return ref
}

// validateLibrarySetupWithPlugin runs pluginID's LibrarySetupValidator, when
// it has one, on the checked input.
func (h *Handler) validateLibrarySetupWithPlugin(ctx context.Context, pluginID string, spec sdk.LibraryTypeSpec, input sdk.LibrarySetupInput) error {
	validator := h.librarySetupValidators[plugin.ID(pluginID)]
	if validator == nil {
		return nil
	}
	if refusals := validator.ValidateLibrarySetup(ctx, spec.ID, input); len(refusals) > 0 {
		return setupRefusedError(sdk.SanitizeLibrarySetupRefusals(spec.Setup, refusals))
	}
	return nil
}

// storeSetupCredentials saves the server credentials an accepted setup
// entered, before the Library is created. Each write is logged by ref only.
func (h *Handler) storeSetupCredentials(ctx context.Context, scope auth.Scope, credentials []librarySetupCredential) error {
	for _, credential := range credentials {
		if err := h.scraperCredentials.SetSecret(credential.ref, credential.value); err != nil {
			return clientError("scraper credential could not be saved")
		}
		if h.scraperCredentialInvalidator != nil {
			h.scraperCredentialInvalidator.InvalidateCredential(credential.ref)
		}
		if err := h.logActivity(ctx, scope, store.ActivityConfigUpdate, "scraper-credential", credential.ref, ""); err != nil {
			return err
		}
	}
	return nil
}

// setupCredentialScrapers lists, as plugin:type targets, the library types
// of bundle with a server setup credential stored at authRef.
func setupCredentialScrapers(id plugin.ID, bundle plugin.Bundle, authRef string) []string {
	var targets []string
	for _, spec := range sdk.EffectiveLibraryTypes(bundle) {
		for _, field := range spec.Setup.Fields {
			if serverSetupCredential(field) && field.Credential.Ref == authRef {
				targets = append(targets, string(id)+":"+spec.ID)
				break
			}
		}
	}
	return targets
}

// clientAuthInfo presents scraper's personal key, or nil when it has none.
func (h *Handler) clientAuthInfo(scraper plugin.ScraperSpec) *PluginClientAuthInfo {
	client := scraper.ClientAuth
	if client == nil {
		return nil
	}
	status := h.scraperCredentialStatus(client.AuthRef)
	return &PluginClientAuthInfo{
		AuthRef:              client.AuthRef,
		AuthStyle:            client.AuthStyle,
		CredentialHelp:       credentialHelpInfo(client.CredentialHelp),
		CredentialConfigured: status.configured,
		CredentialStatus:     status.status,
	}
}

// credentialHelpInfo presents a plugin's credential help; nil for none.
func credentialHelpInfo(help *plugin.CredentialHelp) *PluginCredentialHelpInfo {
	if help == nil {
		return nil
	}
	return &PluginCredentialHelpInfo{Label: help.Label, HelpURL: help.HelpURL, HelpLabel: help.HelpLabel, SignupURL: help.SignupURL}
}
