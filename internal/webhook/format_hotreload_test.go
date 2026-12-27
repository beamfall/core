package webhook

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type stubDynamicFormatter struct {
	format Format
	tag    string
}

func (f stubDynamicFormatter) Format() Format { return f.format }

func (f stubDynamicFormatter) Render(ep Endpoint, n Notification) (RenderedRequest, error) {
	return RenderedRequest{
		Method:  http.MethodPost,
		URL:     ep.URL,
		Headers: map[string]string{"Content-Type": "text/plain"},
		Body:    []byte(f.tag + ":" + n.Kind),
	}, nil
}

type captureDoer struct {
	bodies []string
}

func (d *captureDoer) Do(req *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(req.Body)
	d.bodies = append(d.bodies, string(body))
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader("ok")),
		Header:     make(http.Header),
	}, nil
}

func TestFormatterRegistryReplacePrefixAtomic(t *testing.T) {
	reg := NewFormatterRegistry()
	if err := reg.Register(stubDynamicFormatter{format: "static-fmt", tag: "static"}); err != nil {
		t.Fatal(err)
	}
	if err := reg.ReplacePrefix("wasm-", []Formatter{
		stubDynamicFormatter{format: "wasm-alpha", tag: "v1"},
	}); err != nil {
		t.Fatalf("ReplacePrefix initial: %v", err)
	}
	if _, ok := reg.Lookup("wasm-alpha"); !ok {
		t.Fatal("expected wasm-alpha registered")
	}

	// Rejected updates must not mutate existing entries.
	for _, bad := range [][]Formatter{
		{stubDynamicFormatter{format: "other-fmt", tag: "x"}},
		{stubDynamicFormatter{format: "wasm-a", tag: "1"}, stubDynamicFormatter{format: "wasm-a", tag: "2"}},
		{nil},
	} {
		if err := reg.ReplacePrefix("wasm-", bad); err == nil {
			t.Fatalf("expected invalid ReplacePrefix(%+v) error", bad)
		}
	}
	if _, ok := reg.Lookup("wasm-alpha"); !ok {
		t.Fatal("rejected ReplacePrefix removed wasm-alpha")
	}

	// Valid swap replaces wasm-alpha with wasm-beta while keeping static-fmt.
	if err := reg.ReplacePrefix("wasm-", []Formatter{
		stubDynamicFormatter{format: "wasm-beta", tag: "v2"},
	}); err != nil {
		t.Fatalf("ReplacePrefix beta: %v", err)
	}
	if _, ok := reg.Lookup("wasm-alpha"); ok {
		t.Fatal("wasm-alpha should have been replaced")
	}
	if _, ok := reg.Lookup("wasm-beta"); !ok {
		t.Fatal("wasm-beta should be registered")
	}
	if _, ok := reg.Lookup("static-fmt"); !ok {
		t.Fatal("static-fmt should remain intact")
	}
}

func TestManagerSetDynamicFormattersHotReload(t *testing.T) {
	dir := t.TempDir()
	client := &captureDoer{}
	m, err := OpenManager(ManagerOptions{
		ConfigPath: filepath.Join(dir, "endpoints.json"),
		StatePath:  filepath.Join(dir, "state.json"),
		Secrets:    &memSecrets{values: map[string]string{}},
		Events:     &fixedEvents{},
		Client:     client,
		Formatters: []Formatter{stubDynamicFormatter{format: "wasm-alpha", tag: "v1"}},
	})
	if err != nil {
		t.Fatalf("OpenManager: %v", err)
	}
	ep, err := m.SaveEndpoint(EndpointInput{
		Name:                "WASM Hook",
		Format:              "wasm-alpha",
		URL:                 "https://hook.example/notify",
		AllowPrivateNetwork: true,
		EventKinds:          []string{KindMediaAdded},
	})
	if err != nil {
		t.Fatalf("SaveEndpoint: %v", err)
	}
	if res, err := m.TestEndpoint(context.Background(), ep.ID); err != nil || !res.OK {
		t.Fatalf("initial TestEndpoint = (%+v, %v)", res, err)
	}
	if len(client.bodies) != 1 || client.bodies[0] != "v1:"+KindTest {
		t.Fatalf("initial body = %v, want [v1:%s]", client.bodies, KindTest)
	}

	// Hot-reload wasm-alpha to v2 without restarting Manager.
	if err := m.SetDynamicFormatters("wasm-", []Formatter{stubDynamicFormatter{format: "wasm-alpha", tag: "v2"}}); err != nil {
		t.Fatalf("SetDynamicFormatters v2: %v", err)
	}
	if res, err := m.TestEndpoint(context.Background(), ep.ID); err != nil || !res.OK {
		t.Fatalf("reloaded TestEndpoint = (%+v, %v)", res, err)
	}
	if len(client.bodies) != 2 || client.bodies[1] != "v2:"+KindTest {
		t.Fatalf("reloaded body = %v, want v2:%s", client.bodies, KindTest)
	}

	// Unloading wasm-* removes the format and marks the endpoint ProblemInvalid.
	if err := m.SetDynamicFormatters("wasm-", nil); err != nil {
		t.Fatalf("SetDynamicFormatters clear: %v", err)
	}
	if slices.Contains(m.Formats(), Format("wasm-alpha")) {
		t.Fatal("wasm-alpha should be removed from Formats()")
	}
	views := m.Endpoints()
	if len(views) != 1 || views[0].Problem != ProblemInvalid {
		t.Fatalf("expected endpoint marked ProblemInvalid after formatter removal, got %+v", views)
	}

	// Reloading wasm-alpha restores the endpoint automatically.
	if err := m.SetDynamicFormatters("wasm-", []Formatter{stubDynamicFormatter{format: "wasm-alpha", tag: "v3"}}); err != nil {
		t.Fatalf("SetDynamicFormatters v3: %v", err)
	}
	views = m.Endpoints()
	if len(views) != 1 || views[0].Problem != "" {
		t.Fatalf("expected endpoint restored after formatter reload, got %+v", views)
	}
	if res, err := m.TestEndpoint(context.Background(), ep.ID); err != nil || !res.OK {
		t.Fatalf("restored TestEndpoint = (%+v, %v)", res, err)
	}
	if len(client.bodies) != 3 || client.bodies[2] != "v3:"+KindTest {
		t.Fatalf("restored body = %v, want v3:%s", client.bodies, KindTest)
	}
}
