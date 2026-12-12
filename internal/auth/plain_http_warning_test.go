package auth

import (
	"context"
	"testing"
)

func TestPlainHTTPPublicWarningRoundTrip(t *testing.T) {
	t.Parallel()
	base := context.Background()
	if PlainHTTPPublicWarning(base) {
		t.Fatal("a bare context must not carry the plain-HTTP public warning")
	}
	if !PlainHTTPPublicWarning(WithPlainHTTPPublicWarning(base)) {
		t.Fatal("WithPlainHTTPPublicWarning must mark the context")
	}
}
