package libencrypt

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// libraryLease is a library's ownership lease. sealPending counts the seal and
// erase operations waiting for, or holding, its exclusive side; SealedEncrypted reads
// it without touching mu.
type libraryLease struct {
	mu          sync.RWMutex
	sealOrder   sync.Mutex
	sealPending atomic.Int32
}

// announceSeal marks a seal of libraryID as pending until the returned func
// runs. It is called before the exclusive lease is requested, so any reader
// that finds the lease's writer side queued by this seal already sees the mark.
func (m *Manager) announceSeal(libraryID string) func() {
	lease := m.lease(libraryID)
	lease.sealOrder.Lock()
	m.mu.Lock()
	lease.sealPending.Add(1)
	m.revokeLiveLocked(libraryID)
	m.mu.Unlock()
	lease.sealOrder.Unlock()
	return func() { lease.sealPending.Add(-1) }
}

// LiveRevocation returns a token for the current unsealed interval, or nil
// while sealed or waiting for Seal or Erase. Unsealing never reopens a token.
func (m *Manager) LiveRevocation(libraryID string) <-chan struct{} {
	lease := m.lease(libraryID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.unsealed[libraryID]; !ok || lease.sealPending.Load() > 0 {
		return nil
	}
	token := m.liveRevocations[libraryID]
	if token == nil {
		if m.liveRevocations == nil {
			m.liveRevocations = make(map[string]chan struct{})
		}
		token = make(chan struct{})
		m.liveRevocations[libraryID] = token
	}
	return token
}

func (m *Manager) revokeLiveLocked(libraryID string) {
	if token := m.liveRevocations[libraryID]; token != nil {
		close(token)
		delete(m.liveRevocations, libraryID)
	}
}

// CommitWhileUnsealed orders publication against Seal and Erase announcements.
// It never waits for an ownership lease: an exclusive holder may be waiting on
// the caller's transaction. The callback must not re-enter the Manager.
func (m *Manager) CommitWhileUnsealed(libraryIDs []string, commit func() error) error {
	for _, id := range libraryIDs {
		lease := m.lease(id)
		if !lease.sealOrder.TryLock() {
			return ErrSealed
		}
		defer lease.sealOrder.Unlock()
		if lease.sealPending.Load() > 0 || !lease.mu.TryRLock() {
			return ErrSealed
		}
		defer lease.mu.RUnlock()
		if m.sealedLocked(id) {
			return ErrSealed
		}
	}
	return commit()
}

func (m *Manager) lease(libraryID string) *libraryLease {
	m.leasing.Lock()
	defer m.leasing.Unlock()
	lease := m.leases[libraryID]
	if lease == nil {
		lease = &libraryLease{}
		m.leases[libraryID] = lease
	}
	return lease
}

// acquireLibrary takes the EXCLUSIVE side of the library's ownership lease:
// every operation that mutates its key generation or Sealed state.
func (m *Manager) acquireLibrary(libraryID string) func() {
	lease := m.lease(libraryID)
	lease.mu.Lock()
	return lease.mu.Unlock
}

// acquireLibraryShared takes the SHARED side of the same lease: read-only
// queries and open decrypt streams. Shared holders never serialize against one
// another, so a slow client reading one encrypted object cannot stall status
// queries or a second stream, while every exclusive operation (provision,
// rewrap, unseal, seal) still waits for the open readers to finish. RWMutex
// gives a queued writer priority over later readers: after an exclusive
// operation starts waiting, new shared acquisitions also wait until the
// existing readers drain and the exclusive operation completes.
func (m *Manager) acquireLibraryShared(libraryID string) func() {
	lease := m.lease(libraryID)
	lease.mu.RLock()
	return lease.mu.RUnlock
}

func (m *Manager) Provision(libraryID string, mode UnsealMode, passphrase string) (RecoveryKey, error) {
	return m.ProvisionPrepared(libraryID, mode, passphrase, ProvisionHooks{})
}

func (m *Manager) Rewrap(libraryID string, mode UnsealMode, passphrase string, rewrite func(RewrapCipher) error) (RecoveryKey, error) {
	release := m.acquireLibrary(libraryID)
	defer release()
	return m.rewrapLocked(libraryID, mode, passphrase, rewrite, nil, false)
}

// RewrapPrepared keeps the ownership lease through the graph/store tail. The
// callback must precompute response metadata and complete/durably record every
// fallible external step. sealAfterCommit makes graph's sealed result an
// in-memory-only post-commit publication.
func (m *Manager) RewrapPrepared(
	libraryID string,
	mode UnsealMode,
	passphrase string,
	prepareOld func(OperationCipher) error,
	rollbackOld func(OperationCipher) error,
	rewrite func(RewrapCipher) error,
	beforeCommit func() error,
	sealAfterCommit bool,
) (RecoveryKey, error) {
	release := m.acquireLibrary(libraryID)
	defer release()
	key, err := m.copyActiveKeyLocked(libraryID)
	if err != nil {
		return RecoveryKey{}, err
	}
	defer zero(key.dek)
	oldCipher := OperationCipher{owner: libraryID, dek: key.dek, format: key.format}
	prepared := false
	if prepareOld != nil {
		if err := prepareOld(oldCipher); err != nil {
			if rollbackOld != nil {
				err = errors.Join(err, rollbackOld(oldCipher))
			}
			return RecoveryKey{}, err
		}
		prepared = true
	}
	recovery, err := m.rewrapLocked(libraryID, mode, passphrase, rewrite, beforeCommit, sealAfterCommit)
	if err != nil && prepared && rollbackOld != nil {
		err = errors.Join(err, rollbackOld(oldCipher))
	}
	return recovery, err
}

func (m *Manager) AutoUnseal(libraryID string) error {
	release := m.acquireLibrary(libraryID)
	defer release()
	return m.autoUnsealLocked(libraryID)
}

func (m *Manager) PassphraseUnseal(libraryID, passphrase string) error {
	release := m.acquireLibrary(libraryID)
	defer release()
	return m.passphraseUnsealLocked(libraryID, passphrase)
}

func (m *Manager) RecoveryUnseal(libraryID, recoveryKey string) error {
	release := m.acquireLibrary(libraryID)
	defer release()
	return m.recoveryUnsealLocked(libraryID, recoveryKey)
}

func (m *Manager) PassphraseUnsealPrepared(libraryID, passphrase string, prepare func(OperationCipher) error) error {
	release := m.acquireLibrary(libraryID)
	defer release()
	if err := m.passphraseUnsealLocked(libraryID, passphrase); err != nil {
		return err
	}
	if err := m.runUnsealPrepareLocked(libraryID, prepare); err != nil {
		m.sealLocked(libraryID)
		return err
	}
	return nil
}

func (m *Manager) RecoveryUnsealPrepared(libraryID, recoveryKey string, prepare func(OperationCipher) error) error {
	release := m.acquireLibrary(libraryID)
	defer release()
	if err := m.recoveryUnsealLocked(libraryID, recoveryKey); err != nil {
		return err
	}
	if err := m.runUnsealPrepareLocked(libraryID, prepare); err != nil {
		m.sealLocked(libraryID)
		return err
	}
	return nil
}

func (m *Manager) runUnsealPrepareLocked(libraryID string, prepare func(OperationCipher) error) error {
	if prepare == nil {
		return nil
	}
	key, err := m.copyActiveKeyLocked(libraryID)
	if err != nil {
		return err
	}
	defer zero(key.dek)
	return prepare(OperationCipher{owner: libraryID, dek: key.dek, format: key.format})
}

func (m *Manager) SealPrepared(libraryID string, prepare func(OperationCipher) error) error {
	defer m.announceSeal(libraryID)()
	release := m.acquireLibrary(libraryID)
	defer release()
	if m.sealedLocked(libraryID) {
		return nil
	}
	if prepare != nil {
		key, err := m.copyActiveKeyLocked(libraryID)
		if err != nil {
			return err
		}
		defer zero(key.dek)
		if err := prepare(OperationCipher{owner: libraryID, dek: key.dek, format: key.format}); err != nil {
			return err
		}
	}
	m.sealLocked(libraryID)
	return nil
}

func (m *Manager) BootUnsealPrepared(libraryIDs []string, prepare func(string, OperationCipher) error) (sealed []string) {
	for _, id := range libraryIDs {
		mode, err := m.Mode(id)
		if err != nil {
			if !errors.Is(err, ErrNotProvisioned) {
				sealed = append(sealed, id)
			}
			continue
		}
		if mode != UnsealModeAuto {
			sealed = append(sealed, id)
			continue
		}
		release := m.acquireLibrary(id)
		err = m.autoUnsealLocked(id)
		if err == nil {
			err = m.runUnsealPrepareLocked(id, func(cipher OperationCipher) error {
				if prepare == nil {
					return nil
				}
				return prepare(id, cipher)
			})
		}
		if err != nil {
			m.sealLocked(id)
			sealed = append(sealed, id)
		}
		release()
	}
	return sealed
}

func (m *Manager) Seal(libraryID string) {
	defer m.announceSeal(libraryID)()
	release := m.acquireLibrary(libraryID)
	defer release()
	m.sealLocked(libraryID)
}

// Erase destroys a purged library's key material: it drops the in-memory DEK and
// clears every owner-bound secret (key bundle, recovery journals, KEK), so no
// ciphertext the library left behind can ever be decrypted again. The wrapped
// bundle goes first because it alone holds the DEK. Clearing an absent secret is
// success, so a partial Erase is finished by repeating it. Legacy refs are left
// alone: their sanitized names can collide across library ids, and boot migration
// has already moved a live library's legacy refs to its owner-bound ones.
func (m *Manager) Erase(libraryID string) error {
	defer m.announceSeal(libraryID)()
	release := m.acquireLibrary(libraryID)
	defer release()
	m.sealLocked(libraryID)
	m.dropPINArm(libraryID)
	m.forgetKnownProvisioned(libraryID)
	var joined error
	for _, kind := range []secretKind{secretKindPIN, secretKindBundle, secretKindRewrapJournal, secretKindProvisionJournal, secretKindKEK} {
		if err := m.writeOwnerSecret(libraryID, kind, ""); err != nil {
			joined = errors.Join(joined, fmt.Errorf("libencrypt: erase %s: %w", kind, err))
		}
	}
	return joined
}

func (m *Manager) Sealed(libraryID string) bool {
	release := m.acquireLibraryShared(libraryID)
	defer release()
	return m.sealedLocked(libraryID)
}

// SealPending can be checked by a stream that already holds the shared lease.
func (m *Manager) SealPending(libraryID string) bool {
	return m.lease(libraryID).sealPending.Load() > 0
}

// SealedEncrypted reports whether libraryID is an Encrypted Library that is
// Sealed, counting a Seal or Erase that is already waiting on the ownership
// lease as Sealed. Revocation polls for open decrypt streams depend on that:
// RWMutex makes a queued writer block later readers, so a poll that took the
// shared lease would queue behind the waiting Seal, which in turn waits for the
// very stream the poll exists to stop. Any other exclusive operation (rewrap,
// unseal, provision) is still waited for, as Sealed does.
func (m *Manager) SealedEncrypted(libraryID string) bool {
	lease := m.lease(libraryID)
	if lease.sealPending.Load() > 0 {
		return true
	}
	if !lease.mu.TryRLock() {
		if lease.sealPending.Load() > 0 {
			return true
		}
		lease.mu.RLock()
	}
	defer lease.mu.RUnlock()
	return m.provisionedLocked(libraryID) && m.sealedLocked(libraryID)
}

func (m *Manager) DEK(libraryID string) ([]byte, error) {
	release := m.acquireLibraryShared(libraryID)
	defer release()
	return m.dekCopyLocked(libraryID)
}

func (m *Manager) Provisioned(libraryID string) bool {
	release := m.acquireLibraryShared(libraryID)
	defer release()
	return m.provisionedLocked(libraryID)
}

func (m *Manager) Mode(libraryID string) (UnsealMode, error) {
	release := m.acquireLibraryShared(libraryID)
	defer release()
	return m.modeLocked(libraryID)
}

func (m *Manager) atRestFormat(libraryID string) (int, error) {
	release := m.acquireLibraryShared(libraryID)
	defer release()
	return m.atRestFormatLocked(libraryID)
}

func (m *Manager) KeyLocus(libraryID string) KeyLocusInfo {
	release := m.acquireLibraryShared(libraryID)
	defer release()
	return m.keyLocusLocked(libraryID)
}

func (m *Manager) EncryptFile(libraryID, plaintextPath, ciphertextPath string, obj ObjectContext) error {
	release := m.acquireLibrary(libraryID)
	defer release()
	return m.encryptFileLocked(libraryID, plaintextPath, ciphertextPath, obj)
}

func (m *Manager) DecryptFile(libraryID, ciphertextPath, plaintextPath string, obj ObjectContext) error {
	release := m.acquireLibrary(libraryID)
	defer release()
	return m.decryptFileLocked(libraryID, ciphertextPath, plaintextPath, obj)
}

// OpenDecryptReader holds the SHARED ownership lease for the life of the
// returned reader. Concurrent readers of the same library therefore never wait
// on each other, and neither do status queries; an exclusive operation (seal,
// unseal, rewrap) still cannot invalidate the key generation underneath an open
// stream, because it waits for the shared side to drain. Closing the returned
// reader also closes the ciphertext file.
func (m *Manager) OpenDecryptReader(libraryID, ciphertextPath string, obj ObjectContext) (io.ReadSeekCloser, error) {
	return m.openDecryptReader(context.Background(), libraryID, obj, func() (ciphertextInput, error) {
		return openCiphertext(ciphertextPath)
	})
}

// OpenDecryptReaderContext makes ciphertext I/O cancellable, including the
// header and final frame read during initialization. Cancellation closes the
// reader and releases the lease after any active Read or Seek returns.
func (m *Manager) OpenDecryptReaderContext(ctx context.Context, libraryID, ciphertextPath string, obj ObjectContext) (io.ReadSeekCloser, error) {
	return m.openDecryptReaderContext(ctx, libraryID, obj, func() (ciphertextInput, error) {
		return openCiphertext(ciphertextPath)
	})
}

func (m *Manager) openDecryptReaderContext(ctx context.Context, libraryID string, obj ObjectContext, open func() (ciphertextInput, error)) (io.ReadSeekCloser, error) {
	return m.openDecryptReader(ctx, libraryID, obj, func() (ciphertextInput, error) {
		if ctx.Done() == nil {
			return open()
		}
		return openCancellableCiphertext(ctx, open)
	})
}

// OpenDecryptFile streams plaintext from a caller-verified ciphertext file
// without resolving its name. Close the reader to release the same shared
// ownership lease as OpenDecryptReader. The caller owns the ciphertext file
// and must keep it open until the reader is closed.
func (m *Manager) OpenDecryptFile(libraryID string, ciphertext *os.File, obj ObjectContext) (io.ReadSeekCloser, error) {
	return m.openDecryptReader(context.Background(), libraryID, obj, func() (ciphertextInput, error) {
		info, err := ciphertext.Stat()
		if err != nil {
			return ciphertextInput{}, err
		}
		return ciphertextInput{reader: ciphertext, size: info.Size()}, nil
	})
}

func (m *Manager) openDecryptReader(ctx context.Context, libraryID string, obj ObjectContext, open func() (ciphertextInput, error)) (io.ReadSeekCloser, error) {
	release, err := m.acquireDecryptLease(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	reader, err := m.openDecryptReaderLocked(libraryID, obj, open)
	if cause := context.Cause(ctx); cause != nil {
		if reader != nil {
			_ = reader.Close()
		}
		err = cause
	}
	if err != nil {
		release()
		return nil, err
	}
	state := &decryptReaderLease{reader: reader, ctx: ctx, release: release}
	leased := &leasedReadSeekCloser{state: state}
	if ctx.Done() != nil {
		leased.stop = context.AfterFunc(ctx, func() { _ = state.close() })
	}
	runtime.SetFinalizer(leased, (*leasedReadSeekCloser).finalize)
	return leased, nil
}

func (m *Manager) acquireDecryptLease(ctx context.Context, libraryID string) (func(), error) {
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	if ctx.Done() == nil {
		return m.acquireLibraryShared(libraryID), nil
	}
	lease := m.lease(libraryID)
	if lease.mu.TryRLock() {
		return lease.mu.RUnlock, nil
	}
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-ticker.C:
			if lease.mu.TryRLock() {
				return lease.mu.RUnlock, nil
			}
		}
	}
}

