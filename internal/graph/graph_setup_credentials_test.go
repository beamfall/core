package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/beamfall/plugin-sdk"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// Setup credential fixtures (CORE-4277). The values are test sentinels that
// prove a stored or entered credential is never echoed.
const (
	setupCredPluginID = "dial"
	setupCredStored   = "stored-7f2e-sentinel"  // #nosec G101 -- a test sentinel, not a credential
	setupCredEntered  = "entered-91ab-sentinel" // #nosec G101 -- a test sentinel, not a credential
)

func setupCredRef(raw string) string { return plugin.ScopedCredentialRef(setupCredPluginID, raw) }

func setupCredServerField(name, ref string, required bool) sdk.LibrarySetupField {
	field := sdk.LibrarySetupField{
		Name: name, Type: sdk.SetupFieldSecret, Secret: true, Label: plugin.L(name), Required: required,
		Credential: &sdk.SetupCredential{
			Ref: ref, Scope: sdk.CredentialScopeServer,
			SignupURL: "https://signup.example.test/" + name, SignupLabel: plugin.L("Get a key"),
		},
	}
	if !required {
		field.Credential.Degraded = plugin.L("Search uses the public index only.")
	}
	return field
}

func setupCredentialTestBundles() []plugin.Bundle {
	feeds := sdk.LibrarySetupField{Name: "feeds", Type: sdk.SetupFieldURLList, Label: plugin.L("Feed addresses")}
	token := setupCredServerField("token", "dial-token", false)
	token.VisibleWhen = &sdk.ConfigCondition{Field: "mode", Equals: "private"}
	return []plugin.Bundle{{
		ID:           setupCredPluginID,
		Version:      "1.0.0",
		DisplayName:  plugin.L("Dial"),
		MediaLabel:   plugin.L("Clip"),
		MediaClasses: []string{"audio"},
		Layouts:      []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		Scrapers: []plugin.ScraperSpec{{
			ID: "directory", DisplayName: plugin.L("Directory"), Kind: "http-json",
			Endpoint: "https://directory.example.test", AuthRef: "dial-key", AuthStyle: "query:key",
			SearchTemplate: "/search?q={query}", CandidatesPath: "items", CandidateIDPath: "id",
			CredentialHelp: &plugin.CredentialHelp{
				Label: plugin.L("Directory key"), HelpURL: "https://help.example.test/keys", HelpLabel: plugin.L("About keys"),
				SignupURL: "https://signup.example.test/directory",
			},
			ClientAuth: &plugin.ClientAuthSpec{
				AuthRef: "dial-personal", AuthStyle: "query:client_key",
				CredentialHelp: &plugin.CredentialHelp{Label: plugin.L("Personal key"), SignupURL: "https://signup.example.test/personal"},
			},
		}},
		LibraryTypes: []sdk.LibraryTypeSpec{
			{
				ID: "dials", DisplayName: plugin.L("Dials"), Description: plugin.L("Follow dials."), Icon: "broadcast", Group: "remote",
				Setup: sdk.LibrarySetupSpec{
					Kind:    sdk.LibrarySetupFeed,
					Folders: sdk.LibraryFolderRange{Min: 0, Max: 1},
					Fields:  []sdk.LibrarySetupField{feeds, setupCredServerField("key", "dial-key", true), setupCredServerField("secret", "dial-secret", true)},
				},
			},
			{
				ID: "tunes", DisplayName: plugin.L("Tunes"), Description: plugin.L("Follow tunes."), Icon: "headphones", Group: "remote",
				Setup: sdk.LibrarySetupSpec{
					Kind:    sdk.LibrarySetupFeed,
					Folders: sdk.LibraryFolderRange{Min: 0, Max: 1},
					Fields: []sdk.LibrarySetupField{
						feeds,
						{Name: "mode", Type: sdk.SetupFieldSelect, Label: plugin.L("Mode"), Default: "public", Options: []sdk.ConfigOption{
							{Value: "public", Label: plugin.L("Public")},
							{Value: "private", Label: plugin.L("Private")},
						}},
						token,
						{Name: "pin", Type: sdk.SetupFieldSecret, Secret: true, Label: plugin.L("PIN"), Credential: &sdk.SetupCredential{Degraded: plugin.L("No private shows.")}},
					},
				},
			},
		},
	}}
}

