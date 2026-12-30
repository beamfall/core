//go:build !beamfall_appstore

// The plugin surface in these replays is not an official signed one, so an
// App Store build refuses it; the allowance code is the same in both builds.

package graph

import (
	"testing"

	"github.com/beamfall/core/internal/store/storetest"
)

// CORE-4262: these tests replay, verbatim, documents that shipped native
// clients send and that name a shape core never declared. They hold the
// legacyNativeArguments and legacyNativeSelections allowances in
// declared_shape.go; delete each with its allowance once the clients repin.

// applePluginSurfaceQueryDocument is PluginSurfaceQuery from apple-ui
// Sources/BeamfallKit/BeamfallClient+PluginSurfaces.swift (df89a55).
const applePluginSurfaceQueryDocument = `query PluginSurfaceQuery(
  $pluginID: String!
  $surfaceID: String!
  $query: String
  $filter: String
  $cursor: String
  $limit: Int
  $mediaID: String
  $entityID: String
  $locale: String
) {
  pluginSurfaceQuery(
    pluginID: $pluginID
    surfaceID: $surfaceID
    query: $query
    filter: $filter
    cursor: $cursor
    limit: $limit
    mediaID: $mediaID
    entityID: $entityID
    locale: $locale
  ) {
    title
    subtitle
    emptyMessage
    workflowSurfaceID
    activeFilter
    nextCursor
    filters { id label count }
    headerToggles {
      id
      actionID
      label
      description
      checked
      payload
    }
    headerActions {
      id
      label
      tone
      style
      disabled
      confirmMessage
      promptLabel
      promptPlaceholder
      payload
      params
    }
    items {
      id
      title
      subtitle
      description
      imageURL
      badgeLabel
      badge
      badgeTone
      mediaID
      meta { label value }
      actions {
        id
        label
        tone
        style
        disabled
        confirmMessage
        promptLabel
        promptPlaceholder
        payload
        params
      }
    }
  }
}`

// androidPluginSurfaceQueryDocument is pluginSurfaceQuery from android-ui
// kit/src/main/kotlin/com/beamfall/kit/BeamfallClient.kt (dadbe74).
const androidPluginSurfaceQueryDocument = `query PluginSurfaceQuery(
  $pluginID: String!
  $surfaceID: String!
  $query: String
  $filter: String
  $cursor: String
  $limit: Int
  $locale: String
  $mediaID: String
  $entityID: String
) {
  pluginSurfaceQuery(
    pluginID: $pluginID
    surfaceID: $surfaceID
    query: $query
    filter: $filter
    cursor: $cursor
    limit: $limit
    locale: $locale
    mediaID: $mediaID
    entityID: $entityID
  ) {
    title
    subtitle
    emptyMessage
    workflowSurfaceID
    filters { id label count }
    activeFilter
    headerActions {
      id
      label
      tone
      style
      confirmMessage
      promptLabel
      promptPlaceholder
      disabled
      payload
      params
    }
    headerToggles { id actionID label description checked payload }
    items {
      id
      title
      subtitle
      description
      imageURL
      badgeLabel
      badge
      badgeTone
      mediaID
      meta { label value }
      actions {
        id
        label
        tone
        style
        confirmMessage
        promptLabel
        promptPlaceholder
        disabled
        payload
        params
      }
    }
    nextCursor
  }
}`

// appleExperienceManifestSupplementDocument is ExperienceManifestSupplement
// from beamfall-apple Sources/BeamfallMobile/MobileExperienceMode.swift
// (f7c3753a).
const appleExperienceManifestSupplementDocument = `query ExperienceManifestSupplement {
  libraries {
    id
    icon
    defaultIcon
    previewClips
  }
  navigationManifest {
    layouts {
      id
      role
      entityKind
      sections {
        id
        kind
        artworkSlot
        filters {
          id
          label
        }
        source {
          kind
          entityKind
          seed
          value
        }
      }
    }
  }
}`

// TestLegacyNativePluginSurfaceQueryCursorIsIgnored: the native
// pluginSurfaceQuery documents bind cursor, which core never declared or read.
// The request runs and the resolver sees every declared argument.
func TestLegacyNativePluginSurfaceQueryCursorIsIgnored(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, document string }{
		{"apple-ui", applePluginSurfaceQueryDocument},
		{"android-ui", androidPluginSurfaceQueryDocument},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := newTestHandler(t)
			surfaces := &fakePluginSurfaceService{}
			handler.SetPluginSurfaceService(surfaces)
			vars := map[string]any{"pluginID": "requests", "surfaceID": "queue", "filter": "open", "cursor": "page-2", "limit": 10}
			resp := decodeGraphResponse(t, postGraphQL(t, handler, authorizeViewer, tc.document, vars).Body.Bytes())
			if len(resp.Errors) != 0 {
				t.Fatalf("errors = %#v; want the shipped document to run", resp.Errors)
			}
			if surfaces.lastQueryPlug != "requests" || surfaces.lastQuery.SurfaceID != "queue" || surfaces.lastQuery.Filter != "open" || surfaces.lastQuery.Limit != 10 {
				t.Fatalf("resolver saw plugin %q request %+v; want requests/queue filter open limit 10", surfaces.lastQueryPlug, surfaces.lastQuery)
			}
		})
	}
}

// TestLegacyNativeSectionFilterIDIsIgnored: the BeamfallMobile supplement
// selects navigationManifest.layouts.sections.filters { id }, which a section
// filter never declared. The request runs; libraries needs an Admin session.
func TestLegacyNativeSectionFilterIDIsIgnored(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	openManagerAdminSession(t, st)
	resp := decodeGraphResponse(t, postGraphQL(t, handler, authorizeManager, appleExperienceManifestSupplementDocument, nil).Body.Bytes())
	if len(resp.Errors) != 0 {
		t.Fatalf("errors = %#v; want the shipped document to run", resp.Errors)
	}
	if _, ok := resp.Data["navigationManifest"]; !ok {
		t.Fatalf("data = %#v; want navigationManifest", resp.Data)
	}
}

// TestLegacyNativeAllowancesStayNarrow: an allowance covers exactly its
// named argument or field; another undeclared name on the same field or
// path is still refused.
func TestLegacyNativeAllowancesStayNarrow(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t)
	handler.SetPluginSurfaceService(&fakePluginSurfaceService{})
	for _, tc := range []struct{ name, query, want string }{
		{"pluginSurfaceQuery argument", `query { pluginSurfaceQuery(pluginID: "p", surfaceID: "s", cursor: "c", page: 2) { title } }`, `undeclared argument "page" on field "pluginSurfaceQuery"`},
		{"cursor on another field", `query { pluginSurfaces(cursor: "c") { pluginID } }`, `undeclared argument "cursor" on field "pluginSurfaces"`},
		{"section filter field", `query { navigationManifest { layouts { sections { filters { id count } } } } }`, `undeclared field "count" selected on "navigationManifest.layouts.sections.filters"`},
		{"id elsewhere", `query { navigationManifest { layouts { sections { source { id } } } } }`, `undeclared field "id" selected on "navigationManifest.layouts.sections.source"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireSingleInvalid(t, decodeGraphResponse(t, postGraphQL(t, handler, authorizeViewer, tc.query, nil).Body.Bytes()), tc.want)
		})
	}
}