type leasedReadSeekCloser struct {
	state *decryptReaderLease
	stop  func() bool
}

// Cancellation owns the lease state without retaining the reader itself, so
// the finalizer still covers readers abandoned before their context ends.
type decryptReaderLease struct {
	mu       sync.Mutex
	ctx      context.Context
	reader   io.ReadSeekCloser
	release  func()
	closeErr error
}

func (r *leasedReadSeekCloser) Read(p []byte) (int, error) {
	state := r.state
	state.mu.Lock()
	defer func() {
		state.mu.Unlock()
		runtime.KeepAlive(r)
	}()
	if err := state.errLocked(); err != nil {
		return 0, err
	}
	n, err := state.reader.Read(p)
	if cause := context.Cause(state.ctx); cause != nil {
		return 0, cause
	}
	return n, err
}

func (r *leasedReadSeekCloser) Seek(offset int64, whence int) (int64, error) {
	state := r.state
	state.mu.Lock()
	defer func() {
		state.mu.Unlock()
		runtime.KeepAlive(r)
	}()
	if err := state.errLocked(); err != nil {
		return 0, err
	}
	return state.reader.Seek(offset, whence)
}

func (r *decryptReaderLease) errLocked() error {
	if err := context.Cause(r.ctx); err != nil {
		return err
	}
	if r.reader == nil {
		return os.ErrClosed
	}
	return nil
}

