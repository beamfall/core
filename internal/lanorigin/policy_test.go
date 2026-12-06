package lanorigin

import (
	"errors"
	"net/http"
	"testing"
)

func TestRequestPolicyRejectsEscapesManagementAndRoutingHeaders(t *testing.T) {
	policy := testPolicy()
	for _, request := range []Request{
		{Method: "GET", Target: "/management/status"},
		{Method: "GET", Target: "/auto/../management"},
		{Method: "GET", Target: "/auto/%2e%2e/management"},
		{Method: "GET", Target: "/auto/%252e%252e/management"},
		{Method: "GET", Target: "/auto/%00stream"},
		{Method: "GET", Target: "//metadata.internal/latest"},
		{Method: "GET", Target: "http://metadata.internal/latest"},
		{Method: "GET", Target: "/auto/v1?ticket=secret"},
		{Method: "GET", Target: "/auto/v1", Header: http.Header{"Host": {"metadata.internal"}}},
		{Method: "GET", Target: "/auto/v1", Header: http.Header{"X-Forwarded-Host": {"metadata.internal"}}},
	} {
		if err := validateRequest(policy, request); !errors.Is(err, ErrBindingRefused) {
			t.Fatalf("validateRequest(%+v) = %v", request, err)
		}
	}
}

func TestRequestPolicyAllowsOnlyEnrolledRouteQueryAndHeaders(t *testing.T) {
	request := Request{
		Method: "GET", Target: "/auto/v7?profile=mobile",
		Header: http.Header{"Authorization": {"Bearer secret"}, "X-Device-Ticket": {"opaque"}},
	}
	if err := validateRequest(testPolicy(), request); err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-Unapproved", "value")
	if err := validateRequest(testPolicy(), request); !errors.Is(err, ErrBindingRefused) {
		t.Fatalf("unapproved header error = %v", err)
	}
}
