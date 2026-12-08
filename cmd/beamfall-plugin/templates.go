package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/beamfall/core/internal/capabilities"
	"github.com/beamfall/core/internal/plugin"
	sdk "github.com/beamfall/plugin-sdk"
)

var slugRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,62}$`)

func cmdInit(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var id, tmpl, name string
	fs.StringVar(&id, "id", "", "plugin identifier slug (lowercase alphanumeric and hyphens)")
	fs.StringVar(&tmpl, "template", "wasm-go", "template: declarative|wasm-go|wasm-rust|wasm-ts|worker-provider")
	fs.StringVar(&name, "name", "", "human-readable display name")

	targetDir, rest, err := splitLeadingPositional(args)
	if err != nil {
		return fmt.Errorf("usage: beamfall-plugin init <dir> --id <slug> [--template declarative|wasm-go|wasm-rust|wasm-ts|worker-provider]")
	}
	if err := fs.Parse(rest); err != nil {
		return err
	}
	if targetDir == "" && fs.NArg() > 0 {
		targetDir = fs.Arg(0)
	}
	targetDir = strings.TrimSpace(targetDir)
	id = strings.TrimSpace(strings.ToLower(id))
	tmpl = strings.TrimSpace(strings.ToLower(tmpl))
	if targetDir == "" {
		return errors.New("init requires a target directory")
	}
	if !slugRe.MatchString(id) {
		return fmt.Errorf("invalid plugin id %q (must match %s)", id, slugRe.String())
	}
	if strings.TrimSpace(name) == "" {
		name = titleizeSlug(id)
	}

	if err := os.MkdirAll(targetDir, 0o750); err != nil { // #nosec G703 -- CLI scaffold target dir
		return err
	}

	var files map[string][]byte
	switch tmpl {
	case "declarative":
		files, err = scaffoldDeclarative(id, name)
	case "wasm-go":
		files, err = scaffoldWASMGo(id, name)
	case "wasm-rust":
		files, err = scaffoldWASMRust(id, name)
	case "wasm-ts":
		files, err = scaffoldWASMTS(id, name)
	case "worker-provider":
		files, err = scaffoldWorkerProvider(id, name)
	default:
		return fmt.Errorf("unsupported template %q (want declarative, wasm-go, wasm-rust, wasm-ts, or worker-provider)", tmpl)
	}
	if err != nil {
		return err
	}

	created := make([]string, 0, len(files))
	for rel, content := range files {
		dest := filepath.Join(targetDir, rel)
		if err := os.MkdirAll(filepath.Dir(dest), 0o750); err != nil { // #nosec G703 -- CLI scaffold target dir
			return err
		}
		if err := os.WriteFile(dest, content, 0o600); err != nil { // #nosec G703 -- CLI scaffold file
			return err
		}
		created = append(created, rel)
	}
	return writeJSON(stdout, map[string]any{
		"directory": targetDir,
		"plugin_id": id,
		"template":  tmpl,
		"files":     created,
	})
}

func baseBundleJSON(id, name string) ([]byte, error) {
	b := plugin.Bundle{
		ID:          plugin.ID(id),
		Version:     "0.1.0",
		SDKFloor:    sdk.Version,
		SDKCeiling:  sdk.Version,
		DisplayName: plugin.L(name),
		MediaLabel:  plugin.L("Item"),
		Layouts: []plugin.LayoutSpec{{
			ID:   "home",
			Role: "browse",
			Sections: []plugin.SectionSpec{{
				ID:     "all-items",
				Kind:   "grid",
				Title:  plugin.L("All Items"),
				Source: plugin.SourceSpec{Kind: "all-items"},
			}},
		}},
		ConfigFields: []plugin.ConfigFieldSpec{{
			Name:    "greeting",
			Type:    "text",
			Label:   plugin.L("Greeting Prefix"),
			Default: "Hello",
			Scopes:  []string{"server"},
		}},
	}
	raw, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func defaultViewerSurfaces(name string) []plugin.ViewerSurfaceSpec {
	return []plugin.ViewerSurfaceSpec{
		{
			ID:                "browse",
			Placement:         plugin.ViewerSurfacePlacementSearch,
			Title:             plugin.L(name),
			NavLabel:          plugin.L(name),
			Description:       plugin.L("Search and interact with items provided by this addon."),
			SearchPlaceholder: plugin.L("Filter items..."),
			Searchable:        true,
		},
		{
			ID:          "item-panel",
			Placement:   plugin.ViewerSurfacePlacementEntityDetail,
			Title:       plugin.L(name + " Details"),
			Description: plugin.L("Contextual actions for the selected item."),
		},
	}
}

func scaffoldDeclarative(id, name string) (map[string][]byte, error) {
	bundleBytes, err := baseBundleJSON(id, name)
	if err != nil {
		return nil, err
	}
	manifest := plugin.BFPManifest{
		FormatVersion: plugin.BFPFormatVersion,
		PluginID:      id,
		Version:       "0.1.0",
		SDKFloor:      sdk.Version,
		SDKCeiling:    sdk.Version,
		Runtime:       plugin.BFPRuntimeDeclarative,
		Skins: []plugin.BFPManifestSkin{{
			ID:   id + "-dark",
			Name: name + " Dark",
			Mode: "dark",
			Tokens: map[string]string{
				"bgRoot":    "#10141c",
				"bgSurface": "#1a2230",
				"text":      "#f4f7fb",
				"accent":    "#59b4ff",
			},
		}},
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	readme := fmt.Sprintf("# %s (`%s`)\n\nDeclarative Beamfall addon scaffold.\n\n## Pack and Validate\n\n```sh\nbeamfall-plugin validate bundle.json\nbeamfall-plugin pack --bundle bundle.json --manifest manifest.json --out %s.bfp\nbeamfall-plugin verify %s.bfp\n```\n", name, id, id, id)
	return map[string][]byte{
		"bundle.json":   bundleBytes,
		"manifest.json": append(manifestBytes, '\n'),
		"README.md":     []byte(readme),
	}, nil
}

func scaffoldWASMGo(id, name string) (map[string][]byte, error) {
	bundleBytes, err := baseBundleJSON(id, name)
	if err != nil {
		return nil, err
	}
	manifest := plugin.BFPManifest{
		FormatVersion:  plugin.BFPFormatVersion,
		PluginID:       id,
		Version:        "0.1.0",
		SDKFloor:       sdk.Version,
		SDKCeiling:     sdk.Version,
		Runtime:        plugin.BFPRuntimeWasmWASIV1,
		Capabilities:   []string{"action", "parser", "state", "surface"},
		ViewerSurfaces: defaultViewerSurfaces(name),
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	goMod := fmt.Sprintf("module example.invalid/%s\n\ngo 1.24\n", id)
	mainGo := `package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"
)

