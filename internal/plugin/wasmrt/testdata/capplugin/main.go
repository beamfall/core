package main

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
func wasmHostCall(reqPtr uint32, reqLen uint32) int32

//go:wasmimport beamfall_host host_read
func wasmHostRead(dstPtr uint32, dstCap uint32) int32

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

type hostCallReq struct {
	Method  string `json:"method"`
	Payload any    `json:"payload,omitempty"`
}

type hostCallResp struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

func invokeHost(method string, payload any) (hostCallResp, error) {
	raw, err := json.Marshal(hostCallReq{Method: method, Payload: payload})
	if err != nil {
		return hostCallResp{}, err
	}
	n := wasmHostCall(uint32(uintptr(unsafe.Pointer(&raw[0]))), uint32(len(raw)))
	runtime.KeepAlive(raw)
	if n < 0 {
		return hostCallResp{}, fmt.Errorf("host_call(%s) transport error %d", method, n)
	}
	if n == 0 {
		return hostCallResp{OK: true}, nil
	}
	buf := make([]byte, int(n))
	readN := wasmHostRead(uint32(uintptr(unsafe.Pointer(&buf[0]))), uint32(len(buf)))
	runtime.KeepAlive(buf)
	if readN < 0 {
		return hostCallResp{}, fmt.Errorf("host_read(%s) transport error %d", method, readN)
	}
	var resp hostCallResp
	if err := json.Unmarshal(buf[:readN], &resp); err != nil {
		return hostCallResp{}, err
	}
	return resp, nil
}

