package server

import "net/http"

// ManagementRouteContract is the producer-owned first-party management route
// registry consumed by both wire-contract publishers. Route-specific request,
// response, authorization, limits, and errors live beside the server route so
// a new transport cannot silently bypass publication.
type ManagementRouteContract struct {
	Method        string                           `json:"method"`
	Pattern       string                           `json:"pattern"`
	Note          string                           `json:"note"`
	Authorization string                           `json:"authorization,omitempty"`
	Request       *ManagementRouteRequestContract  `json:"request,omitempty"`
	Success       *ManagementRouteResponseContract `json:"success,omitempty"`
	Errors        []ManagementRouteErrorContract   `json:"errors,omitempty"`
}

type ManagementRouteRequestContract struct {
	ContentType     string                    `json:"contentType"`
	MaxBodyBytes    int64                     `json:"maxBodyBytes,omitempty"`
	PathFields      []ManagementFieldContract `json:"pathFields,omitempty"`
	MultipartFields []ManagementFieldContract `json:"multipartFields,omitempty"`
	// BodyFields are the members of an application/json request body.
	BodyFields []ManagementFieldContract `json:"bodyFields,omitempty"`
}

type ManagementRouteResponseContract struct {
	Status      int                       `json:"status"`
	ContentType string                    `json:"contentType"`
	Fields      []ManagementFieldContract `json:"fields"`
}

type ManagementFieldContract struct {
	Name                 string   `json:"name"`
	Type                 string   `json:"type"`
	Required             bool     `json:"required"`
	MinimumInteger       *int64   `json:"minimumInteger,omitempty"`
	MaxBytes             int64    `json:"maxBytes,omitempty"`
	MaxPixels            int      `json:"maxPixels,omitempty"`
	AcceptedContentTypes []string `json:"acceptedContentTypes,omitempty"`
}

type ManagementRouteErrorContract struct {
	Status   int      `json:"status"`
	Messages []string `json:"messages"`
}

var artworkYearMinimum int64

