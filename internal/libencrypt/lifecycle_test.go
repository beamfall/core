package libencrypt

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSealCanFinishWhileDecryptHeaderReadIsStalled(t *testing.T) {
	m, _ := newTestManager()
	if _, err := m.Provision(testLib, UnsealModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "ciphertext")
	if err := m.EncryptObjectFrom(testLib, bytes.NewBufferString("lease-bound plaintext"), path, testObj); err != nil {
		t.Fatal(err)
	}
	baseline, err := m.OpenDecryptReaderContext(t.Context(), testLib, path, testObj)
	if err != nil {
		t.Fatal(err)
	}
	plain, readErr := io.ReadAll(baseline)
	if err := errors.Join(readErr, baseline.Close()); err != nil || string(plain) != "lease-bound plaintext" {
		t.Fatalf("valid ciphertext read = %q, %v", plain, err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started, release, closed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var releaseRead sync.Once
	unblock := func() { releaseRead.Do(func() { close(release) }) }
	defer unblock()
	openDone := make(chan error, 1)
	go func() {
		reader, err := m.openDecryptReaderContext(ctx, testLib, testObj, func() (ciphertextInput, error) {
			input, err := openCiphertext(path)
			if err != nil {
				return ciphertextInput{}, err
			}
			stall := &stalledCiphertextHeader{input.reader, input.closer, started, release, closed}
			return ciphertextInput{reader: stall, closer: stall, size: input.size}, nil
		})
		if reader != nil {
			_ = reader.Close()
		}
		openDone <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("fixture did not reach the ciphertext header read")
	}

	sealDone := make(chan struct{})
	go func() { m.Seal(testLib); close(sealDone) }()
	deadline := time.Now().Add(3 * time.Second)
	for !m.SealPending(testLib) {
		if time.Now().After(deadline) {
			t.Fatal("fixture did not announce Seal")
		}
		runtime.Gosched()
	}
	cancel()
	select {
	case err := <-openDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("open after cancellation = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel waited for the stalled header syscall")
	}
	select {
	case <-sealDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Seal waited for the canceled reader's lease")
	}
	unblock()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("ciphertext file remained open after the read retired")
	}
}

type stalledBundleStore struct {
	SecretStore
	block   atomic.Bool
	started sync.Once
	waiting chan struct{}
	release chan struct{}
}

func (s *stalledBundleStore) Secret(ref string) (string, error) {
	if ref == bundleRef(testLib) && s.block.Load() {
		s.started.Do(func() { close(s.waiting) })
		<-s.release
	}
	return s.SecretStore.Secret(ref)
}

func TestActiveGenerationReadsAndSealsWhileBundleLookupIsStalled(t *testing.T) {
	secrets := &stalledBundleStore{
		SecretStore: newMemStore(), waiting: make(chan struct{}), release: make(chan struct{}),
	}
	m := NewManagerWithParams(secrets, TestArgon2Params)
	if _, err := m.Provision(testLib, UnsealModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	const body = "active key generation fixture"
	path := filepath.Join(t.TempDir(), "ciphertext")
	if err := m.EncryptObjectFrom(testLib, bytes.NewBufferString(body), path, testObj); err != nil {
		t.Fatal(err)
	}
	m.Seal(testLib)
	m = NewManagerWithParams(secrets, TestArgon2Params)
	if err := m.AutoUnseal(testLib); err != nil {
		t.Fatal(err)
	}
	read := func() error {
		reader, err := m.OpenDecryptReaderContext(t.Context(), testLib, path, testObj)
		if err != nil {
			return err
		}
		plain, err := io.ReadAll(reader)
		if err := errors.Join(err, reader.Close()); err != nil {
			return err
		}
		if string(plain) != body {
			return errors.New("fixture decrypted unexpected plaintext")
		}
		return nil
	}
	if err := read(); err != nil {
		t.Fatal(err)
	}
	secrets.block.Store(true)
	lookupDone := make(chan error, 1)
	go func() {
		// Probe the underlying storage without taking the Manager's lease.
		_, err := secrets.Secret(bundleRef(testLib))
		lookupDone <- err
	}()
	defer func() {
		close(secrets.release)
		if err := <-lookupDone; err != nil {
			t.Errorf("fixture bundle lookup: %v", err)
		}
	}()
	select {
	case <-secrets.waiting:
	case <-time.After(2 * time.Second):
		t.Fatal("fixture did not block a bundle lookup")
	}
	operationDone := make(chan error, 1)
	finished := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-finished:
		case <-time.After(3 * time.Second):
			t.Error("fixture reader and Seal worker did not retire")
		}
	})
	go func() {
		defer close(finished)
		if !m.Provisioned(testLib) || m.SealedEncrypted(testLib) {
			operationDone <- errors.New("fixture active generation was not recognized")
			return
		}
		if err := read(); err != nil {
			operationDone <- err
			return
		}
		operationDone <- m.SealPrepared(testLib, func(cipher OperationCipher) error {
			if cipher.format != atRestFormatV2 {
				return errors.New("fixture Seal received the wrong generation format")
			}
			return nil
		})
	}()
	select {
	case err := <-operationDone:
		if err != nil {
			t.Fatal(err)
		}
		if !m.Sealed(testLib) {
			t.Fatal("Seal returned without sealing the library")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reader or Seal waited for the stalled key bundle lookup")
	}
}