//go:wasmimport beamfall_host host_call
func wasmHostCall(reqPtr, reqLen uint32) int32

//go:wasmimport beamfall_host host_read
func wasmHostRead(dstPtr, dstCap uint32) int32

type hostCallReq struct {
	Method  string ` + "`json:\"method\"`" + `
	Payload any    ` + "`json:\"payload,omitempty\"`" + `
}

type hostCallResp struct {
	OK    bool            ` + "`json:\"ok\"`" + `
	Error string          ` + "`json:\"error,omitempty\"`" + `
	Data  json.RawMessage ` + "`json:\"data,omitempty\"`" + `
}

func hostLog(level, msg string) {
	if msg == "" {
		return
	}
	_, _ = hostCall("log", map[string]any{
		"level":   level,
		"message": msg,
	})
}

func hostCall(method string, payload any) (hostCallResp, error) {
	raw, err := json.Marshal(hostCallReq{Method: method, Payload: payload})
	if err != nil {
		return hostCallResp{}, err
	}
	var reqPtr uint32
	if len(raw) > 0 {
		reqPtr = uint32(uintptr(unsafe.Pointer(unsafe.SliceData(raw))))
	}
	n := wasmHostCall(reqPtr, uint32(len(raw)))
	runtime.KeepAlive(raw)
	if n <= 0 {
		return hostCallResp{}, fmt.Errorf("host_call %s error %d", method, n)
	}
	buf := make([]byte, int(n))
	readN := wasmHostRead(uint32(uintptr(unsafe.Pointer(unsafe.SliceData(buf)))), uint32(len(buf)))
	runtime.KeepAlive(buf)
	if readN <= 0 {
		return hostCallResp{}, fmt.Errorf("host_read %s error %d", method, readN)
	}
	if readN > n {
		return hostCallResp{}, fmt.Errorf("host_read %s returned %d bytes exceeding %d", method, readN, n)
	}
	var out hostCallResp
	if err := json.Unmarshal(buf[:int(readN)], &out); err != nil {
		return hostCallResp{}, err
	}
	if !out.OK {
		return out, fmt.Errorf("host_call %s failed: %s", method, out.Error)
	}
	return out, nil
}

type abiRequest struct {
	ABIVersion int               ` + "`json:\"abiVersion\"`" + `
	Operation  string            ` + "`json:\"operation\"`" + `
	Config     map[string]string ` + "`json:\"config,omitempty\"`" + `
	Payload    json.RawMessage   ` + "`json:\"payload\"`" + `
}

type abiResponse struct {
	OK    bool   ` + "`json:\"ok\"`" + `
	Error string ` + "`json:\"error,omitempty\"`" + `
	Data  any    ` + "`json:\"data,omitempty\"`" + `
}

func main() {
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		writeErr(err)
		return
	}
	var req abiRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeErr(err)
		return
	}
	greeting := strings.TrimSpace(req.Config["greeting"])
	if greeting == "" {
		greeting = "Hello"
	}
	switch req.Operation {
	case "parse_filename":
		var in struct {
			Path string ` + "`json:\"path\"`" + `
		}
		_ = json.Unmarshal(req.Payload, &in)
		base := strings.TrimSuffix(filepath.Base(in.Path), filepath.Ext(in.Path))
		title := strings.ReplaceAll(strings.TrimSpace(base), "_", " ")
		writeOK(map[string]any{
			"matched": title != "",
			"parsed": map[string]any{
				"Title": title,
			},
		})
	case "surface_query":
		var in struct {
			SurfaceID string ` + "`json:\"surfaceID\"`" + `
			Query     string ` + "`json:\"query\"`" + `
			MediaID   string ` + "`json:\"mediaID\"`" + `
		}
		_ = json.Unmarshal(req.Payload, &in)
		hostLog("info", "surface_query handled for "+in.SurfaceID)
		label := greeting + ": " + strings.TrimSpace(in.Query)
		if strings.TrimSpace(in.Query) == "" {
			label = greeting + " from WASM"
		}
		writeOK(map[string]any{
			"title": label,
			"items": []map[string]any{{
				"id":       "sample-1",
				"title":    label,
				"subtitle": in.MediaID,
				"actions": []map[string]any{{
					"id":    "ping",
					"label": "Ping",
					"tone":  "primary",
				}},
			}},
		})
	case "surface_action":
		var in struct {
			ActionID string ` + "`json:\"actionID\"`" + `
			Note     string ` + "`json:\"note\"`" + `
		}
		_ = json.Unmarshal(req.Payload, &in)
		_, _ = hostCall("state.put", map[string]any{
			"key":   "last-action",
			"value": map[string]string{"action": in.ActionID, "note": in.Note},
		})
		writeOK(map[string]any{
			"ok":      true,
			"message": greeting + " action " + in.ActionID,
			"refresh": true,
		})
	case "run_action":
		var in struct {
			ActionID string            ` + "`json:\"actionID\"`" + `
			Inputs   map[string]string ` + "`json:\"inputs\"`" + `
		}
		_ = json.Unmarshal(req.Payload, &in)
		_, _ = hostCall("state.put", map[string]any{
			"key":   "last-run",
			"value": in.ActionID,
		})
		writeOK(map[string]any{
			"summary": greeting + " ran " + in.ActionID,
		})
	default:
		writeErr(fmt.Errorf("unsupported operation %q", req.Operation))
	}
}

func writeOK(data any) {
	_ = json.NewEncoder(os.Stdout).Encode(abiResponse{OK: true, Data: data})
}

func writeErr(err error) {
	_ = json.NewEncoder(os.Stdout).Encode(abiResponse{OK: false, Error: err.Error()})
}
`
	readme := fmt.Sprintf("# %s (`%s`)\n\nGo WASI (`GOOS=wasip1 GOARCH=wasm`) Beamfall addon scaffold.\n\n## Build, Pack, and Test\n\n```sh\nGOOS=wasip1 GOARCH=wasm go build -o plugin.wasm .\nbeamfall-plugin pack --bundle bundle.json --manifest manifest.json --wasm plugin.wasm --out %s.bfp\nbeamfall-plugin run %s.bfp --op run_action --input '{\"actionID\":\"ping\"}'\n```\n", name, id, id, id)
	return map[string][]byte{
		"bundle.json":   bundleBytes,
		"manifest.json": append(manifestBytes, '\n'),
		"go.mod":        []byte(goMod),
		"main.go":       []byte(mainGo),
		"README.md":     []byte(readme),
	}, nil
}