func (r *leasedReadSeekCloser) Close() error {
	runtime.SetFinalizer(r, nil)
	return r.close()
}

func (r *leasedReadSeekCloser) finalize() {
	_ = r.close()
}

func (r *leasedReadSeekCloser) close() error {
	if r.stop != nil {
		r.stop()
	}
	return r.state.close()
}

func (r *decryptReaderLease) close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.reader != nil {
		r.closeErr = r.reader.Close()
		r.reader = nil
		r.release()
	}
	return r.closeErr
}

func (m *Manager) UnsealDBFile(libraryID, ciphertextPath, workingPath string, obj ObjectContext) error {
	release := m.acquireLibrary(libraryID)
	defer release()
	return m.unsealDBFileLocked(libraryID, ciphertextPath, workingPath, obj)
}

func (m *Manager) SealDBFile(libraryID, workingPath, ciphertextPath string, obj ObjectContext) error {
	release := m.acquireLibrary(libraryID)
	defer release()
	return m.sealDBFileLocked(libraryID, workingPath, ciphertextPath, obj)
}

// OperationCipher is bound to one owner and one candidate key generation. It
// lets graph/store preparation run while the Manager's ownership lease remains
// held, without re-entering the Manager or publishing the candidate DEK.
type OperationCipher struct {
	owner  string
	dek    []byte
	format int
}

