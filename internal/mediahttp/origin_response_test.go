package mediahttp

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type interruptedOrigin struct {
	*strings.Reader
	reads int
}

func (f *interruptedOrigin) Read(_ []byte) (int, error) { f.reads++; return 0, io.ErrUnexpectedEOF }

func TestOriginResponse(t *testing.T) {
	for _, tc := range []struct {
		method, byteRange string
		code              int
		body              string
	}{
		{"GET", "", 200, "abcdef"}, {"GET", "bytes=1-2", 206, "bc"}, {"GET", "bytes=-2", 206, "ef"}, {"HEAD", "", 200, ""}, {"GET", "bytes=8-9", 416, ""},
	} {
		r := httptest.NewRequest(tc.method, "/fixture", nil)
		if tc.byteRange != "" {
			r.Header.Set("Range", tc.byteRange)
		}
		w := httptest.NewRecorder()
		serveOriginContent(w, r, "test.flac", time.Time{}, strings.NewReader("abcdef"))
		if w.Code != tc.code || tc.code != 416 && w.Body.String() != tc.body {
			t.Fatal(tc, w.Code, w.Body.String())
		}
		f := &interruptedOrigin{Reader: strings.NewReader("abcdef")}
		w = httptest.NewRecorder()
		serveOriginContent(w, r, "test.flac", time.Time{}, f)
		if tc.method == "HEAD" || tc.code == 416 {
			if w.Code != tc.code || f.reads != 0 {
				t.Fatal("unexpected read", tc)
			}
		} else if f.reads == 0 || w.Code != 503 || w.Header().Get("Content-Range") != "" || w.Header().Get("Content-Length") != "" || w.Body.String() != "origin unavailable\n" {
			t.Fatal("early success", tc, w.Code, w.Header())
		}
	}
}

func TestOriginMultipart(t *testing.T) {
	r := httptest.NewRequest("GET", "/fixture", nil)
	r.Header.Set("Range", "bytes=0-0,2-2")
	w := httptest.NewRecorder()
	serveOriginContent(w, r, "test.flac", time.Time{}, &interruptedOrigin{Reader: strings.NewReader("abcdef")})
	if w.Code != 503 || w.Body.String() != "origin unavailable\n" {
		t.Fatal(w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	serveOriginContent(w, r, "test.flac", time.Time{}, strings.NewReader("abcdef"))
	if w.Code != 206 || !strings.Contains(w.Body.String(), "\r\n\r\na\r\n") || !strings.Contains(w.Body.String(), "\r\n\r\nc\r\n") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestOriginRangeLimit(t *testing.T) {
	r := httptest.NewRequest("GET", "/fixture", nil)
	for _, request := range []string{"bytes=" + strings.Repeat("-0,", 100) + "0-0", "bytes=-0,-0", "bytes=-00", "bytes=-+0", "bytes=-+0,0-0"} {
		r.Header.Set("Range", request)
		w := httptest.NewRecorder()
		serveOriginContent(w, r, "test.flac", time.Time{}, strings.NewReader("abcdef"))
		if w.Code != 416 || w.Header().Get("Content-Range") != "bytes */6" {
			t.Fatal(w.Code, w.Header())
		}
	}
}