func scaffoldWASMRust(id, name string) (map[string][]byte, error) {
	bundleBytes, err := baseBundleJSON(id, name)
	if err != nil {
		return nil, err
	}
	manifest := plugin.BFPManifest{
		FormatVersion:  plugin.BFPFormatVersion,
		PluginID:       id,
		Version:        "0.1.0",
		SDKFloor:       sdk.Version,
		SDKCeiling:     sdk.Version,
		Runtime:        plugin.BFPRuntimeWasmWASIV1,
		Capabilities:   []string{"action", "surface"},
		ViewerSurfaces: defaultViewerSurfaces(name),
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	crateName := strings.ReplaceAll(id, "-", "_")
	cargoToml := fmt.Sprintf("[package]\nname = %q\nversion = \"0.1.0\"\nedition = \"2021\"\n\n[profile.release]\nopt-level = \"s\"\nlto = true\n", crateName)
	mainRs := `use std::io::{self, Read, Write};

#[link(wasm_import_module = "beamfall_host")]
extern "C" {
    fn host_call(req_ptr: u32, req_len: u32) -> i32;
    fn host_read(dst_ptr: u32, dst_cap: u32) -> i32;
}

fn invoke_host(req_json: &str) -> Result<String, i32> {
    unsafe {
        let n = host_call(req_json.as_ptr() as u32, req_json.len() as u32);
        if n <= 0 {
            return Err(n);
        }
        let mut buf = vec![0u8; n as usize];
        let written = host_read(buf.as_mut_ptr() as u32, n as u32);
        if written <= 0 {
            return Err(written);
        }
        let len = (written as usize).min(buf.len());
        Ok(String::from_utf8_lossy(&buf[..len]).into_owned())
    }
}

fn json_escape(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    for ch in s.chars() {
        match ch {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            c if (c as u32) < 0x20 => out.push_str(&format!("\\u{:04x}", c as u32)),
            c => out.push(c),
        }
    }
    out
}

fn log_info(msg: &str) {
    let req = format!(
        r#"{{"method":"log","payload":{{"level":"info","message":"{}"}}}}"#,
        json_escape(msg)
    );
    let _ = invoke_host(&req);
}

fn main() {
    let mut input = String::new();
    let _ = io::stdin().read_to_string(&mut input);
    log_info("Rust WASM addon invoked");
    let response = if input.contains("\"surface_query\"") {
        r#"{"ok":true,"data":{"title":"Rust WASM Surface","items":[{"id":"item-1","title":"Ready"}]}}"#
    } else if input.contains("\"surface_action\"") {
        r#"{"ok":true,"data":{"ok":true,"message":"Action completed","refresh":true}}"#
    } else {
        r#"{"ok":true,"data":{"summary":"Rust WASM action completed"}}"#
    };
    let _ = io::stdout().write_all(response.as_bytes());
}
`
	readme := fmt.Sprintf("# %s (`%s`)\n\nRust WASI (`wasm32-wasip1`) Beamfall addon scaffold.\n\n## Build and Pack\n\n```sh\ncargo build --release --target wasm32-wasip1\nbeamfall-plugin pack --bundle bundle.json --manifest manifest.json --wasm target/wasm32-wasip1/release/%s.wasm --out %s.bfp\n```\n", name, id, crateName, id)
	return map[string][]byte{
		"bundle.json":   bundleBytes,
		"manifest.json": append(manifestBytes, '\n'),
		"Cargo.toml":    []byte(cargoToml),
		"src/main.rs":   []byte(mainRs),
		"README.md":     []byte(readme),
	}, nil
}

func scaffoldWASMTS(id, name string) (map[string][]byte, error) {
	bundleBytes, err := baseBundleJSON(id, name)
	if err != nil {
		return nil, err
	}
	manifest := plugin.BFPManifest{
		FormatVersion:  plugin.BFPFormatVersion,
		PluginID:       id,
		Version:        "0.1.0",
		SDKFloor:       sdk.Version,
		SDKCeiling:     sdk.Version,
		Runtime:        plugin.BFPRuntimeWasmWASIV1,
		Capabilities:   []string{"action", "surface"},
		ViewerSurfaces: defaultViewerSurfaces(name),
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	pkgJSON := fmt.Sprintf("{\n  \"name\": %q,\n  \"version\": \"0.1.0\",\n  \"private\": true,\n  \"type\": \"module\",\n  \"scripts\": {\n    \"build\": \"asc src/index.ts --outFile plugin.wasm --optimize\"\n  }\n}\n", id)
	indexTS := `// Beamfall WASI TypeScript / AssemblyScript addon template.
// Host imports exposed by Beamfall Core's wazero runtime:
// @external("beamfall_host", "host_call")
// declare function hostCall(reqPtr: u32, reqLen: u32): i32;
// @external("beamfall_host", "host_read")
// declare function hostRead(dstPtr: u32, dstCap: u32): i32;
//
// Logging goes through host_call with method "log", e.g.:
// {"method":"log","payload":{"level":"info","message":"..."}}

export interface ABIRequest {
  abiVersion: number;
  operation: string;
  config?: Record<string, string>;
  payload?: Record<string, unknown>;
}

export interface ABIResponse {
  ok: boolean;
  error?: string;
  data?: Record<string, unknown>;
}

export function handleRequest(req: ABIRequest): ABIResponse {
  if (req.operation === "surface_query") {
    return {
      ok: true,
      data: {
        title: "TypeScript Addon Surface",
        items: [{ id: "item-1", title: "Ready" }],
      },
    };
  }
  if (req.operation === "surface_action") {
    return { ok: true, data: { ok: true, message: "Action completed", refresh: true } };
  }
  return { ok: true, data: { summary: "Action completed" } };
}
`
	readme := fmt.Sprintf("# %s (`%s`)\n\nTypeScript / AssemblyScript WASI Beamfall addon scaffold.\n\nCompile to WASI Preview 1 (`plugin.wasm`) and pack:\n\n```sh\nbeamfall-plugin pack --bundle bundle.json --manifest manifest.json --wasm plugin.wasm --out %s.bfp\n```\n", name, id, id)
	return map[string][]byte{
		"bundle.json":   bundleBytes,
		"manifest.json": append(manifestBytes, '\n'),
		"package.json":  []byte(pkgJSON),
		"src/index.ts":  []byte(indexTS),
		"README.md":     []byte(readme),
	}, nil
}

func scaffoldWorkerProvider(id, name string) (map[string][]byte, error) {
	bundleBytes, err := baseBundleJSON(id, name)
	if err != nil {
		return nil, err
	}
	pkgManifest := plugin.PackageManifest{
		SchemaVersion:  plugin.PackageSchemaVersion,
		ID:             id,
		Version:        "0.1.0",
		Tier:           plugin.TierIntegration,
		Capabilities:   []capabilities.ManifestEntry{{ID: id + "-worker", Version: 1}},
		ViewerSurfaces: defaultViewerSurfaces(name),
	}
	pkgManifestBytes, err := json.MarshalIndent(pkgManifest, "", "  ")
	if err != nil {
		return nil, err
	}
	mainGo := fmt.Sprintf(`package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
)

func main() {
	sock := os.Getenv("BEAMFALL_HOST_SOCKET")
	if sock == "" {
		fmt.Fprintln(os.Stderr, "BEAMFALL_HOST_SOCKET is required")
		os.Exit(1)
	}
	conn, err := net.Dial("unix", sock)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer conn.Close()
	_ = json.NewEncoder(conn).Encode(map[string]any{
		"pluginID": %q,
		"status":   "ready",
	})
	sc := bufio.NewScanner(conn)
	for sc.Scan() {
		// Handle Core Host API JSON-RPC frames here.
	}
}
`, id)
	readme := fmt.Sprintf("# %s (`%s`)\n\nOut-of-process Integration Worker scaffold.\n\n## Validate\n\n```sh\nbeamfall-plugin validate bundle.json\nbeamfall-plugin validate package-manifest.json\n```\n", name, id)
	return map[string][]byte{
		"bundle.json":           bundleBytes,
		"package-manifest.json": append(pkgManifestBytes, '\n'),
		"main.go":               []byte(mainGo),
		"README.md":             []byte(readme),
	}, nil
}

func titleizeSlug(slug string) string {
	parts := strings.Split(slug, "-")
	for i, part := range parts {
		if part != "" {
			parts[i] = strings.ToUpper(part[:1]) + part[1:]
		}
	}
	return strings.Join(parts, " ")
}

func splitLeadingPositional(args []string) (string, []string, error) {
	if len(args) == 0 {
		return "", nil, errors.New("missing argument")
	}
	if !strings.HasPrefix(args[0], "-") {
		return args[0], args[1:], nil
	}
	return "", args, nil
}
