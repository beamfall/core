package server

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/capabilities"
)

// TestCompatHandshakeContractMatchesItsTypes keeps the published handshake
// shape (CORE-1945) in step with the body the handler decodes and the response
// it writes: every JSON member appears once, in declaration order.
func TestCompatHandshakeContractMatchesItsTypes(t *testing.T) {
	t.Parallel()
	var route *ManagementRouteContract
	for _, candidate := range ManagementRouteContracts() {
		if candidate.Method == http.MethodPost && candidate.Pattern == compatHandshakePath {
			route = &candidate
		}
	}
	if route == nil || route.Request == nil || route.Success == nil {
		t.Fatalf("handshake route contract = %+v, want request and success shapes", route)
	}
	if got, want := contractFieldNames(route.Request.BodyFields), jsonMemberNames(reflect.TypeFor[capabilities.ClientContract]()); got != want {
		t.Errorf("request body fields = %q, want %q", got, want)
	}
	if got, want := contractFieldNames(route.Success.Fields), jsonMemberNames(reflect.TypeFor[compatHandshakeResponse]()); got != want {
		t.Errorf("response fields = %q, want %q", got, want)
	}
	if route.Request.MaxBodyBytes != maxControlBody {
		t.Errorf("max body = %d, want %d", route.Request.MaxBodyBytes, maxControlBody)
	}
}

func contractFieldNames(fields []ManagementFieldContract) string {
	names := make([]string, len(fields))
	for i, field := range fields {
		names[i] = field.Name
	}
	return strings.Join(names, " ")
}

func jsonMemberNames(typ reflect.Type) string {
	names := make([]string, 0, typ.NumField())
	for field := range typ.Fields() {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		names = append(names, name)
	}
	return strings.Join(names, " ")
}