// recordingSetupValidator stands in for a plugin's LibrarySetupValidator: it
// records what it was given and refuses what it is told to.
type recordingSetupValidator struct {
	mu     sync.Mutex
	calls  []sdk.LibrarySetupInput
	refuse []sdk.LibrarySetupRefusal
}

func (v *recordingSetupValidator) ValidateLibrarySetup(_ context.Context, _ string, input sdk.LibrarySetupInput) []sdk.LibrarySetupRefusal {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.calls = append(v.calls, input)
	return v.refuse
}

func (v *recordingSetupValidator) lastValue(t *testing.T, name string) (string, bool) {
	t.Helper()
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.calls) == 0 {
		t.Fatal("the plugin's setup validator was not called")
	}
	value, ok := v.calls[len(v.calls)-1].Value(name)
	return value.Value, ok
}

type setupCredentialFixture struct {
	h         *Handler
	st        *store.Store
	secrets   *memoryScraperCredentials
	validator *recordingSetupValidator
	inv       *recordingCredentialInvalidator
}

func newSetupCredentialFixture(t *testing.T) setupCredentialFixture {
	t.Helper()
	st := storetest.Open(t)
	openManagerAdminSession(t, st)
	registry, err := newTestPluginRegistry(setupCredentialTestBundles())
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(
		manifest.NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, nil),
		auth.NewService(st),
		st,
		registry,
	)
	h.feedCatalogue = newFakeSubscriptionCatalogue()
	h.SetLibraryMediaDir(filepath.Join(t.TempDir(), "library-media"))
	f := setupCredentialFixture{
		h: h, st: st,
		secrets:   &memoryScraperCredentials{values: map[string]string{}},
		validator: &recordingSetupValidator{},
		inv:       &recordingCredentialInvalidator{},
	}
	h.SetScraperCredentialStore(f.secrets)
	h.SetScraperCredentialInvalidator(f.inv)
	h.SetSetupCredentialPairs(map[string]string{"dial-key": "dial-secret", "dial-secret": "dial-key"})
	h.SetLibrarySetupHooks(map[string]any{setupCredPluginID: f.validator})
	return f
}

// create runs createLibrary for typeID and returns the response body and
// its first error message ("" on success).
func (f setupCredentialFixture) create(t *testing.T, typeID string, setup []map[string]any) (string, string) {
	t.Helper()
	vars := map[string]any{"title": "Typed", "pluginID": setupCredPluginID, "libraryType": typeID}
	if setup != nil {
		vars["setup"] = setup
	}
	body, resp := rawGraph(t, f.h, authorizeManager, createTypedLibrary, vars)
	for _, sentinel := range []string{setupCredStored, setupCredEntered} {
		if strings.Contains(body, sentinel) {
			t.Fatalf("createLibrary echoed a credential: %s", body)
		}
	}
	if len(resp.Errors) > 0 {
		return body, resp.Errors[0].Message
	}
	return body, ""
}

func secretValue(name, value string) map[string]any {
	return map[string]any{"name": name, "value": value}
}