type stalledCiphertextHeader struct {
	io.ReaderAt
	io.Closer
	started, release, closed chan struct{}
}

func (r *stalledCiphertextHeader) ReadAt(p []byte, offset int64) (int, error) {
	if offset == 0 && len(p) == atRestV2HeaderLen {
		close(r.started)
		<-r.release
	}
	return r.ReaderAt.ReadAt(p, offset)
}

func (r *stalledCiphertextHeader) Close() error {
	err := r.Closer.Close()
	close(r.closed)
	return err
}

func TestSealWaitsForOpenDecryptReaderClose(t *testing.T) {
	m, _ := newTestManager()
	if _, err := m.Provision(testLib, UnsealModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain")
	ciphertext := filepath.Join(dir, "cipher")
	if err := os.WriteFile(plain, []byte("lease-bound plaintext"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.EncryptFile(testLib, plain, ciphertext, testObj); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(ciphertext) //nolint:gosec // test-owned temp path
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	reader, err := m.OpenDecryptFile(testLib, file, testObj)
	if err != nil {
		t.Fatal(err)
	}
	sealStarted := make(chan struct{})
	sealDone := make(chan struct{})
	go func() {
		close(sealStarted)
		m.Seal(testLib)
		close(sealDone)
	}()
	<-sealStarted
	select {
	case <-sealDone:
		t.Fatal("Seal escaped the open reader's ownership lease")
	case <-time.After(25 * time.Millisecond):
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil { // repeated Close must close/unlock exactly once.
		t.Fatalf("second Close = %v", err)
	}
	select {
	case <-sealDone:
	case <-time.After(time.Second):
		t.Fatal("Seal did not resume after reader Close")
	}
	if !m.Sealed(testLib) {
		t.Fatal("library remained unsealed after reader Close")
	}
	if err := m.AutoUnseal(testLib); err != nil {
		t.Fatal(err)
	}
	reader, err = m.OpenDecryptReader(testLib, ciphertext, testObj)
	if err != nil {
		t.Fatal(err)
	}
	rewrapStarted := make(chan struct{})
	rewrapDone := make(chan error, 1)
	go func() {
		close(rewrapStarted)
		_, err := m.Rewrap(testLib, UnsealModeAuto, "", func(RewrapCipher) error { return nil })
		rewrapDone <- err
	}()
	<-rewrapStarted
	select {
	case err := <-rewrapDone:
		t.Fatalf("Rewrap escaped the open reader's ownership lease: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-rewrapDone; err != nil {
		t.Fatal(err)
	}
	if _, err := m.OpenDecryptReader(testLib, filepath.Join(dir, "missing"), testObj); err == nil {
		t.Fatal("missing ciphertext opened")
	}
	failedOpenSealDone := make(chan struct{})
	go func() {
		m.Seal(testLib)
		close(failedOpenSealDone)
	}()
	select {
	case <-failedOpenSealDone:
	case <-time.After(time.Second):
		t.Fatal("failed OpenDecryptReader retained the ownership lease")
	}
}

func TestLeakedDecryptReaderDoesNotBlockSealPastDeadline(t *testing.T) {
	m, _ := newTestManager()
	if _, err := m.Provision(testLib, UnsealModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain")
	ciphertext := filepath.Join(dir, "cipher")
	if err := os.WriteFile(plain, []byte("abandoned reader plaintext"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.EncryptFile(testLib, plain, ciphertext, testObj); err != nil {
		t.Fatal(err)
	}
	func() {
		reader, err := m.OpenDecryptReader(testLib, ciphertext, testObj)
		if err != nil {
			t.Fatal(err)
		}
		runtime.KeepAlive(reader)
	}()

	sealDone := make(chan struct{})
	go func() {
		m.Seal(testLib)
		close(sealDone)
	}()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	collect := time.NewTicker(10 * time.Millisecond)
	defer collect.Stop()
	for {
		select {
		case <-sealDone:
			if !m.Sealed(testLib) {
				t.Fatal("Seal returned without sealing the library")
			}
			return
		case <-collect.C:
			runtime.GC()
		case <-deadline.C:
			t.Fatal("Seal remained blocked past the leaked-reader deadline")
		}
	}
}

func TestProvisionPreparedTailFailuresRollback(t *testing.T) {
	tests := []struct {
		name      string
		failRef   func(string) string
		failSetAt int
	}{
		{"prepare", nil, 0},
		{"kek", kekRef, 1},
		{"bundle", bundleRef, 1},
		{"commit-journal", provisionJournalRef, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, secrets := newTestManager()
			boom := errors.New("tail failure")
			if tc.failRef != nil {
				secrets.failSetRef = tc.failRef(testLib)
				secrets.failSetAt = tc.failSetAt
				secrets.failSetErr = boom
			}
			var prepared, rolledBack atomic.Int32
			_, err := m.ProvisionPrepared(testLib, UnsealModeAuto, "", ProvisionHooks{
				Prepare: func(OperationCipher) error {
					prepared.Add(1)
					if tc.name == "prepare" {
						return boom
					}
					return nil
				},
				Rollback: func() error {
					rolledBack.Add(1)
					return nil
				},
			})
			if !errors.Is(err, boom) {
				t.Fatalf("error = %v, want injected failure", err)
			}
			if prepared.Load() != 1 || rolledBack.Load() != 1 {
				t.Fatalf("prepare/rollback = %d/%d", prepared.Load(), rolledBack.Load())
			}
			secrets.failSetRef = ""
			if err := m.RecoverProvisionJournals([]string{testLib}); err != nil {
				t.Fatal(err)
			}
			if m.Provisioned(testLib) || !m.Sealed(testLib) {
				t.Fatal("failed provision published a key generation")
			}
			for _, ref := range []string{kekRef(testLib), bundleRef(testLib), provisionJournalRef(testLib)} {
				if _, ok := secrets.values[ref]; ok {
					t.Fatalf("failed provision left %s", ref)
				}
			}
		})
	}
}

func TestOwnershipLeaseSerializesEveryPublicLifecycleAndObjectOperation(t *testing.T) {
	tests := []struct {
		name string
		run  func(*Manager, string)
	}{
		{"provision", func(m *Manager, id string) { _, _ = m.Provision(id, UnsealModeAuto, "") }},
		{"rewrap", func(m *Manager, id string) {
			_, _ = m.Rewrap(id, UnsealModeAuto, "", func(RewrapCipher) error { return nil })
		}},
		{"auto-unseal", func(m *Manager, id string) { _ = m.AutoUnseal(id) }},
		{"passphrase-unseal", func(m *Manager, id string) { _ = m.PassphraseUnseal(id, "pw") }},
		{"recovery-unseal", func(m *Manager, id string) { _ = m.RecoveryUnseal(id, "invalid") }},
		{"seal", func(m *Manager, id string) { m.Seal(id) }},
		{"sealed", func(m *Manager, id string) { _ = m.Sealed(id) }},
		{"dek", func(m *Manager, id string) { _, _ = m.DEK(id) }},
		{"provisioned", func(m *Manager, id string) { _ = m.Provisioned(id) }},
		{"mode", func(m *Manager, id string) { _, _ = m.Mode(id) }},
		{"key-locus", func(m *Manager, id string) { _ = m.KeyLocus(id) }},
		{"encrypt-file", func(m *Manager, id string) {
			dir := t.TempDir()
			plain := filepath.Join(dir, "plain")
			_ = os.WriteFile(plain, []byte("x"), 0o600)
			_ = m.EncryptFile(id, plain, filepath.Join(dir, "cipher"), testObj)
		}},
		{"decrypt-file", func(m *Manager, id string) {
			dir := t.TempDir()
			_ = m.DecryptFile(id, filepath.Join(dir, "cipher"), filepath.Join(dir, "plain"), testObj)
		}},
		{"open-reader", func(m *Manager, id string) {
			r, _ := m.OpenDecryptReader(id, filepath.Join(t.TempDir(), "cipher"), testObj)
			if r != nil {
				_ = r.Close()
			}
		}},
		{"unseal-db", func(m *Manager, id string) {
			dir := t.TempDir()
			_ = m.UnsealDBFile(id, filepath.Join(dir, "cipher"), filepath.Join(dir, "work"), LibraryDBObjectContext(id))
		}},
		{"seal-db", func(m *Manager, id string) {
			dir := t.TempDir()
			work := filepath.Join(dir, "work")
			_ = os.WriteFile(work, []byte("db"), 0o600)
			_ = m.SealDBFile(id, work, filepath.Join(dir, "cipher"), LibraryDBObjectContext(id))
		}},
		{"boot-unseal", func(m *Manager, id string) { _ = m.BootUnseal([]string{id}) }},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := newTestManager()
			entered := make(chan struct{})
			releaseTail := make(chan struct{})
			provisionDone := make(chan error, 1)
			go func() {
				_, err := m.ProvisionPrepared(testLib, UnsealModeAuto, "", ProvisionHooks{Prepare: func(OperationCipher) error {
					close(entered)
					<-releaseTail
					return nil
				}})
				provisionDone <- err
			}()
			<-entered
			started := make(chan struct{})
			done := make(chan struct{})
			go func() {
				close(started)
				tc.run(m, testLib)
				close(done)
			}()
			<-started
			select {
			case <-done:
				t.Fatal("operation escaped ownership lease")
			default:
			}
			close(releaseTail)
			if err := <-provisionDone; err != nil {
				t.Fatal(err)
			}
			<-done
		})
	}
}

func TestRecoverProvisionJournalCrashPhases(t *testing.T) {
	t.Run("uncommitted rolls back", func(t *testing.T) {
		m, secrets := newTestManager()
		dek, _ := newDEK()
		kek, _ := newKEK()
		rk, _ := generateRecoveryKey()
		bundle, err := m.newBundle(UnsealModeAuto, "", dek, kek, rk)
		if err != nil {
			t.Fatal(err)
		}
		kekValue := "candidate"
		if err := m.writeProvisionJournal(testLib, kekValue, bundle, false); err != nil {
			t.Fatal(err)
		}
		if err := m.writeOwnerSecret(testLib, secretKindKEK, kekValue); err != nil {
			t.Fatal(err)
		}
		if err := m.storeBundle(testLib, bundle); err != nil {
			t.Fatal(err)
		}
		restarted := NewManagerWithParams(secrets, TestArgon2Params)
		var compensated atomic.Int32
		if err := restarted.RecoverProvisionJournals([]string{testLib}, func(owner string) error {
			if owner != testLib {
				t.Fatalf("compensated owner = %q", owner)
			}
			compensated.Add(1)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if compensated.Load() != 1 {
			t.Fatal("uncommitted crash state did not compensate staged store work")
		}
		if restarted.Provisioned(testLib) {
			t.Fatal("uncommitted crash state rolled forward")
		}
	})

	t.Run("failed compensation preserves journal", func(t *testing.T) {
		m, secrets := newTestManager()
		dek, _ := newDEK()
		kek, _ := newKEK()
		rk, _ := generateRecoveryKey()
		bundle, err := m.newBundle(UnsealModeAuto, "", dek, kek, rk)
		if err != nil {
			t.Fatal(err)
		}
		if err := m.writeProvisionJournal(testLib, "candidate", bundle, false); err != nil {
			t.Fatal(err)
		}
		boom := errors.New("compensation failed")
		restarted := NewManagerWithParams(secrets, TestArgon2Params)
		if err := restarted.RecoverProvisionJournals([]string{testLib}, func(string) error { return boom }); !errors.Is(err, boom) {
			t.Fatalf("recovery error = %v", err)
		}
		if exists, err := restarted.ownerSecretExists(testLib, secretKindProvisionJournal); err != nil || !exists {
			t.Fatalf("journal existence = %v, %v", exists, err)
		}
	})

	t.Run("committed rolls forward", func(t *testing.T) {
		m, secrets := newTestManager()
		rk, err := m.Provision(testLib, UnsealModeAuto, "")
		if err != nil || rk.Display == "" {
			t.Fatal(err)
		}
		bundle, err := m.loadBundle(testLib)
		if err != nil {
			t.Fatal(err)
		}
		kek, err := m.readOwnerSecret(testLib, secretKindKEK)
		if err != nil {
			t.Fatal(err)
		}
		if err := m.writeProvisionJournal(testLib, kek, bundle, true); err != nil {
			t.Fatal(err)
		}
		restarted := NewManagerWithParams(secrets, TestArgon2Params)
		if err := restarted.RecoverProvisionJournals([]string{testLib}); err != nil {
			t.Fatal(err)
		}
		if !restarted.Provisioned(testLib) {
			t.Fatal("committed crash state rolled back")
		}
	})
}

func TestOwnershipLeaseCoversProvisionGraphTail(t *testing.T) {
	m, _ := newTestManager()
	entered := make(chan struct{})
	releaseTail := make(chan struct{})
	provisionDone := make(chan error, 1)
	go func() {
		_, err := m.ProvisionPrepared(testLib, UnsealModeAuto, "", ProvisionHooks{
			Prepare: func(OperationCipher) error {
				close(entered)
				<-releaseTail
				return nil
			},
		})
		provisionDone <- err
	}()
	<-entered
	started := make(chan struct{})
	queryDone := make(chan bool, 1)
	go func() {
		close(started)
		queryDone <- m.Provisioned(testLib)
	}()
	<-started
	select {
	case <-queryDone:
		t.Fatal("object/lifecycle query escaped the owner lease")
	default:
	}
	close(releaseTail)
	if err := <-provisionDone; err != nil {
		t.Fatal(err)
	}
	if !<-queryDone {
		t.Fatal("query after commit did not observe provisioned generation")
	}
}

func TestRewrapPreparedTailFailureRestoresOldLifecycle(t *testing.T) {
	m, _ := newTestManager()
	oldRK, err := m.Provision(testLib, UnsealModeAuto, "")
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("audit tail failed")
	var prepared, restored atomic.Int32
	_, err = m.RewrapPrepared(
		testLib,
		UnsealModeAuto,
		"",
		func(OperationCipher) error { prepared.Add(1); return nil },
		func(OperationCipher) error { restored.Add(1); return nil },
		func(RewrapCipher) error { return nil },
		func() error { return boom },
		true,
	)
	if !errors.Is(err, boom) || prepared.Load() != 1 || restored.Load() != 1 {
		t.Fatalf("error/prepared/restored = %v/%d/%d", err, prepared.Load(), restored.Load())
	}
	m.Seal(testLib)
	if err := m.RecoveryUnseal(testLib, oldRK.Display); err != nil {
		t.Fatalf("old recovery key did not survive tail failure: %v", err)
	}
}

func TestRewrapPreparedPartialPrepareFailureRestoresOldLifecycle(t *testing.T) {
	m, _ := newTestManager()
	if _, err := m.Provision(testLib, UnsealModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("partial store seal failed")
	var restored atomic.Int32
	_, err := m.RewrapPrepared(
		testLib,
		UnsealModeAuto,
		"",
		func(OperationCipher) error { return boom },
		func(OperationCipher) error { restored.Add(1); return nil },
		func(RewrapCipher) error { t.Fatal("rewrite ran after preparation failure"); return nil },
		nil,
		true,
	)
	if !errors.Is(err, boom) || restored.Load() != 1 {
		t.Fatalf("error/restored = %v/%d", err, restored.Load())
	}
}

// TestProvisionRewrapThenRecoverBoots reproduces the boot refusal: a committed
// provision journal that a later Rewrap superseded must be treated as stale
// residue, not as a KEK/bundle mismatch that refuses startup.
func TestProvisionRewrapThenRecoverBoots(t *testing.T) {
	m, secrets := newTestManager()
	if _, err := m.Provision(testLib, UnsealModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := secrets.values[provisionJournalRef(testLib)]; ok {
		t.Fatal("committed provision retained its journal (second at-rest KEK copy)")
	}
	// Simulate a crash between the durable commit record and its removal.
	bundle, err := m.loadBundle(testLib)
	if err != nil {
		t.Fatal(err)
	}
	kek, err := m.readOwnerSecret(testLib, secretKindKEK)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.writeProvisionJournal(testLib, kek, bundle, true); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Rewrap(testLib, UnsealModeAuto, "", func(RewrapCipher) error { return nil }); err != nil {
		t.Fatal(err)
	}

	restarted := NewManagerWithParams(secrets, TestArgon2Params)
	if err := restarted.RecoverProvisionJournals([]string{testLib}); err != nil {
		t.Fatalf("boot recovery refused a superseded provision journal: %v", err)
	}
	if _, ok := secrets.values[provisionJournalRef(testLib)]; ok {
		t.Fatal("superseded provision journal survived recovery")
	}
	if err := restarted.AutoUnseal(testLib); err != nil {
		t.Fatalf("boot unseal after recovery: %v", err)
	}
}

// TestRecoverProvisionJournalRollsForwardMissingGeneration keeps the repair half
// of recovery able to fail: a committed journal whose generation never reached
// the secure store is still rolled forward.
func TestRecoverProvisionJournalRollsForwardMissingGeneration(t *testing.T) {
	m, secrets := newTestManager()
	dek, _ := newDEK()
	kek, _ := newKEK()
	rk, _ := generateRecoveryKey()
	bundle, err := m.newBundle(UnsealModeAuto, "", dek, kek, rk)
	if err != nil {
		t.Fatal(err)
	}
	kekValue := base64.StdEncoding.EncodeToString(kek)
	if err := m.writeProvisionJournal(testLib, kekValue, bundle, true); err != nil {
		t.Fatal(err)
	}
	restarted := NewManagerWithParams(secrets, TestArgon2Params)
	if err := restarted.RecoverProvisionJournals([]string{testLib}); err != nil {
		t.Fatal(err)
	}
	if !restarted.Provisioned(testLib) {
		t.Fatal("half-committed provision was not rolled forward")
	}
	if err := restarted.AutoUnseal(testLib); err != nil {
		t.Fatalf("rolled-forward generation does not unseal: %v", err)
	}
	got, err := restarted.DEK(testLib)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, dek) {
		t.Fatal("rolled-forward generation unsealed a different DEK")
	}
}

// TestConcurrentOpenDecryptReadersDoNotSerialize pins the reader-lease redesign:
// a stalled stream must not hold the library against a second reader.
func TestConcurrentOpenDecryptReadersDoNotSerialize(t *testing.T) {
	m, _ := newTestManager()
	if _, err := m.Provision(testLib, UnsealModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain")
	ciphertext := filepath.Join(dir, "cipher")
	if err := os.WriteFile(plain, []byte("concurrent reader plaintext"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.EncryptFile(testLib, plain, ciphertext, testObj); err != nil {
		t.Fatal(err)
	}
	stalled, err := m.OpenDecryptReader(testLib, ciphertext, testObj)
	if err != nil {
		t.Fatal(err)
	}
	second := make(chan error, 1)
	go func() {
		reader, err := m.OpenDecryptReader(testLib, ciphertext, testObj)
		if err != nil {
			second <- err
			return
		}
		if _, err := io.ReadAll(reader); err != nil {
			second <- errors.Join(err, reader.Close())
			return
		}
		second <- reader.Close()
	}()
	select {
	case err := <-second:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second reader waited on the first reader's open stream")
	}
	// A status query must not queue behind the stalled stream either.
	statusDone := make(chan bool, 1)
	go func() { statusDone <- m.Sealed(testLib) }()
	select {
	case <-statusDone:
	case <-time.After(2 * time.Second):
		t.Fatal("status query waited on an open stream")
	}
	if err := stalled.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestRewrapBeforeCommitDoesNotBlockOtherLibraries pins the global-lock scoping:
// a beforeCommit callback that queries ANOTHER library must not deadlock.
func TestRewrapBeforeCommitDoesNotBlockOtherLibraries(t *testing.T) {
	m, _ := newTestManager()
	const otherLib = "lib-test-002"
	if _, err := m.Provision(testLib, UnsealModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Provision(otherLib, UnsealModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := m.RewrapPrepared(
			testLib,
			UnsealModeAuto,
			"",
			nil,
			nil,
			func(RewrapCipher) error { return nil },
			func() error {
				if m.Sealed(otherLib) {
					return errors.New("other library reported sealed")
				}
				if !m.Provisioned(otherLib) {
					return errors.New("other library reported unprovisioned")
				}
				return nil
			},
			false,
		)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("beforeCommit callback deadlocked against another library's queries")
	}
}

func TestEraseDestroysOnlyThatLibrarysKeyMaterialAndIsRepeatable(t *testing.T) {
	m, store := newTestManager()
	const otherLib = "lib-test-erase-other"
	for _, id := range []string{testLib, otherLib} {
		if _, err := m.Provision(id, UnsealModeAuto, ""); err != nil {
			t.Fatal(err)
		}
	}
	// Plant both recovery journals so Erase is seen to clear every kind.
	for _, ref := range []string{rewrapJournalRef(testLib), provisionJournalRef(testLib)} {
		if err := store.SetSecret(ref, "journal"); err != nil {
			t.Fatal(err)
		}
	}
	store.failSetRef, store.failSetErr = bundleRef(testLib), errors.New("secure store unavailable")
	if err := m.Erase(testLib); err == nil {
		t.Fatal("Erase with a failing secure store returned nil")
	}
	if !m.Sealed(testLib) {
		t.Fatal("a failed Erase left the DEK in memory")
	}
	store.failSetRef = ""
	for range 2 {
		if err := m.Erase(testLib); err != nil {
			t.Fatalf("Erase: %v", err)
		}
	}
	for _, ref := range []string{kekRef(testLib), bundleRef(testLib), rewrapJournalRef(testLib), provisionJournalRef(testLib)} {
		if _, err := store.Secret(ref); err == nil {
			t.Fatalf("%s survived Erase", ref)
		}
	}
	if m.Provisioned(testLib) {
		t.Fatal("erased library still reports provisioned")
	}
	if err := m.AutoUnseal(testLib); err == nil {
		t.Fatal("erased library unsealed again")
	}
	if !m.Provisioned(otherLib) || m.Sealed(otherLib) {
		t.Fatal("Erase touched another library's key material")
	}
}

// TestSealedEncryptedDoesNotQueueBehindAWaitingSeal pins the revocation path
// for open decrypt streams: while a Seal waits for an open reader's shared
// lease, SealedEncrypted must report Sealed at once rather than queue behind
// that Seal, or a derivative job's revocation poll would wait for its own
// stream to finish before it could stop it.
func TestSealedEncryptedDoesNotQueueBehindAWaitingSeal(t *testing.T) {
	m, _ := newTestManager()
	if _, err := m.Provision(testLib, UnsealModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	if m.SealedEncrypted(testLib) {
		t.Fatal("SealedEncrypted reported an Unsealed Library as Sealed")
	}
	if m.SealedEncrypted("unprovisioned-library") {
		t.Fatal("SealedEncrypted reported an unprovisioned Library as Sealed")
	}
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain")
	ciphertext := filepath.Join(dir, "cipher")
	if err := os.WriteFile(plain, []byte("lease-bound plaintext"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.EncryptFile(testLib, plain, ciphertext, testObj); err != nil {
		t.Fatal(err)
	}
	reader, err := m.OpenDecryptReader(testLib, ciphertext, testObj)
	if err != nil {
		t.Fatal(err)
	}
	token := m.LiveRevocation(testLib)
	if token == nil {
		_ = reader.Close()
		t.Fatal("unsealed library did not issue a live token")
	}
	sealDone := make(chan struct{})
	go func() {
		m.Seal(testLib)
		close(sealDone)
	}()
	lease := m.lease(testLib)
	deadline := time.Now().Add(time.Second)
	// Seal has queued once it is announced and holds or awaits the lease
	// exclusively, so a shared TryRLock fails.
	queued := func() bool {
		if lease.sealPending.Load() == 0 {
			return false
		}
		if lease.mu.TryRLock() {
			lease.mu.RUnlock()
			return false
		}
		return true
	}
	for !queued() {
		if time.Now().After(deadline) {
			t.Fatal("Seal never queued on the lease")
		}
		runtime.Gosched()
	}
	select {
	case <-token:
	default:
		t.Error("queued Seal left the live token open")
	}
	if m.LiveRevocation(testLib) != nil {
		t.Error("queued Seal allowed a new live token")
	}
	answered := make(chan bool, 1)
	go func() { answered <- m.SealedEncrypted(testLib) }()
	select {
	case sealed := <-answered:
		if !sealed {
			t.Fatal("SealedEncrypted reported Unsealed while a Seal was queued")
		}
	case <-time.After(time.Second):
		t.Fatal("SealedEncrypted queued behind the waiting Seal")
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sealDone:
	case <-time.After(time.Second):
		t.Fatal("Seal did not resume after reader Close")
	}
	if !m.SealedEncrypted(testLib) {
		t.Fatal("SealedEncrypted reported Unsealed after the Seal completed")
	}
	if lease.sealPending.Load() != 0 {
		t.Fatalf("sealPending = %d after the Seal completed, want 0", lease.sealPending.Load())
	}
}

func TestSealPreparedAnnouncesBeforeWaitingForReaders(t *testing.T) {
	m, _ := newTestManager()
	if _, err := m.Provision(testLib, UnsealModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	release := m.acquireLibraryShared(testLib)
	defer func() { release() }()
	done := make(chan error, 1)
	go func() { done <- m.SealPrepared(testLib, nil) }()
	deadline := time.Now().Add(time.Second)
	for !m.SealPending(testLib) {
		if time.Now().After(deadline) {
			t.Fatal("SealPrepared did not announce the pending Seal")
		}
		runtime.Gosched()
	}
	release()
	release = func() {}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if m.SealPending(testLib) || !m.SealedEncrypted(testLib) {
		t.Fatal("completed SealPrepared must leave the Library sealed and clear the pending flag")
	}
}

func TestLiveRevocationSurvivesPreparedSealRollback(t *testing.T) {
	m, _ := newTestManager()
	if _, err := m.Provision(testLib, UnsealModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	old := m.LiveRevocation(testLib)
	if old == nil {
		t.Fatal("unsealed library did not issue a live token")
	}
	abort := errors.New("test prepare failure")
	err := m.SealPrepared(testLib, func(OperationCipher) error {
		select {
		case <-old:
		default:
			t.Error("prepared seal left the live token open")
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	fresh := m.LiveRevocation(testLib)
	if fresh == nil || fresh == old || m.LiveRevocation(testLib) != fresh {
		t.Fatal("rolled-back seal did not issue a fresh, stable live token")
	}
	if _, err := m.RewrapPrepared(testLib, UnsealModeAuto, "", nil, nil, func(RewrapCipher) error { return nil }, nil, true); err != nil {
		t.Fatalf("rewrap and seal: %v", err)
	}
	select {
	case <-fresh:
	default:
		t.Error("committed rewrap and seal left the live token open")
	}
	if m.LiveRevocation(testLib) != nil {
		t.Fatal("sealed library issued a live token")
	}
	if err := m.AutoUnseal(testLib); err != nil {
		t.Fatal(err)
	}
	if token := m.LiveRevocation(testLib); token == nil || token == old || token == fresh {
		t.Fatal("unseal did not issue a fresh live token")
	}
}
