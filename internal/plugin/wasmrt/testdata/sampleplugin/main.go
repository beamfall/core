package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"unsafe"
)

//go:wasmimport beamfall_host host_call
func wasmHostCall(reqPtr uint32, reqLen uint32) int32

func emitHostLog(level, message string) {
	raw, err := json.Marshal(map[string]any{
		"method": "log",
		"payload": map[string]string{
			"level":   level,
			"message": message,
		},
	})
	if err != nil || len(raw) == 0 {
		return
	}
	_ = wasmHostCall(uint32(uintptr(unsafe.Pointer(&raw[0]))), uint32(len(raw)))
	runtime.KeepAlive(raw)
}

type abiRequest struct {
	ABIVersion int               `json:"abiVersion"`
	Operation  string            `json:"operation"`
	Config     map[string]string `json:"config,omitempty"`
	Payload    json.RawMessage   `json:"payload"`
}

type abiResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	Data  any    `json:"data,omitempty"`
}

var yearPattern = regexp.MustCompile(`^(.*?)\s*\((\d{4})\)`)

func main() {
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		writeErr(fmt.Sprintf("read stdin: %v", err))
		return
	}
	var req abiRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeErr(fmt.Sprintf("decode request: %v", err))
		return
	}
	switch req.Operation {
	case "parse_filename":
		var in struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			writeErr(err.Error())
			return
		}
		base := strings.TrimSuffix(filepath.Base(in.Path), filepath.Ext(in.Path))
		title := base
		year := 0
		if m := yearPattern.FindStringSubmatch(base); len(m) == 3 {
			title = strings.TrimSpace(m[1])
			year, _ = strconv.Atoi(m[2])
		}
		hints := map[string]string{}
		if mode := req.Config["mode"]; mode != "" {
			hints["cfg_mode"] = mode
		}
		writeOK(map[string]any{
			"matched": title != "",
			"parsed": map[string]any{
				"Title": title,
				"Year":  year,
				"Hints": hints,
			},
		})
	case "score_candidate":
		var in struct {
			Candidate struct {
				Title string `json:"Title"`
				Year  int    `json:"Year"`
			} `json:"candidate"`
			Parsed struct {
				Title string `json:"Title"`
				Year  int    `json:"Year"`
			} `json:"parsed"`
		}
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			writeErr(err.Error())
			return
		}
		score := 0.1
		if strings.EqualFold(strings.TrimSpace(in.Candidate.Title), strings.TrimSpace(in.Parsed.Title)) {
			score = 0.85
			if in.Candidate.Year != 0 && in.Candidate.Year == in.Parsed.Year {
				score = 1.0
			}
		}
		writeOK(map[string]any{"score": score})
	case "run_action":
		var in struct {
			ActionID string            `json:"actionID"`
			Inputs   map[string]string `json:"inputs"`
		}
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			writeErr(err.Error())
			return
		}
		switch in.ActionID {
		case "read-fs":
			data, err := os.ReadFile("/etc/passwd")
			if err != nil {
				writeErr(err.Error())
				return
			}
			writeOK(map[string]any{"summary": string(data)})
		case "read-env":
			writeOK(map[string]any{"outputs": map[string]any{"envCount": len(os.Environ())}})
		case "spin-timeout":
			emitHostLog("info", "spin-entered")
			for {
			}
		case "oversize-output":
			_, _ = os.Stdout.WriteString(strings.Repeat("x", 64<<10))
			return
		default:
			writeOK(map[string]any{
				"summary": "ran " + in.ActionID,
				"outputs": map[string]any{"echo": in.Inputs["target"]},
			})
		}
	case "format_webhook":
		var in struct {
			Event   string `json:"event"`
			Title   string `json:"title"`
			Summary string `json:"summary"`
		}
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			writeErr(err.Error())
			return
		}
		body, _ := json.Marshal(map[string]string{
			"event":   in.Event,
			"title":   in.Title,
			"summary": in.Summary,
		})
		writeOK(map[string]any{
			"contentType": "application/json",
			"body":        string(body),
			"headers":     map[string]string{"X-Sample-Addon": "v1"},
		})
	case "validate_library_setup":
		writeOK(map[string]any{
			"refusals": []any{},
		})
	case "apply_library_setup":
		writeOK(map[string]any{
			"applied": true,
		})
	case "live_lineup":
		writeOK(map[string]any{
			"sources": []map[string]any{
				{"key": "ch-1", "number": "1", "title": "Channel One", "locator": "ch-1"},
			},
		})
	case "live_schedule":
		writeOK(map[string]any{
			"slots": []map[string]any{
				{"sourceKey": "ch-1", "title": "News", "start": "2023-11-14T22:13:20Z", "end": "2023-11-14T23:13:20Z"},
			},
		})
	case "live_resolve":
		writeOK(map[string]any{
			"url": "https://example.invalid/live/ch-1.m3u8",
		})
	case "scrobble_submit":
		writeOK(map[string]any{
			"accepted": true,
		})
	case "import_items":
		writeOK(map[string]any{
			"items": []map[string]any{{"title": "Sample"}},
		})
	default:
		writeErr("unsupported operation: " + req.Operation)
	}
}

func writeOK(data any) {
	_ = json.NewEncoder(os.Stdout).Encode(abiResponse{OK: true, Data: data})
}

func writeErr(msg string) {
	_ = json.NewEncoder(os.Stdout).Encode(abiResponse{OK: false, Error: msg})
}