func TestLibraryTypesReportSetupCredentialsWithoutValues(t *testing.T) {
	t.Parallel()
	f := newSetupCredentialFixture(t)
	f.secrets.values[setupCredRef("dial-key")] = setupCredStored
	body, resp := rawGraph(t, f.h, authorizeManager,
		`{ libraryTypes { pluginID id setup { fields { name credential { ref scope signupURL signupLabel degraded configured status error } } } } }`, nil)
	if len(resp.Errors) != 0 {
		t.Fatalf("errors = %+v", resp.Errors)
	}
	if strings.Contains(body, setupCredStored) {
		t.Fatalf("libraryTypes echoed a stored credential: %s", body)
	}
	var types []LibraryTypeInfo
	if err := json.Unmarshal(resp.Data["libraryTypes"], &types); err != nil {
		t.Fatal(err)
	}
	fields := map[string]LibrarySetupFieldInfo{}
	for _, info := range types {
		if info.PluginID != setupCredPluginID {
			continue
		}
		for _, field := range info.Setup.Fields {
			fields[info.ID+"."+field.Name] = field
		}
	}
	if got := fields["dials.feeds"].Credential; got != nil {
		t.Fatalf("plain field credential = %+v, want none", got)
	}
	key := fields["dials.key"].Credential
	if key == nil || key.Ref != setupCredRef("dial-key") || key.Scope != "server" || !key.Configured || key.Status != "configured" || key.Error != "" {
		t.Fatalf("configured server credential = %+v", key)
	}
	if key.SignupURL != "https://signup.example.test/key" || key.SignupLabel["en"] != "Get a key" || len(key.Degraded) != 0 {
		t.Fatalf("server credential presentation = %+v", key)
	}
	secret := fields["dials.secret"].Credential
	if secret == nil || secret.Configured || secret.Status != "missing" || secret.Error != "missing" {
		t.Fatalf("unset server credential = %+v", secret)
	}
	token := fields["tunes.token"].Credential
	if token == nil || token.Degraded["en"] != "Search uses the public index only." || token.Configured {
		t.Fatalf("optional server credential = %+v", token)
	}
	pin := fields["tunes.pin"].Credential
	if pin == nil || pin.Scope != "library" || pin.Configured || pin.Status != "not-required" || pin.Degraded["en"] != "No private shows." {
		t.Fatalf("library credential = %+v", pin)
	}
}

func TestCreateLibraryRefusesRequiredServerCredentialWithNothingStored(t *testing.T) {
	t.Parallel()
	f := newSetupCredentialFixture(t)
	before := countLibraries(t, f.st)
	_, msg := f.create(t, "dials", nil)
	if msg != "library setup refused: key: required, secret: required" {
		t.Fatalf("error = %q", msg)
	}
	if after := countLibraries(t, f.st); after != before {
		t.Fatalf("libraries = %d, want %d", after, before)
	}
	if len(f.validator.calls) != 0 {
		t.Fatal("the plugin validator ran on input core refused")
	}
}

func TestCreateLibraryStoresEnteredServerCredentials(t *testing.T) {
	t.Parallel()
	f := newSetupCredentialFixture(t)
	_, msg := f.create(t, "dials", []map[string]any{secretValue("key", setupCredEntered), secretValue("secret", setupCredEntered+"-s")})
	if msg != "" {
		t.Fatalf("error = %q", msg)
	}
	if got := f.secrets.values[setupCredRef("dial-key")]; got != setupCredEntered {
		t.Fatalf("stored key = %q", got)
	}
	if got := f.secrets.values[setupCredRef("dial-secret")]; got != setupCredEntered+"-s" {
		t.Fatalf("stored secret = %q", got)
	}
	if got, ok := f.validator.lastValue(t, "key"); !ok || got != setupCredEntered {
		t.Fatalf("validator key = %q, %v", got, ok)
	}
	if got := strings.Join(f.inv.refs, ","); got != setupCredRef("dial-key")+","+setupCredRef("dial-secret") {
		t.Fatalf("invalidated = %q", got)
	}
	activity, err := f.st.ActivityEntries(context.Background(), store.ActivityQuery{Filter: store.LibraryFilter{Revealed: true, AllLibraries: true}})
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range activity {
		if strings.Contains(fmt.Sprintf("%+v", entry), setupCredEntered) {
			t.Fatalf("activity carries a credential: %+v", entry)
		}
	}
}