func (c OperationCipher) UnsealDBFile(libraryID, ciphertextPath, workingPath string, obj ObjectContext) error {
	if libraryID != c.owner {
		return ErrSecretOwnership
	}
	if _, err := obj.encode(); err != nil {
		return err
	}
	return decryptFileIfPresent(ciphertextPath, workingPath, c.dek, c.format, obj)
}

func (c OperationCipher) SealDBFile(libraryID, workingPath, ciphertextPath string, obj ObjectContext) error {
	return c.SealDBFileContext(context.Background(), libraryID, workingPath, ciphertextPath, obj)
}

// SealDBFileContext cancels the copy before publication. Once the ciphertext
// is committed, complete plaintext retirement even if the deadline expires.
func (c OperationCipher) SealDBFileContext(ctx context.Context, libraryID, workingPath, ciphertextPath string, obj ObjectContext) error {
	if libraryID != c.owner {
		return ErrSecretOwnership
	}
	if _, err := obj.encode(); err != nil {
		return err
	}
	if err := encryptFileWithDEKContext(ctx, workingPath, ciphertextPath, c.dek, c.format, obj); err != nil {
		return err
	}
	if err := syncDirs([]string{filepath.Dir(ciphertextPath)}); err != nil {
		return err
	}
	return wipeFileContext(ctx, workingPath)
}