var managementRouteContracts = []ManagementRouteContract{
	{Method: http.MethodGet, Pattern: serviceAdminPath, Note: "List notification service grants (admin)", Authorization: "manager-admin-session"},
	{Method: http.MethodPost, Pattern: serviceAdminPath, Note: "Decide a notification service grant (admin)", Authorization: "manager-admin-session"},
	{Method: http.MethodPost, Pattern: "/api/setup", Note: "First-run setup bootstrap (admin password, first Library, owner Profile)"},
	{
		Method:        http.MethodPost,
		Pattern:       createMediaArtworkRoutePattern,
		Note:          "Create Media from an unmatched-review record and pin uploaded poster artwork",
		Authorization: "manager-admin-session",
		Request: &ManagementRouteRequestContract{
			ContentType:  "multipart/form-data",
			MaxBodyBytes: maxArtworkUploadBody,
			PathFields: []ManagementFieldContract{
				{Name: "recordID", Type: "string", Required: true},
			},
			MultipartFields: []ManagementFieldContract{
				{Name: "libraryID", Type: "string", Required: true},
				{Name: "title", Type: "string", Required: true},
				{Name: "year", Type: "integer", MinimumInteger: &artworkYearMinimum},
				{
					Name:                 "artwork",
					Type:                 "binary",
					Required:             true,
					MaxBytes:             maxArtworkUploadBytes,
					MaxPixels:            maxArtworkPixels,
					AcceptedContentTypes: []string{"image/jpeg", "image/png"},
				},
			},
		},
		Success: &ManagementRouteResponseContract{
			Status:      http.StatusCreated,
			ContentType: "application/json",
			Fields: []ManagementFieldContract{
				{Name: "mediaID", Type: "string", Required: true},
			},
		},
		Errors: []ManagementRouteErrorContract{
			{
				Status: http.StatusBadRequest,
				Messages: []string{
					"recordID, libraryID, and title are required",
					"artwork is required",
					"could not read artwork",
					"invalid multipart body",
				},
			},
			{Status: http.StatusUnauthorized, Messages: []string{"invalid session"}},
			{Status: http.StatusForbidden, Messages: []string{"manager role required"}},
			{Status: http.StatusConflict, Messages: []string{"unmatched record was resolved by a different request"}},
			{Status: http.StatusRequestEntityTooLarge, Messages: []string{"artwork is too large"}},
			{
				Status: http.StatusUnsupportedMediaType,
				Messages: []string{
					"Content-Type must be multipart/form-data",
					"artwork must be a valid JPEG or PNG image",
				},
			},
			{Status: http.StatusInternalServerError, Messages: []string{"could not create Media with artwork"}},
			{
				Status: http.StatusServiceUnavailable,
				Messages: []string{
					"artwork upload unavailable",
					"privileged audit unavailable",
				},
			},
		},
	},
	{Method: http.MethodPost, Pattern: "/api/web/enroll", Note: "Enroll a web device session"},
	{Method: http.MethodPost, Pattern: "/api/web/logout", Note: "Logout a web device session"},
	{Method: http.MethodPost, Pattern: "/api/web/promote", Note: "Promote a web session to Admin Session"},
	{Method: http.MethodPost, Pattern: "/api/web/session/renew", Note: "Renew a web session from its device credential"},
	{Method: http.MethodPost, Pattern: "/api/device/session", Note: "Issue a fixed device session from the device credential"},
	{Method: http.MethodPost, Pattern: "/api/web/admin-signin", Note: "Sign in a web device with the admin password"},
	{Method: http.MethodPost, Pattern: "/api/web/signin-security", Note: "Switch Home or Strict sign-in security with the admin password"},
	{Method: http.MethodGet, Pattern: "/api/web/oidc/status", Note: "Report whether OpenID Connect Single Sign-On is enabled and its provider label"},
	{Method: http.MethodPost, Pattern: "/api/web/oidc/start", Note: "Start an OIDC PKCE authorization transaction and return the provider redirect URL"},
	{Method: http.MethodGet, Pattern: "/api/web/oidc/callback", Note: "Complete the OIDC authorization-code callback, verify the ID token, and enroll a linked web session"},
	{Method: http.MethodPost, Pattern: "/api/web/oidc/links", Note: "Link an OIDC issuer subject to a local Profile (admin)"},
	{Method: http.MethodDelete, Pattern: "/api/web/oidc/links", Note: "Remove an OIDC subject link from its Profile (admin)"},
	{Method: http.MethodPost, Pattern: "/api/beam/offers", Note: "Create a Beam offer for device pairing"},
	{Method: http.MethodPost, Pattern: "/api/beam/claims", Note: "Claim a Beam offer (device pairing)"},
	{Method: http.MethodPost, Pattern: "/api/pairing-codes", Note: "Generate a pairing code for device enrollment"},
	{Method: http.MethodPost, Pattern: "/api/enroll", Note: "Enroll a native device"},
	{Method: http.MethodPost, Pattern: "/api/admin-signin", Note: "Sign in a native device with the admin password"},
	{Method: http.MethodPost, Pattern: "/api/party/join", Note: "Join a party session as a guest with its join code"},
	{Method: http.MethodGet, Pattern: "/api/party/guest", Note: "Read the party session as its guest sees it"},
	{Method: http.MethodGet, Pattern: "/api/party/guest/search", Note: "Search the party session's Media as a guest"},
	{Method: http.MethodPost, Pattern: "/api/party/guest/request", Note: "Request a Media entry as a party guest"},
	{Method: http.MethodPost, Pattern: "/api/party/guest/cancel", Note: "Cancel a party guest's own pending or waiting entry"},
	{Method: http.MethodGet, Pattern: "/api/guest-links", Note: "List guest links"},
	{Method: http.MethodPost, Pattern: "/api/guest-links", Note: "Create a guest link to one Media or Entity"},
	{Method: http.MethodPost, Pattern: "/api/guest-links/stop", Note: "Stop a guest link and end its playback"},
	{Method: http.MethodPost, Pattern: "/api/guest/open", Note: "Open a guest link with its password"},
	{Method: http.MethodGet, Pattern: "/api/guest/view", Note: "Read the shared item as the link's guest"},
	{Method: http.MethodPost, Pattern: "/api/guest/playback-info", Note: "Resolve playback for a guest link's Media"},
	{Method: http.MethodPost, Pattern: "/api/guest/heartbeat", Note: "Keep or release a guest's viewer place"},
	{Method: http.MethodGet, Pattern: "/api/guest/artwork/", Note: "Serve artwork for a guest link's Media"},
	{Method: http.MethodPost, Pattern: "/api/pairing-requests", Note: "Request device pairing: returns a short code for an administrator to approve"},
	{Method: http.MethodPost, Pattern: "/api/pairing-requests/poll", Note: "Poll a device pairing request with its request secret; delivers the enrollment once approved"},
	{Method: http.MethodPost, Pattern: "/api/pairing-requests/regenerate", Note: "Replace a pending device pairing request's code and request secret"},
	{Method: http.MethodPost, Pattern: "/api/pairing-requests/cancel", Note: "Withdraw a device pairing request with its request secret"},
	{Method: http.MethodGet, Pattern: "/api/pairing-requests", Note: "List pending device pairing requests (admin)"},
	{Method: http.MethodPost, Pattern: "/api/pairing-requests/approve", Note: "Approve a pending device pairing request (admin)"},
	{Method: http.MethodPost, Pattern: "/api/pairing-requests/deny", Note: "Deny a pending device pairing request (admin)"},
	{Method: http.MethodPost, Pattern: "/api/group/calibrate", Note: "Calibrate group watch sync"},
	{Method: http.MethodGet, Pattern: "/api/manifest", Note: "Navigation Manifest: server-side layout and section configuration"},
	{
		Method:        http.MethodGet,
		Pattern:       subscriptionExportPath,
		Note:          "Download every Subscription in visible, unsealed Libraries as OPML 2.0, without auth references, URL userinfo or feeds on this server. By default only clean http(s) feed URLs (no auth reference, userinfo, query or fragment) are exported; includePrivate=true adds the rest with their complete URL and no stored title.",
		Authorization: "manager-session",
		Success: &ManagementRouteResponseContract{
			Status:      http.StatusOK,
			ContentType: subscriptionExportContentType,
		},
		Errors: []ManagementRouteErrorContract{
			{Status: http.StatusUnauthorized, Messages: []string{"invalid session"}},
			{Status: http.StatusForbidden, Messages: []string{"manager session required"}},
			{Status: http.StatusInternalServerError, Messages: []string{"could not export subscriptions"}},
			{Status: http.StatusServiceUnavailable, Messages: []string{"subscription export unavailable"}},
		},
	},
	{Method: http.MethodGet, Pattern: "/api/events", Note: "SSE event fanout: real-time server events for Console/Manage UIs"},
	{
		Method:  http.MethodPost,
		Pattern: compatHandshakePath,
		Note: "Client compatibility handshake (ADR-0063): a client posts its build contract and gets the server's decision. " +
			"Without a credential the server answers decision=bootstrap and reads no body. decision is the closed vocabulary " +
			"bootstrap|compatible|degraded|client-too-old|server-too-old|server-installation-inconsistent; decisionID is set " +
			"only when the decision was recorded, and the client sends it back on later requests. A type T[] is a JSON " +
			"array of T and integer[2] a [min, max] revision pair.",
		Authorization: "optional-session",
		Request: &ManagementRouteRequestContract{
			ContentType:  "application/json",
			MaxBodyBytes: maxControlBody,
			BodyFields: []ManagementFieldContract{
				{Name: "surface", Type: "string", Required: true},
				{Name: "appVersion", Type: "string", Required: true},
				{Name: "buildID", Type: "string", Required: true},
				{Name: "artifactHash", Type: "string", Required: true},
				{Name: "coreContractRevRange", Type: "integer[2]", Required: true},
				{Name: "renderingContractRevRange", Type: "integer[2]", Required: true},
				{Name: "renderingStamps", Type: "string[]"},
				{Name: "fixedVocabularies", Type: "string[]"},
				{Name: "requestedCapabilities", Type: "string[]"},
				{Name: "developerAPIMajor", Type: "integer"},
			},
		},
		Success: &ManagementRouteResponseContract{
			Status:      http.StatusOK,
			ContentType: "application/json",
			Fields: []ManagementFieldContract{
				{Name: "decision", Type: "string", Required: true},
				{Name: "decisionID", Type: "string"},
				{Name: "reasonCode", Type: "string"},
				{Name: "disabledCapabilities", Type: "string[]"},
				{Name: "messageClass", Type: "string", Required: true},
			},
		},
		Errors: []ManagementRouteErrorContract{
			{Status: http.StatusBadRequest, Messages: []string{"invalid JSON body"}},
			{Status: http.StatusUnauthorized, Messages: []string{"invalid session"}},
			{Status: http.StatusConflict, Messages: []string{profileMismatchRESTMessage}},
			{Status: http.StatusRequestEntityTooLarge, Messages: []string{"request body too large"}},
			{Status: http.StatusUnsupportedMediaType, Messages: []string{"Content-Type must be application/json"}},
			{
				Status: http.StatusServiceUnavailable,
				Messages: []string{
					"device surface unavailable",
					"compatibility policy changed; retry",
				},
			},
		},
	},
}

