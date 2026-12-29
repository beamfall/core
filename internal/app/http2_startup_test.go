package app

import (
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/remoteaccess"
	"github.com/beamfall/core/internal/store"
	"golang.org/x/net/http2"
)

func TestTLSMuxAndConfigureServerNegotiatesHTTP2(t *testing.T) {
	// Not parallel: it has a short network deadline.
	id, err := remoteaccess.LoadOrCreateSelfSigned(filepath.Join(t.TempDir(), "tls"))
	if err != nil {
		t.Fatal(err)
	}
	tlsConf := id.TLSConfig()
	if !slices.Equal(tlsConf.NextProtos, []string{"h2", "http/1.1"}) {
		t.Fatalf("selfSigned.TLSConfig().NextProtos = %v, want [h2 http/1.1]", tlsConf.NextProtos)
	}
	composed := id.ComposeWithACME(&tls.Config{MinVersion: tls.VersionTLS12}, "example.com")
	if !slices.Equal(composed.NextProtos, []string{"h2", "http/1.1"}) {
		t.Fatalf("ComposeWithACME.NextProtos = %v, want [h2 http/1.1]", composed.NextProtos)
	}

	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln := remoteaccess.NewTLSMuxListener(raw, tlsConf)
	defer ln.Close()

	srv := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		TLSConfig:         tlsConf,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "ok")
		}),
	}
	if err := http2.ConfigureServer(srv, &http2.Server{}); err != nil { //nolint:staticcheck // explicit HTTP/2 registration for TLSMuxListener.Serve
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	client := &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			ForceAttemptHTTP2: true,
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true, // #nosec G402 -- test self-signed cert
				NextProtos:         []string{"h2", "http/1.1"},
			},
		},
	}
	resp, err := client.Get("https://" + raw.Addr().String() + "/")
	if err != nil {
		t.Fatalf("HTTPS GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.Proto != "HTTP/2.0" {
		t.Fatalf("negotiated Proto = %q, want HTTP/2.0", resp.Proto)
	}
}

func TestAppNewSweepsExpiredBackupUploadsAtBoot(t *testing.T) {
	ctx := t.Context()
	cfg := testConfig(t)
	st, err := store.Open(ctx, cfg.DataDir, store.Options{
		SeedDevelopmentData:               true,
		EnableEncryptedLibraryDBLifecycle: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryBacking(ctx, "library-local", true, true); err != nil {
		_ = st.Close()
		t.Fatal(err)
	}
	cipher := passthroughAppDBCipher{}
	if err := st.UnsealEncryptedLibraryDB(ctx, "library-local", cipher); err != nil {
		_ = st.Close()
		t.Fatal(err)
	}
	if err := st.SetBackupIngestPolicy(ctx, store.BackupIngestPolicy{
		ProfileID:  "profile-default",
		LibraryID:  "library-local",
		QuotaBytes: 1 << 20,
		UpdatedAt:  time.Now().UTC(),
	}); err != nil {
		_ = st.Close()
		t.Fatal(err)
	}
	past := time.Now().UTC().Add(-store.BackupUploadTTL - time.Hour)
	session, err := st.CreateBackupUpload(ctx, store.BackupUploadCreate{
		LibraryID:   "library-local",
		ProfileID:   "profile-default",
		SHA256:      strings.Repeat("a", 64),
		SizeBytes:   4,
		ContentType: "image/jpeg",
		Filter:      store.LibraryFilter{AllLibraries: true},
	}, past)
	if err != nil {
		_ = st.Close()
		t.Fatal(err)
	}
	if err := st.SealEncryptedLibraryDB(ctx, "library-local", cipher); err != nil {
		_ = st.Close()
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	appInst, err := New(ctx, cfg, nil, nil)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	defer appInst.Close()

	if _, err := appInst.store.BackupUpload(ctx, "library-local", "profile-default", session.ID, time.Now().UTC()); !errors.Is(err, store.ErrBackupUploadNotFound) {
		t.Fatalf("expired backup upload survived boot sweep: err = %v, want ErrBackupUploadNotFound", err)
	}
}