// EncryptFile seals one plaintext file under the operation's candidate key. It
// writes through a same-directory temp file and renames it into place, so
// ciphertextPath may equal plaintextPath: a crash leaves either the whole
// plaintext or the whole ciphertext, never a torn mix (CORE-3761).
func (c OperationCipher) EncryptFile(libraryID, plaintextPath, ciphertextPath string, obj ObjectContext) error {
	if libraryID != c.owner || obj.LibraryID != c.owner {
		return ErrSecretOwnership
	}
	if _, err := obj.encode(); err != nil {
		return err
	}
	return encryptFileWithDEK(plaintextPath, ciphertextPath, c.dek, c.format, obj)
}

func decryptFileIfPresent(ciphertextPath, workingPath string, dek []byte, format int, obj ObjectContext) error {
	if _, err := os.Stat(ciphertextPath); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return decryptFileWithDEK(ciphertextPath, workingPath, dek, format, obj)
}

// ProvisionHooks stages every graph/store side effect before the key commit.
// Rollback must undo Prepare if Prepare succeeded and any later key/journal write
// fails. A rollback failure leaves the uncommitted journal for startup recovery.
type ProvisionHooks struct {
	Prepare  func(OperationCipher) error
	Rollback func() error
}

type provisionJournal struct {
	Version   int       `json:"version"`
	KEK       string    `json:"kek"`
	Bundle    keyBundle `json:"bundle"`
	Committed bool      `json:"committed"`
}

