package wasmrt

import (
	"encoding/json"
	"reflect"
	"testing"
)

func assertWireContractRoundTrip[T any](t *testing.T, name, canonicalJSON string) T {
	t.Helper()
	var val T
	if err := json.Unmarshal([]byte(canonicalJSON), &val); err != nil {
		t.Fatalf("%s: unmarshal canonical JSON: %v", name, err)
	}
	encoded, err := json.Marshal(val)
	if err != nil {
		t.Fatalf("%s: marshal round-trip: %v", name, err)
	}
	var wantAny, gotAny any
	if err := json.Unmarshal([]byte(canonicalJSON), &wantAny); err != nil {
		t.Fatalf("%s: unmarshal wantAny: %v", name, err)
	}
	if err := json.Unmarshal(encoded, &gotAny); err != nil {
		t.Fatalf("%s: unmarshal gotAny: %v", name, err)
	}
	if !reflect.DeepEqual(gotAny, wantAny) {
		t.Fatalf("%s: wire JSON mismatch:\n got: %s\nwant: %s", name, string(encoded), canonicalJSON)
	}
	return val
}

func TestABIWireContractGoldenFixtures(t *testing.T) {
	// Keep these canonical JSON payloads identical to
	// beamfall-plugin-sdk/wasmguest/abiv1/abi_contract_test.go.
	assertWireContractRoundTrip[ABIRequest](t, "ABIRequest", `{
		"abiVersion": 1,
		"operation": "parse_filename",
		"config": {"mode": "strict"},
		"payload": {"path": "/movies/Horizon.2024.mkv", "probe": {}}
	}`)
	assertWireContractRoundTrip[ABIResponse](t, "ABIResponse", `{
		"ok": true,
		"data": {"matched": true}
	}`)
	assertWireContractRoundTrip[HostCallRequest](t, "HostCallRequest", `{
		"method": "state.get",
		"payload": {"key": "cursor"}
	}`)
	assertWireContractRoundTrip[HostCallResponse](t, "HostCallResponse", `{
		"ok": true,
		"data": {"found": true}
	}`)

	assertWireContractRoundTrip[ParseFilenameRequest](t, "ParseFilenameRequest", `{
		"path": "/movies/Horizon.2024.mkv",
		"probe": {"HasVideo": true, "HasAudio": true, "DurationSeconds": 5400, "Tags": null}
	}`)
	assertWireContractRoundTrip[ParseFilenameRequest](t, "ParseFilenameRequestContext", `{
		"path": "/movies/Horizon.2024.mkv",
		"probe": {"HasVideo": true, "HasAudio": true, "DurationSeconds": 5400, "Tags": null},
		"context": {"directoryMediaFileCount": "single", "familyScope": "tv-anime"}
	}`)
	assertWireContractRoundTrip[ParseFilenameResponse](t, "ParseFilenameResponseFields", `{
		"matched": true,
		"parsed": {"Title": "Horizon", "Class": "movie", "Year": 2024, "Sequence": "", "Index": 0, "IndexEnd": 0, "PartGroup": "", "AbsoluteOrdinal": 0, "ProviderIDs": null, "HintSource": "", "VersionLabel": ""},
		"mediaFields": [{"name":"studio","text":"Example"}],
		"typedMediaFields": [{"name":"edition","text":"Extended"},{"name":"released","date":"2024-01-01T00:00:00Z"}]
	}`)
	assertWireContractRoundTrip[ParseFilenameResponse](t, "ParseFilenameResponse", `{
		"matched": true,
		"parsed": {"Title": "Horizon", "Class": "movie", "Year": 2024, "Sequence": "", "Index": 0, "IndexEnd": 0, "PartGroup": "", "AbsoluteOrdinal": 0, "ProviderIDs": null, "HintSource": "", "VersionLabel": ""}
	}`)
	assertWireContractRoundTrip[ParseFilenameBatchRequest](t, "ParseFilenameBatchRequest", `{
		"items": [{"path": "/a.mkv", "probe": {"HasVideo": false, "HasAudio": false, "DurationSeconds": 0, "Tags": null}}]
	}`)
	assertWireContractRoundTrip[ParseFilenameBatchResponse](t, "ParseFilenameBatchResponse", `{
		"results": [{"matched": true, "parsed": {"Title": "A", "Class": "", "Year": 0, "Sequence": "", "Index": 0, "IndexEnd": 0, "PartGroup": "", "AbsoluteOrdinal": 0, "ProviderIDs": null, "HintSource": "", "VersionLabel": ""}}]
	}`)

	assertWireContractRoundTrip[ScoreCandidateRequest](t, "ScoreCandidateRequest", `{
		"candidate": {"ID": "c-1", "Title": "Horizon", "Summary": "", "Year": 2024, "Artwork": null, "Sequence": 0, "Index": 0, "SequencePresent": false, "IndexPresent": false, "Popularity": 0, "OriginCountries": null, "SeasonCount": 0},
		"parsed": {"Title": "Horizon", "Class": "", "Year": 2024, "Sequence": "", "Index": 0, "IndexEnd": 0, "PartGroup": "", "AbsoluteOrdinal": 0, "ProviderIDs": null, "HintSource": "", "VersionLabel": ""}
	}`)
	assertWireContractRoundTrip[ScoreCandidateResponse](t, "ScoreCandidateResponse", `{
		"score": 0.95
	}`)
	assertWireContractRoundTrip[ScoreCandidateBatchRequest](t, "ScoreCandidateBatchRequest", `{
		"items": [{"candidate": {"ID": "c-1", "Title": "Horizon", "Summary": "", "Year": 2024, "Artwork": null, "Sequence": 0, "Index": 0, "SequencePresent": false, "IndexPresent": false, "Popularity": 0, "OriginCountries": null, "SeasonCount": 0}, "parsed": {"Title": "Horizon", "Class": "", "Year": 0, "Sequence": "", "Index": 0, "IndexEnd": 0, "PartGroup": "", "AbsoluteOrdinal": 0, "ProviderIDs": null, "HintSource": "", "VersionLabel": ""}}]
	}`)
	assertWireContractRoundTrip[ScoreCandidateBatchResponse](t, "ScoreCandidateBatchResponse", `{
		"scores": [0.95, 0.42]
	}`)

	assertWireContractRoundTrip[RunActionRequest](t, "RunActionRequest", `{
		"actionID": "sync-now",
		"inputs": {"library": "lib-1"}
	}`)
	assertWireContractRoundTrip[RunActionResponse](t, "RunActionResponse", `{
		"summary": "synced",
		"outputs": {"count": 3}
	}`)

	assertWireContractRoundTrip[FormatWebhookRequest](t, "FormatWebhookRequest", `{
		"event": "media.added",
		"title": "Horizon",
		"summary": "Added",
		"payload": {"mediaID": "m-1"}
	}`)
	assertWireContractRoundTrip[FormatWebhookResponse](t, "FormatWebhookResponse", `{
		"contentType": "application/json",
		"body": "{\"text\":\"Added\"}",
		"headers": {"X-Custom": "1"}
	}`)

	assertWireContractRoundTrip[SurfaceQueryRequest](t, "SurfaceQueryRequest", `{
		"surfaceID": "search",
		"query": "horizon",
		"filter": "all",
		"limit": 20,
		"mediaID": "m-1",
		"entityID": "e-1",
		"caller": {"profileID": "prof-1", "profileName": "Alice", "isOwner": true, "isAdmin": true, "locale": "en"}
	}`)
	assertWireContractRoundTrip[SurfaceQueryResponse](t, "SurfaceQueryResponse", `{
		"title": "Results",
		"emptyMessage": "None",
		"workflowSurfaceID": "wf-1",
		"filters": [{"id": "all", "label": "All", "count": 1}],
		"headerToggles": [{"id": "t1", "label": "Auto", "checked": true, "actionID": "toggle"}],
		"headerActions": [{"id": "a1", "label": "Run", "tone": "primary"}],
		"items": [{"id": "i1", "title": "Item 1", "mediaID": "m-1", "meta": [{"label": "Year", "value": "2024"}], "actions": [{"id": "pin", "label": "Pin"}]}]
	}`)

	assertWireContractRoundTrip[SurfaceActionRequest](t, "SurfaceActionRequest", `{
		"surfaceID": "search",
		"actionID": "pin",
		"payload": {"id": "i1"},
		"note": "fav",
		"mediaID": "m-1",
		"entityID": "e-1",
		"caller": {"profileID": "prof-1", "isOwner": false, "isAdmin": false}
	}`)
	assertWireContractRoundTrip[SurfaceActionResponse](t, "SurfaceActionResponse", `{
		"ok": true,
		"message": "Pinned",
		"refresh": true,
		"item": {"id": "i1", "title": "Item 1"}
	}`)

	assertWireContractRoundTrip[HandleExtensionRequest](t, "HandleExtensionRequest", `{
		"parentPluginID": "parent-plugin",
		"extensionPointID": "metadata-slot",
		"interface": "beamfall.metadata",
		"interfaceVersion": "1.0.0",
		"input": {"id": "m-1"}
	}`)
	assertWireContractRoundTrip[HandleExtensionResponse](t, "HandleExtensionResponse", `{
		"ok": true,
		"output": {"score": 0.9}
	}`)

	assertWireContractRoundTrip[SubtitleSearchRequest](t, "SubtitleSearchRequest", `{
		"osHash": "8e245d9679d31e12",
		"byteSize": 734003200,
		"title": "Horizon",
		"year": 2024,
		"sequence": 1,
		"index": 2,
		"languages": ["en", "es"]
	}`)
	assertWireContractRoundTrip[SubtitleSearchResponse](t, "SubtitleSearchResponse", `{
		"results": [{
			"fileId": "sub-123",
			"language": "en",
			"release": "Horizon.2024.1080p",
			"rating": 9.4,
			"downloads": 1200,
			"hashMatch": true,
			"sdh": true,
			"forced": true
		}]
	}`)
	assertWireContractRoundTrip[SubtitleDownloadRequest](t, "SubtitleDownloadRequest", `{
		"fileId": "sub-123"
	}`)
	assertWireContractRoundTrip[SubtitleDownloadResponse](t, "SubtitleDownloadResponse", `{
		"content": "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nHello\n",
		"format": "vtt"
	}`)

	assertWireContractRoundTrip[RunScheduledTaskRequest](t, "RunScheduledTaskRequest", `{
		"scheduleID": "nightly-sync",
		"triggeredAt": "2026-12-07T15:30:00Z",
		"payload": {"full": true}
	}`)
	assertWireContractRoundTrip[RunScheduledTaskResponse](t, "RunScheduledTaskResponse", `{
		"ok": true,
		"summary": "completed",
		"itemsProcessed": 18
	}`)

	assertWireContractRoundTrip[EventRequest](t, "EventRequest", `{
		"event": "playback.watched",
		"occurredAt": "2026-12-07T15:30:00Z",
		"mediaID": "m-1",
		"libraryID": "lib-1",
		"profileID": "prof-1",
		"payload": {"watched": true}
	}`)
	assertWireContractRoundTrip[EventResponse](t, "EventResponse", `{
		"ok": true,
		"handled": true,
		"summary": "scrobbled"
	}`)

	assertWireContractRoundTrip[MetadataSearchRequest](t, "MetadataSearchRequest", `{
		"query": "Horizon",
		"year": 2024,
		"mediaClass": "video",
		"externalIDs": {"tmdb": "550"},
		"limit": 10
	}`)
	assertWireContractRoundTrip[MetadataSearchResponse](t, "MetadataSearchResponse", `{
		"candidates": [{
			"externalID": "550",
			"scheme": "tmdb",
			"title": "Horizon",
			"year": 2024,
			"summary": "A voyage",
			"imageURL": "https://art.example.test/550.jpg",
			"score": 0.95,
			"fields": {"studio": "Example"}
		}]
	}`)
	assertWireContractRoundTrip[MetadataFetchRequest](t, "MetadataFetchRequest", `{
		"externalID": "550",
		"scheme": "tmdb",
		"mediaID": "m-1",
		"locale": "en"
	}`)
	assertWireContractRoundTrip[MetadataFetchResponse](t, "MetadataFetchResponse", `{
		"externalID": "550",
		"title": "Horizon",
		"year": 2024,
		"summary": "Detailed synopsis",
		"imageURL": "https://art.example.test/550.jpg",
		"externalIDs": {"imdb": "tt0000550"},
		"fields": [{"name": "studio", "type": "text", "text": "Example Pictures"}],
		"tags": ["sci-fi"]
	}`)

	// Hostcall envelopes
	assertWireContractRoundTrip[catalogSetArtworkRequest](t, "CatalogSetArtworkRequest", `{
		"mediaID": "m-1", "slot": "primary", "imageBase64": "cG5nZGF0YQ=="
	}`)
	assertWireContractRoundTrip[httpReqEnvelope](t, "HTTPRequest", `{
		"method": "POST",
		"url": "https://api.example.test/v1/items",
		"headers": {"Accept": "application/json"},
		"secretHeaders": {"X-Api-Key": "api-key"},
		"secretQuery": {"token": "query-token"},
		"body": "{\"q\":1}"
	}`)
	assertWireContractRoundTrip[httpRespEnvelope](t, "HTTPResponse", `{
		"statusCode": 200,
		"headers": {"Content-Type": "application/json"},
		"body": "{\"ok\":true}"
	}`)

	assertWireContractRoundTrip[stateGetEnvelope](t, "StateGetResponse", `{
		"found": true,
		"entry": {"key": "cursor", "value": {"page": 2}, "updatedAt": "2026-12-07T12:00:00Z"}
	}`)
	assertWireContractRoundTrip[extIDLookupReq](t, "ExternalIDLookupRequest", `{
		"queries": [{"scheme": "tmdb", "value": "550"}]
	}`)
	assertWireContractRoundTrip[extIDLookupResp](t, "ExternalIDLookupResponse", `{
		"matches": {"tmdb:550": "media-550"}
	}`)
	assertWireContractRoundTrip[createColEnvelope](t, "CatalogCreateCollectionResponse", `{
		"collection": {"id": "col-1", "libraryID": "lib-1", "name": "Favorites", "itemCount": 2}
	}`)
	assertWireContractRoundTrip[CatalogMediaItem](t, "CatalogMediaSummary", `{
		"id": "m-1",
		"libraryID": "lib-1",
		"title": "Horizon",
		"year": 2024,
		"mediaClass": "video",
		"externalIDs": {"tmdb": "550"},
		"fields": {"studio": "Example"}
	}`)
	assertWireContractRoundTrip[PlaybackState](t, "PlaybackState", `{
		"mediaID": "m-1",
		"found": true,
		"positionSeconds": 120,
		"durationSeconds": 5400,
		"watched": false,
		"playCount": 1,
		"updatedAt": "2026-12-07T12:00:00Z"
	}`)
	assertWireContractRoundTrip[WASMExtensionBinding](t, "ExtensionDescriptor", `{
		"parentPluginID": "parent-plugin",
		"extensionPointID": "metadata-slot",
		"childPluginID": "child-meta",
		"interface": "beamfall.metadata",
		"interfaceVersion": "1.0.0"
	}`)
	assertWireContractRoundTrip[extInvokeReq](t, "ExtensionInvokeRequest", `{
		"childPluginID": "child-meta",
		"extensionPointID": "metadata-slot",
		"interface": "beamfall.metadata",
		"input": {"id": "m-1"}
	}`)
	assertWireContractRoundTrip[WASMExtensionInvokeResponse](t, "ExtensionInvokeResponse", `{
		"ok": true,
		"output": {"score": 1},
		"durationMS": 12,
		"capabilityOK": true
	}`)
}

// TestABIWireContractHostOnlyFixtures covers envelopes the SDK set does not.
func TestABIWireContractHostOnlyFixtures(t *testing.T) {
	assertWireContractRoundTrip[extensionListRequest](t, "ExtensionListRequest", `{
		"extensionPointID":"metadata-slot"
	}`)
	assertWireContractRoundTrip[extensionListResult](t, "ExtensionListResult", `{
		"extensions":[{"parentPluginID":"parent-plugin","extensionPointID":"metadata-slot","childPluginID":"child-meta","interface":"beamfall.metadata","interfaceVersion":"1.0.0"}]
	}`)
}