func main() {
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		writeErr(err.Error())
		return
	}
	var req abiRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeErr(err.Error())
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
		writeOK(map[string]any{
			"matched": base != "",
			"parsed":  map[string]any{"Title": base, "Year": 2024},
		})

	case "parse_filename_batch":
		var in struct {
			Items []struct {
				Path string `json:"path"`
			} `json:"items"`
		}
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			writeErr(err.Error())
			return
		}
		results := make([]map[string]any, 0, len(in.Items))
		for _, item := range in.Items {
			base := strings.TrimSuffix(filepath.Base(item.Path), filepath.Ext(item.Path))
			results = append(results, map[string]any{
				"matched": base != "",
				"parsed":  map[string]any{"Title": base, "Year": 2024},
			})
		}
		writeOK(map[string]any{"results": results})

	case "score_candidate":
		writeOK(map[string]any{"score": 0.9})

	case "score_candidate_batch":
		var in struct {
			Items []struct {
				Candidate struct {
					Title string `json:"Title"`
				} `json:"candidate"`
				Parsed struct {
					Title string `json:"Title"`
				} `json:"parsed"`
			} `json:"items"`
		}
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			writeErr(err.Error())
			return
		}
		scores := make([]float64, 0, len(in.Items))
		for _, item := range in.Items {
			if strings.EqualFold(item.Candidate.Title, item.Parsed.Title) {
				scores = append(scores, 1.4) // intentionally >1 to verify host clamping
			} else {
				scores = append(scores, 0.25)
			}
		}
		writeOK(map[string]any{"scores": scores})

	case "surface_query":
		var in struct {
			SurfaceID string `json:"surfaceID"`
			Query     string `json:"query"`
			Filter    string `json:"filter"`
			MediaID   string `json:"mediaID"`
			EntityID  string `json:"entityID"`
		}
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			writeErr(err.Error())
			return
		}
		_, _ = invokeHost("log", map[string]any{
			"level":   "info",
			"message": "<b>querying</b> " + in.SurfaceID,
			"fields": map[string]any{
				"query":     in.Query,
				"api_token": "must-be-redacted",
			},
		})

		subtitle := "<i>Loaded</i>"
		mediaID := "media-default"
		if in.MediaID != "" || in.EntityID != "" {
			subtitle = fmt.Sprintf("ctx:%s/%s", in.MediaID, in.EntityID)
			if in.MediaID != "" {
				mediaID = in.MediaID
			}
		}
		if in.Query == "http" {
			resp, err := invokeHost("http.request", map[string]any{
				"method":        "POST",
				"url":           in.Filter,
				"headers":       map[string]string{"X-Guest": "capplugin"},
				"secretHeaders": map[string]string{"Authorization": "service_token"},
				"secretQuery":   map[string]string{"api_key": "query_key"},
				"body":          `{"ping":true}`,
			})
			if err != nil {
				writeErr(err.Error())
				return
			}
			if !resp.OK {
				writeErr(resp.Error)
				return
			}
			var httpOut struct {
				StatusCode int    `json:"statusCode"`
				Body       string `json:"body"`
			}
			_ = json.Unmarshal(resp.Data, &httpOut)
			subtitle = fmt.Sprintf("HTTP %d: %s", httpOut.StatusCode, httpOut.Body)
		} else if in.Query == "catalog" {
			resp, err := invokeHost("catalog.lookup_external_ids", map[string]any{
				"queries": []map[string]string{{"scheme": "extdb", "value": "999"}},
			})
			if err != nil {
				writeErr(err.Error())
				return
			}
			if !resp.OK {
				writeErr(resp.Error)
				return
			}
			var lookupOut struct {
				Matches map[string]string `json:"matches"`
			}
			_ = json.Unmarshal(resp.Data, &lookupOut)
			mediaID = lookupOut.Matches["extdb:999"]
			subtitle = "Catalog resolved: " + mediaID
		} else if in.Query == "state" {
			putResp, err := invokeHost("state.put", map[string]any{
				"key":   "cursor",
				"value": map[string]any{"page": 2},
			})
			if err != nil || !putResp.OK {
				writeErr(fmt.Sprintf("state.put failed: err=%v resp=%s", err, putResp.Error))
				return
			}
			getResp, err := invokeHost("state.get", map[string]any{"key": "cursor"})
			if err != nil || !getResp.OK {
				writeErr(fmt.Sprintf("state.get failed: err=%v resp=%s", err, getResp.Error))
				return
			}
			subtitle = string(getResp.Data)
		} else if in.Query == "ext" {
			listResp, err := invokeHost("extension.list", map[string]any{})
			if err != nil || !listResp.OK {
				writeErr(fmt.Sprintf("extension.list failed: err=%v resp=%s", err, listResp.Error))
				return
			}
			targetChild := in.Filter
			if targetChild == "" {
				targetChild = "cap-child"
			}
			invResp, err := invokeHost("extension.invoke", map[string]any{
				"extensionPointID": "enrich-slot",
				"childPluginID":    targetChild,
				"interface":        "example.enrich.v1",
				"input":            map[string]any{"name": "signal-one"},
			})
			if err != nil || !invResp.OK {
				writeErr(fmt.Sprintf("extension.invoke failed: err=%v resp=%s", err, invResp.Error))
				return
			}
			subtitle = string(invResp.Data)
		}

		c := 1
		writeOK(map[string]any{
			"title":        "<script>bad</script>Dynamic Surface",
			"subtitle":     subtitle,
			"activeFilter": "all",
			"nextCursor":   "<b>c2</b>\n",
			"filters":      []map[string]any{{"id": "all", "label": "<i>All</i>", "count": c}},
			"items": []map[string]any{{
				"id":        "item-1",
				"title":     "<b>Entry One</b>",
				"subtitle":  subtitle,
				"badge":     "<p>Ready</p>",
				"badgeTone": "success",
				"mediaID":   mediaID,
				"actions": []map[string]any{{
					"id":                "run-one",
					"label":             "<b>Run</b>",
					"style":             "primary",
					"promptPlaceholder": "<i>Add note</i>",
					"params":            map[string]any{"step": 1},
				}},
			}},
		})

	case "surface_action":
		var in struct {
			ActionID string `json:"actionID"`
			MediaID  string `json:"mediaID"`
			EntityID string `json:"entityID"`
		}
		_ = json.Unmarshal(req.Payload, &in)
		outMedia := "../evil"
		if in.MediaID != "" {
			outMedia = in.MediaID
		}
		writeOK(map[string]any{
			"ok":      true,
			"message": "<b>Executed</b> " + in.ActionID + " " + in.EntityID,
			"refresh": true,
			"mediaID": outMedia,
			"payload": map[string]any{"done": true, "entityID": in.EntityID},
		})

	case "subtitle_search":
		var in struct {
			Title     string   `json:"title"`
			Languages []string `json:"languages"`
		}
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			writeErr(err.Error())
			return
		}
		lang := "en"
		if len(in.Languages) > 0 {
			lang = in.Languages[0]
		}
		writeOK(map[string]any{
			"results": []map[string]any{{
				"fileId":    "sub-1",
				"language":  lang,
				"release":   "<b>" + in.Title + "</b>.WEB",
				"rating":    9.2,
				"downloads": 420,
				"hashMatch": true,
			}},
		})

	case "subtitle_download":
		var in struct {
			FileID string `json:"fileId"`
		}
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			writeErr(err.Error())
			return
		}
		switch in.FileID {
		case "oversize":
			writeOK(map[string]any{"content": strings.Repeat("a", (2<<20)+16), "format": "srt"})
		case "invalid-utf8":
			// 0xff 0xfe is invalid UTF-8 when decoded from base64 ("//4=").
			writeOK(map[string]any{"contentBase64": "//4=", "format": "srt"})
		default:
			writeOK(map[string]any{
				"content": "1\n00:00:01,000 --> 00:00:03,000\nHello from WASM subtitle\n",
				"format":  "srt",
			})
		}

	case "run_scheduled_task":
		var in struct {
			ScheduleID string `json:"scheduleID"`
		}
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			writeErr(err.Error())
			return
		}
		// A scheduled task has no caller Profile; its grants scope these calls.
		for op, payload := range map[string]map[string]any{
			"catalog.search":      {"query": "alpha", "limit": 10},
			"playback.read_state": {"mediaID": "media-1"},
		} {
			if resp, err := invokeHost(op, payload); err != nil || !resp.OK {
				writeErr(fmt.Sprintf("%s: %v %s", op, err, resp.Error))
				return
			}
		}
		writeOK(map[string]any{
			"ok":             true,
			"summary":        "<b>Completed</b> " + in.ScheduleID,
			"itemsProcessed": 7,
		})

	case "on_event":
		var in struct {
			Event   string `json:"event"`
			MediaID string `json:"mediaID"`
		}
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			writeErr(err.Error())
			return
		}
		writeOK(map[string]any{
			"ok":      true,
			"handled": true,
			"summary": "<i>Handled</i> " + in.Event + ":" + in.MediaID,
		})

	case "metadata_search":
		var in struct {
			Query string `json:"query"`
			Year  int    `json:"year"`
		}
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			writeErr(err.Error())
			return
		}
		writeOK(map[string]any{
			"candidates": []map[string]any{{
				"externalID": "meta-42",
				"scheme":     "extdb",
				"title":      "<b>" + in.Query + "</b>",
				"year":       in.Year,
				"summary":    "<p>Detailed synopsis</p>",
				"imageURL":   "https://img.example.test/cover.jpg",
				"score":      1.5, // clamped by host
			}},
		})

	case "metadata_fetch":
		var in struct {
			ExternalID string `json:"externalID"`
		}
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			writeErr(err.Error())
			return
		}
		writeOK(map[string]any{
			"externalID": in.ExternalID,
			"title":      "<b>Fetched Work</b>",
			"year":       2025,
			"summary":    "<i>Enriched text</i>",
			"imageURL":   "https://img.example.test/full.jpg",
			"tags":       []string{"<b>featured</b>"},
		})

	case "handle_extension":
		var in struct {
			ParentPluginID string          `json:"parentPluginID"`
			Input          json.RawMessage `json:"input"`
		}
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			writeErr(err.Error())
			return
		}
		var body struct {
			TryRecurse bool   `json:"tryRecurse"`
			Name       string `json:"name"`
		}
		_ = json.Unmarshal(in.Input, &body)
		if body.TryRecurse {
			recResp, err := invokeHost("extension.invoke", map[string]any{
				"extensionPointID": "enrich-slot",
				"childPluginID":    "grandchild",
				"input":            map[string]any{"nested": true},
			})
			if err != nil {
				writeErr(err.Error())
				return
			}
			if !recResp.OK {
				writeErr(recResp.Error)
				return
			}
		}
		writeOK(map[string]any{
			"ok": true,
			"output": map[string]any{
				"handledBy": "cap-child",
				"parent":    in.ParentPluginID,
				"name":      body.Name,
			},
		})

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
		case "state-get":
			resp, err := invokeHost("state.get", map[string]any{"key": in.Inputs["key"]})
			if err != nil || !resp.OK {
				writeErr(fmt.Sprintf("%v %s", err, resp.Error))
				return
			}
			writeOK(map[string]any{"summary": string(resp.Data)})
		case "state-put":
			resp, err := invokeHost("state.put", map[string]any{"key": in.Inputs["key"], "value": map[string]string{"v": in.Inputs["val"]}})
			if err != nil || !resp.OK {
				writeErr(fmt.Sprintf("%v %s", err, resp.Error))
				return
			}
			writeOK(map[string]any{"summary": "saved"})
		case "state-delete":
			resp, err := invokeHost("state.delete", map[string]any{"key": in.Inputs["key"]})
			if err != nil || !resp.OK {
				writeErr(fmt.Sprintf("%v %s", err, resp.Error))
				return
			}
			writeOK(map[string]any{"summary": "deleted"})
		case "state-list":
			resp, err := invokeHost("state.list", map[string]any{"prefix": in.Inputs["prefix"]})
			if err != nil || !resp.OK {
				writeErr(fmt.Sprintf("%v %s", err, resp.Error))
				return
			}
			writeOK(map[string]any{"summary": string(resp.Data)})
		case "http-call":
			resp, err := invokeHost("http.request", map[string]any{
				"method":        "GET",
				"url":           in.Inputs["url"],
				"secretHeaders": map[string]string{"Authorization": "api_secret"},
			})
			if err != nil || !resp.OK {
				writeErr(fmt.Sprintf("%v %s", err, resp.Error))
				return
			}
			writeOK(map[string]any{"summary": string(resp.Data)})
		case "log-burst":
			for i := 0; i < 70; i++ {
				resp, err := invokeHost("log", map[string]any{
					"level":   "info",
					"message": fmt.Sprintf("msg-%d", i),
				})
				if err != nil || !resp.OK {
					writeErr(fmt.Sprintf("failed at %d: %v %s", i, err, resp.Error))
					return
				}
			}
			writeOK(map[string]any{"summary": "logged-70"})
		case "catalog-search":
			resp, err := invokeHost("catalog.search", map[string]any{"query": in.Inputs["query"], "limit": 10})
			if err != nil || !resp.OK {
				writeErr(fmt.Sprintf("%v %s", err, resp.Error))
				return
			}
			writeOK(map[string]any{"summary": string(resp.Data)})
		case "catalog-get":
			resp, err := invokeHost("catalog.get_media", map[string]any{"mediaID": in.Inputs["mediaID"]})
			if err != nil || !resp.OK {
				writeErr(fmt.Sprintf("%v %s", err, resp.Error))
				return
			}
			writeOK(map[string]any{"summary": string(resp.Data)})
		case "catalog-write-meta":
			resp, err := invokeHost("catalog.write_metadata", map[string]any{
				"mediaIDs": []string{in.Inputs["mediaID"]},
				"fields":   []map[string]any{{"name": "summary", "type": "text", "text": "Updated text"}},
			})
			if err != nil || !resp.OK {
				writeErr(fmt.Sprintf("%v %s", err, resp.Error))
				return
			}
			writeOK(map[string]any{"summary": string(resp.Data)})
		case "catalog-collections":
			cResp, err := invokeHost("catalog.create_collection", map[string]any{
				"libraryID": in.Inputs["libraryID"],
				"name":      "Curated Set",
			})
			if err != nil || !cResp.OK {
				writeErr(fmt.Sprintf("%v %s", err, cResp.Error))
				return
			}
			aResp, err := invokeHost("catalog.add_collection_media", map[string]any{
				"collectionID": "col-1",
				"mediaIDs":     []string{in.Inputs["mediaID"]},
			})
			if err != nil || !aResp.OK {
				writeErr(fmt.Sprintf("%v %s", err, aResp.Error))
				return
			}
			writeOK(map[string]any{"summary": string(aResp.Data)})
		case "catalog-artwork":
			resp, err := invokeHost("catalog.set_artwork", map[string]any{
				"mediaID":     in.Inputs["mediaID"],
				"slot":        "poster",
				"imageBase64": in.Inputs["imageBase64"],
			})
			if err != nil || !resp.OK {
				writeErr(fmt.Sprintf("%v %s", err, resp.Error))
				return
			}
			writeOK(map[string]any{"summary": "artwork-ok"})
		case "catalog-markers":
			count := 2
			if in.Inputs["oversize"] == "1" {
				count = 501
			}
			markers := make([]map[string]any, count)
			for i := range count {
				end := float64(i*10 + 5)
				markers[i] = map[string]any{
					"title":        fmt.Sprintf("Chapter %d", i+1),
					"segmentKind":  "intro",
					"startSeconds": float64(i * 10),
					"endSeconds":   end,
				}
			}
			resp, err := invokeHost("catalog.write_markers", map[string]any{
				"mediaID": in.Inputs["mediaID"],
				"method":  "chapters",
				"markers": markers,
			})
			if err != nil || !resp.OK {
				writeErr(fmt.Sprintf("%v %s", err, resp.Error))
				return
			}
			writeOK(map[string]any{"summary": string(resp.Data)})
		case "playback-sync":
			rResp, err := invokeHost("playback.read_state", map[string]any{"mediaID": in.Inputs["mediaID"]})
			if err != nil || !rResp.OK {
				writeErr(fmt.Sprintf("%v %s", err, rResp.Error))
				return
			}
			wResp, err := invokeHost("playback.set_watched", map[string]any{"mediaID": in.Inputs["mediaID"], "watched": true})
			if err != nil || !wResp.OK {
				writeErr(fmt.Sprintf("%v %s", err, wResp.Error))
				return
			}
			writeOK(map[string]any{"summary": string(rResp.Data)})
		default:
			writeOK(map[string]any{"summary": "ok:" + in.ActionID})
		}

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