const provisionJournalVersion = 1

func (m *Manager) writeProvisionJournal(libraryID, kek string, bundle keyBundle, committed bool) error {
	raw, err := json.Marshal(provisionJournal{Version: provisionJournalVersion, KEK: kek, Bundle: bundle, Committed: committed})
	if err != nil {
		return err
	}
	// The journal carries the base64 KEK: clear this in-memory copy once written
	// so the only remaining at-rest copy is the secure-store entry, which the
	// success path removes as soon as the provision is durably committed.
	defer zero(raw)
	return m.writeOwnerSecret(libraryID, secretKindProvisionJournal, string(raw))
}

func (m *Manager) clearProvisionJournal(libraryID string) error {
	return m.writeOwnerSecret(libraryID, secretKindProvisionJournal, "")
}

// ProvisionPrepared holds the owner lease across key generation, graph/store
// preparation, and the durable commit record. No fallible callback runs after
// the commit record; publication of the in-memory DEK is the only remaining
// step. A crash after commit but before response delivery is inherently
// indistinguishable from a lost single response; the Recovery Key is never
// escrowed to close that window.
func (m *Manager) ProvisionPrepared(libraryID string, mode UnsealMode, passphrase string, hooks ProvisionHooks) (RecoveryKey, error) {
	release := m.acquireLibrary(libraryID)
	defer release()
	return m.provisionLocked(libraryID, mode, passphrase, hooks)
}