func TestCreateLibraryBlankServerCredentialKeepsStoredValueForValidator(t *testing.T) {
	t.Parallel()
	f := newSetupCredentialFixture(t)
	f.secrets.values[setupCredRef("dial-key")] = setupCredStored
	f.secrets.values[setupCredRef("dial-secret")] = setupCredStored + "-s"
	_, msg := f.create(t, "dials", []map[string]any{secretValue("key", ""), secretValue("secret", "   ")})
	if msg != "" {
		t.Fatalf("error = %q", msg)
	}
	if got := f.secrets.values[setupCredRef("dial-key")]; got != setupCredStored {
		t.Fatalf("stored key = %q, want it kept", got)
	}
	if got := f.secrets.values[setupCredRef("dial-secret")]; got != setupCredStored+"-s" {
		t.Fatalf("stored secret = %q, want it kept", got)
	}
	if got, ok := f.validator.lastValue(t, "key"); !ok || got != setupCredStored {
		t.Fatalf("validator key = %q, %v; want the stored value", got, ok)
	}
	if got, ok := f.validator.lastValue(t, "secret"); !ok || got != setupCredStored+"-s" {
		t.Fatalf("validator secret = %q, %v; want the stored value", got, ok)
	}
	if len(f.inv.refs) != 0 {
		t.Fatalf("invalidated %v with nothing written", f.inv.refs)
	}
}

func TestCreateLibraryServerCredentialPairIsSetTogether(t *testing.T) {
	t.Parallel()
	f := newSetupCredentialFixture(t)
	f.secrets.values[setupCredRef("dial-key")] = setupCredStored
	f.secrets.values[setupCredRef("dial-secret")] = setupCredStored + "-s"
	_, msg := f.create(t, "dials", []map[string]any{secretValue("key", setupCredEntered)})
	if msg != "library setup refused: secret: required" {
		t.Fatalf("error = %q", msg)
	}
	if got := f.secrets.values[setupCredRef("dial-key")]; got != setupCredStored {
		t.Fatalf("stored key = %q, want it untouched by a refused setup", got)
	}
}

func TestCreateLibraryOptionalServerCredentialIsSkipped(t *testing.T) {
	t.Parallel()
	f := newSetupCredentialFixture(t)
	_, msg := f.create(t, "tunes", []map[string]any{{"name": "mode", "value": "private"}})
	if msg != "" {
		t.Fatalf("error = %q", msg)
	}
	if _, ok := f.validator.lastValue(t, "token"); ok {
		t.Fatal("validator saw a token with nothing entered or stored")
	}
	if len(f.secrets.values) != 0 {
		t.Fatalf("store = %v, want nothing written", f.secrets.values)
	}
}

func TestCreateLibraryHiddenServerCredentialIsNotFilledFromStore(t *testing.T) {
	t.Parallel()
	f := newSetupCredentialFixture(t)
	f.secrets.values[setupCredRef("dial-token")] = setupCredStored
	if _, msg := f.create(t, "tunes", nil); msg != "" {
		t.Fatalf("error = %q", msg)
	}
	if _, ok := f.validator.lastValue(t, "token"); ok {
		t.Fatal("validator saw a hidden field's stored value")
	}
}

func TestCreateLibraryPluginValidatorRefusalStoresNothing(t *testing.T) {
	t.Parallel()
	f := newSetupCredentialFixture(t)
	f.validator.refuse = []sdk.LibrarySetupRefusal{{Field: "key", Index: -1, Code: "invalid"}}
	before := countLibraries(t, f.st)
	_, msg := f.create(t, "dials", []map[string]any{secretValue("key", setupCredEntered), secretValue("secret", setupCredEntered)})
	if msg != "library setup refused: key: rejected" {
		t.Fatalf("error = %q", msg)
	}
	if len(f.secrets.values) != 0 || len(f.inv.refs) != 0 {
		t.Fatalf("store = %v, invalidated %v; want nothing written", f.secrets.values, f.inv.refs)
	}
	if after := countLibraries(t, f.st); after != before {
		t.Fatalf("libraries = %d, want %d", after, before)
	}
}

func TestCreateLibraryServerCredentialWithoutStoreRefuses(t *testing.T) {
	t.Parallel()
	f := newSetupCredentialFixture(t)
	f.h.SetScraperCredentialStore(nil)
	if _, msg := f.create(t, "dials", []map[string]any{secretValue("key", setupCredEntered), secretValue("secret", setupCredEntered)}); msg != "scraper credentials are unavailable on this server" {
		t.Fatalf("error = %q", msg)
	}
	if _, msg := f.create(t, "dials", nil); msg != "library setup refused: key: required, secret: required" {
		t.Fatalf("error = %q", msg)
	}
}