// ManagementRouteContracts returns a detached copy of the server-owned
// first-party management registry.
func ManagementRouteContracts() []ManagementRouteContract {
	contracts := make([]ManagementRouteContract, len(managementRouteContracts))
	for i, route := range managementRouteContracts {
		contracts[i] = route
		if route.Request != nil {
			request := *route.Request
			request.PathFields = cloneManagementFields(route.Request.PathFields)
			request.MultipartFields = cloneManagementFields(route.Request.MultipartFields)
			request.BodyFields = cloneManagementFields(route.Request.BodyFields)
			contracts[i].Request = &request
		}
		if route.Success != nil {
			success := *route.Success
			success.Fields = cloneManagementFields(route.Success.Fields)
			contracts[i].Success = &success
		}
		contracts[i].Errors = make([]ManagementRouteErrorContract, len(route.Errors))
		for errorIndex, routeError := range route.Errors {
			contracts[i].Errors[errorIndex] = routeError
			contracts[i].Errors[errorIndex].Messages = append([]string(nil), routeError.Messages...)
		}
	}
	return contracts
}

func cloneManagementFields(fields []ManagementFieldContract) []ManagementFieldContract {
	cloned := make([]ManagementFieldContract, len(fields))
	for i, field := range fields {
		cloned[i] = field
		cloned[i].AcceptedContentTypes = append([]string(nil), field.AcceptedContentTypes...)
	}
	return cloned
}