func (m *Manager) provisionLocked(libraryID string, mode UnsealMode, passphrase string, hooks ProvisionHooks) (RecoveryKey, error) {
	if libraryID == "" {
		return RecoveryKey{}, errors.New("libencrypt: library id is required")
	}
	if !ValidUnsealMode(mode) {
		return RecoveryKey{}, fmt.Errorf("libencrypt: unknown unseal mode %q", mode)
	}
	if mode == UnsealModePassphrase && passphrase == "" {
		return RecoveryKey{}, errors.New("libencrypt: passphrase required for passphrase-unseal mode")
	}
	if _, err := m.loadBundle(libraryID); err == nil {
		return RecoveryKey{}, ErrAlreadyProvisioned
	} else if !errors.Is(err, ErrNotProvisioned) {
		return RecoveryKey{}, err
	}
	journalExists, err := m.ownerSecretExists(libraryID, secretKindProvisionJournal)
	if err != nil {
		return RecoveryKey{}, fmt.Errorf("libencrypt: inventory provision journal: %w", err)
	}
	if journalExists {
		return RecoveryKey{}, errors.New("libencrypt: provision recovery required before retry")
	}

	dek, err := newDEK()
	if err != nil {
		return RecoveryKey{}, err
	}
	defer func() {
		if dek != nil {
			zero(dek)
		}
	}()
	kek, err := newKEK()
	if err != nil {
		return RecoveryKey{}, err
	}
	defer zero(kek)
	recovery, err := generateRecoveryKey()
	if err != nil {
		return RecoveryKey{}, err
	}
	bundle, err := m.newBundle(mode, passphrase, dek, kek, recovery)
	if err != nil {
		return RecoveryKey{}, err
	}
	kekValue := ""
	if mode == UnsealModeAuto {
		kekValue = base64.StdEncoding.EncodeToString(kek)
	}
	if err := m.writeProvisionJournal(libraryID, kekValue, bundle, false); err != nil {
		return RecoveryKey{}, fmt.Errorf("libencrypt: persist provision journal: %w", err)
	}
	prepared := false
	rollback := func(cause error) (RecoveryKey, error) {
		if prepared && hooks.Rollback != nil {
			if rollbackErr := hooks.Rollback(); rollbackErr != nil {
				return RecoveryKey{}, errors.Join(cause, fmt.Errorf("libencrypt: provision rollback: %w", rollbackErr))
			}
		}
		var cleanupErr error
		cleanupErr = errors.Join(cleanupErr, m.writeOwnerSecret(libraryID, secretKindKEK, ""))
		cleanupErr = errors.Join(cleanupErr, m.writeOwnerSecret(libraryID, secretKindBundle, ""))
		if cleanupErr == nil {
			cleanupErr = m.clearProvisionJournal(libraryID)
		}
		return RecoveryKey{}, errors.Join(cause, cleanupErr)
	}
	if hooks.Prepare != nil {
		if err := hooks.Prepare(OperationCipher{owner: libraryID, dek: dek, format: atRestFormatV2}); err != nil {
			prepared = true // prepare may have reached a fallible tail; always compensate.
			return rollback(err)
		}
		prepared = true
	}
	if err := m.writeOwnerSecret(libraryID, secretKindKEK, kekValue); err != nil {
		return rollback(fmt.Errorf("libencrypt: persist KEK: %w", err))
	}
	if err := m.storeBundle(libraryID, bundle); err != nil {
		return rollback(err)
	}
	if err := m.writeProvisionJournal(libraryID, kekValue, bundle, true); err != nil {
		return rollback(fmt.Errorf("libencrypt: commit provision journal: %w", err))
	}

	m.storeDEK(libraryID, dek, bundle.atRestFormat())
	dek = nil
	// The commit record has served its purpose: the KEK and bundle are durable,
	// so nothing is left to recover. Remove it so the secrets dir keeps no second
	// at-rest copy of the KEK, and so a later Rewrap does not leave a superseded
	// journal behind for the boot path. A failure here is not a provision
	// failure — recovery treats a committed journal as roll-forward.
	_ = m.clearProvisionJournal(libraryID)
	return recovery, nil
}