func TestCreateLibraryLibraryScopeCredentialStaysRefused(t *testing.T) {
	t.Parallel()
	f := newSetupCredentialFixture(t)
	if _, msg := f.create(t, "tunes", []map[string]any{secretValue("pin", setupCredEntered)}); msg != "library setup refused: pin: rejected" {
		t.Fatalf("error = %q", msg)
	}
}

func TestSetScraperCredentialAcceptsSetupServerRef(t *testing.T) {
	t.Parallel()
	f := newSetupCredentialFixture(t)
	body := fmt.Sprintf(`{"query":"mutation($authRef:String!,$secret:String!){ setScraperCredential(authRef:$authRef, secret:$secret) { authRef credentialConfigured scraperIDs } }","variables":{"authRef":%q,"secret":%q}}`,
		setupCredRef("dial-secret"), setupCredEntered)
	data, errs := post(t, f.h, body, authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("errors = %#v", errs)
	}
	if strings.Contains(string(data["setScraperCredential"]), setupCredEntered) {
		t.Fatalf("setScraperCredential echoed the credential: %s", data["setScraperCredential"])
	}
	var info ScraperCredentialInfo
	mustUnmarshal(t, data["setScraperCredential"], &info)
	if !info.CredentialConfigured || strings.Join(info.ScraperIDs, ",") != "dial:dials" {
		t.Fatalf("setup ref credential = %+v", info)
	}
	if got := f.secrets.values[setupCredRef("dial-secret")]; got != setupCredEntered {
		t.Fatalf("stored = %q", got)
	}
	shared, ok := f.h.declaredScrapersForAuthRef(setupCredRef("dial-key"))
	if !ok || strings.Join(shared, ",") != "dial:directory,dial:dials" {
		t.Fatalf("shared ref targets = %v, %v", shared, ok)
	}
	if _, ok := f.h.declaredScrapersForAuthRef("dial-secret"); ok {
		t.Fatal("an unscoped setup ref was accepted")
	}
}

func TestConsoleConfigReportsClientAuthAndSignupURL(t *testing.T) {
	t.Parallel()
	f := newSetupCredentialFixture(t)
	f.secrets.values[setupCredRef("dial-personal")] = setupCredStored
	body, resp := rawGraph(t, f.h, authorizeManager,
		`{ consoleConfig { plugins { id scrapers { scraperID credentialHelp { signupURL } clientAuth { authRef authStyle credentialHelp { label helpURL helpLabel signupURL } credentialConfigured credentialStatus } } } } }`, nil)
	if len(resp.Errors) != 0 {
		t.Fatalf("errors = %+v", resp.Errors)
	}
	if strings.Contains(body, setupCredStored) {
		t.Fatalf("consoleConfig echoed a credential: %s", body)
	}
	var config ConsoleConfigInfo
	if err := json.Unmarshal(resp.Data["consoleConfig"], &config); err != nil {
		t.Fatal(err)
	}
	var scraper *PluginScraperInfo
	for _, p := range config.Plugins {
		if p.ID == setupCredPluginID && len(p.Scrapers) == 1 {
			scraper = &p.Scrapers[0]
		}
	}
	if scraper == nil {
		t.Fatalf("dial scraper missing: %s", body)
	}
	if scraper.CredentialHelp == nil || scraper.CredentialHelp.SignupURL != "https://signup.example.test/directory" {
		t.Fatalf("credentialHelp = %+v", scraper.CredentialHelp)
	}
	client := scraper.ClientAuth
	if client == nil || client.AuthRef != setupCredRef("dial-personal") || client.AuthStyle != "query:client_key" ||
		!client.CredentialConfigured || client.CredentialStatus != "configured" {
		t.Fatalf("clientAuth = %+v", client)
	}
	if client.CredentialHelp == nil || client.CredentialHelp.Label["en"] != "Personal key" || client.CredentialHelp.SignupURL != "https://signup.example.test/personal" {
		t.Fatalf("clientAuth help = %+v", client.CredentialHelp)
	}
}