// RecoverProvisionJournals resolves crash states before any boot unseal. An
// uncommitted journal owns no key generation and is rolled back; a committed
// journal proves its exact v2 owner-bound key refs and rolls forward.
func (m *Manager) RecoverProvisionJournals(owners []string, rollbackUncommitted ...func(string) error) error {
	for _, owner := range owners {
		release := m.acquireLibrary(owner)
		exists, err := m.ownerSecretExists(owner, secretKindProvisionJournal)
		if err != nil {
			release()
			return err
		}
		if !exists {
			release()
			continue
		}
		raw, err := m.readOwnerSecret(owner, secretKindProvisionJournal)
		if err != nil {
			release()
			return err
		}
		var j provisionJournal
		if err := json.Unmarshal([]byte(raw), &j); err != nil || j.Version != provisionJournalVersion {
			release()
			return fmt.Errorf("libencrypt: corrupt provision journal for %s", owner)
		}
		if j.Committed {
			// A committed journal proves its KEK and bundle were durable BEFORE the
			// commit record landed, so only a MISSING generation is a genuinely
			// half-committed provision to roll forward. A generation that no longer
			// matches the journal is a later committed state (a Rewrap mints a fresh
			// KEK/bundle) that superseded it: the journal is stale residue and is
			// removed, never a boot refusal.
			_, err := m.loadBundle(owner)
			switch {
			case errors.Is(err, ErrNotProvisioned):
				if err := m.writeOwnerSecret(owner, secretKindKEK, j.KEK); err != nil {
					release()
					return err
				}
				if err := m.storeBundle(owner, j.Bundle); err != nil {
					release()
					return err
				}
			case err != nil:
				release()
				return err
			}
		} else {
			if len(rollbackUncommitted) != 0 && rollbackUncommitted[0] != nil {
				if err := rollbackUncommitted[0](owner); err != nil {
					release()
					return fmt.Errorf("libencrypt: recover provision preparation for %s: %w", owner, err)
				}
			}
			if err := m.writeOwnerSecret(owner, secretKindKEK, ""); err != nil {
				release()
				return err
			}
			if err := m.writeOwnerSecret(owner, secretKindBundle, ""); err != nil {
				release()
				return err
			}
		}
		if err := m.clearProvisionJournal(owner); err != nil {
			release()
			return err
		}
		release()
	}
	return nil
}

func (m *Manager) RecoverRewrapJournals(owners []string) error {
	for _, owner := range owners {
		release := m.acquireLibrary(owner)
		exists, err := m.ownerSecretExists(owner, secretKindRewrapJournal)
		if err == nil && exists {
			err = m.recoverRewrapJournal(owner)
		}
		release()
		if err != nil {
			return err
		}
	}
	return nil
}

// ProspectiveKeyLocus is response metadata computed before a key commit.
func (m *Manager) ProspectiveKeyLocus(libraryID string, mode UnsealMode) KeyLocusInfo {
	if mode != UnsealModeAuto {
		return KeyLocusInfo{Class: KeyLocusUnknown}
	}
	reporter, ok := m.secrets.(SecretLocusReporter)
	if !ok {
		return KeyLocusInfo{Class: KeyLocusUnknown}
	}
	return reporter.SecretLocus(kekRef(libraryID))
}
