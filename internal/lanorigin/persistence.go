package lanorigin

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"golang.org/x/sys/unix"
)

const (
	persistMagic          = "BFLANST\x00"
	persistEnvelopeV1     = 1
	persistSchemaV1       = 1
	persistSchemaCurrent  = 2
	persistKeyBytes       = 32
	persistNonceBytes     = 12
	persistHeaderBytes    = len(persistMagic) + 1 + 8
	maxPersistedBytes     = 8 << 20
	maxPersistedBindings  = 4096
	maxPersistedScopeRows = 4096
	persistRootName       = "non-backup"
	persistDirName        = "lan-origin"
	persistFileName       = "bindings.enc"
	persistLockName       = "bindings.lock"
)

var (
	ErrStoreUnavailable = errors.New("lanorigin: binding store unavailable")
	ErrStoreCorrupt     = errors.New("lanorigin: binding store corrupt")
	ErrStoreConflict    = errors.New("lanorigin: binding store conflict")
	ErrCommitUncertain  = errors.New("lanorigin: binding store commit uncertain")
)

// StoreKeySource returns a fresh caller-owned copy of the server-local 256-bit
// key used only for the LAN binding store. Implementations must obtain it from
// a non-exported secret facility and honor context cancellation promptly; the
// store zeroes the returned copy and never persists it or includes it in backups.
type StoreKeySource interface {
	LANOriginStoreKey(context.Context) ([]byte, error)
}

// ScopeEpoch is the durable host-owned epoch for one complete scope.
type ScopeEpoch struct {
	Scope Scope  `json:"scope"`
	Epoch uint64 `json:"epoch"`
}

// DurableState is an immutable decrypted snapshot. Generation zero represents
// a missing store; successful writes publish strictly increasing generations.
type DurableState struct {
	Generation uint64
	Bindings   []Binding
	Epochs     []ScopeEpoch
}

// EncryptedStore owns an inode-confined, encrypted state file beneath the
// deliberately backup-excluded <DataDir>/non-backup tree. It is not wired into
// the application composition root, so adding this type cannot activate a LAN
// connector.
type EncryptedStore struct {
	root         *os.Root
	key          StoreKeySource
	gate         chan struct{}
	beforeRename func()
	syncRoot     func(*os.Root) error
}

// OpenEncryptedStore creates and opens the fixed non-backup state directory.
// dataDir is resolved before os.Root is opened; all later operations are
// root-relative and therefore refuse symlink escapes and path replacement.
func OpenEncryptedStore(dataDir string, key StoreKeySource) (*EncryptedStore, error) {
	if dataDir == "" || key == nil {
		return nil, ErrStoreUnavailable
	}
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, ErrStoreUnavailable
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, ErrStoreUnavailable
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, ErrStoreUnavailable
	}
	dataRoot, err := os.OpenRoot(resolved)
	if err != nil {
		return nil, ErrStoreUnavailable
	}
	closeOnError := true
	defer func() {
		if closeOnError {
			_ = dataRoot.Close()
		}
	}()
	rel := filepath.Join(persistRootName, persistDirName)
	if err := mkdirRootDirectory(dataRoot, persistRootName); err != nil {
		return nil, ErrStoreUnavailable
	}
	if err := syncRoot(dataRoot); err != nil {
		return nil, ErrStoreUnavailable
	}
	if err := mkdirRootDirectory(dataRoot, rel); err != nil {
		return nil, ErrStoreUnavailable
	}
	nonBackupRoot, err := dataRoot.OpenRoot(persistRootName)
	if err != nil {
		return nil, ErrStoreUnavailable
	}
	if err := syncRoot(nonBackupRoot); err != nil {
		_ = nonBackupRoot.Close()
		return nil, ErrStoreUnavailable
	}
	if err := nonBackupRoot.Close(); err != nil {
		return nil, ErrStoreUnavailable
	}
	root, err := dataRoot.OpenRoot(rel)
	if err != nil {
		return nil, ErrStoreUnavailable
	}
	if err := dataRoot.Close(); err != nil {
		_ = root.Close()
		return nil, ErrStoreUnavailable
	}
	closeOnError = false
	return &EncryptedStore{root: root, key: key, gate: make(chan struct{}, 1), syncRoot: syncRoot}, nil
}

func (s *EncryptedStore) Close() error {
	if s == nil {
		return nil
	}
	s.gate <- struct{}{}
	defer func() { <-s.gate }()
	if s.root == nil {
		return nil
	}
	err := s.root.Close()
	s.root = nil
	if err != nil {
		return ErrStoreUnavailable
	}
	return nil
}

// Load returns the current immutable snapshot. A missing file is generation
// zero. Authenticated schema-v1 state is migrated atomically under the same
// cross-process lock before it is returned.
func (s *EncryptedStore) Load(ctx context.Context) (DurableState, error) {
	if s == nil || ctx == nil {
		return DurableState{}, ErrStoreUnavailable
	}
	if err := s.enter(ctx); err != nil {
		return DurableState{}, err
	}
	defer s.leave()
	if s.root == nil {
		return DurableState{}, ErrStoreUnavailable
	}
	lock, err := s.lock(ctx)
	if err != nil {
		return DurableState{}, err
	}
	defer unlockStore(lock)
	if err := s.sweepTemps(); err != nil {
		return DurableState{}, err
	}
	state, schema, err := s.loadLocked(ctx)
	if err != nil || state.Generation == 0 || schema == persistSchemaCurrent {
		return state, err
	}
	if err := s.writeLocked(ctx, state); err != nil {
		return DurableState{}, err
	}
	return cloneDurableState(state), nil
}

// CompareAndSwap atomically publishes next when expected is the exact current
// generation. The store owns the new generation; caller-supplied Generation is
// ignored. Missing state has generation zero. A conflict performs no write.
func (s *EncryptedStore) CompareAndSwap(ctx context.Context, expected uint64, next DurableState) (DurableState, error) {
	if s == nil || ctx == nil {
		return DurableState{}, ErrStoreUnavailable
	}
	if expected == ^uint64(0) {
		return DurableState{}, ErrStoreConflict
	}
	next.Generation = expected + 1
	if err := validateDurableState(next); err != nil {
		return DurableState{}, err
	}
	if err := s.enter(ctx); err != nil {
		return DurableState{}, err
	}
	defer s.leave()
	if s.root == nil {
		return DurableState{}, ErrStoreUnavailable
	}
	lock, err := s.lock(ctx)
	if err != nil {
		return DurableState{}, err
	}
	defer unlockStore(lock)
	if err := s.sweepTemps(); err != nil {
		return DurableState{}, err
	}
	current, _, err := s.loadLocked(ctx)
	if err != nil {
		return DurableState{}, err
	}
	if current.Generation != expected {
		return DurableState{}, ErrStoreConflict
	}
	if err := s.writeLocked(ctx, next); err != nil {
		return DurableState{}, err
	}
	return cloneDurableState(next), nil
}

func (s *EncryptedStore) lock(ctx context.Context) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(ErrStoreUnavailable, err)
	}
	file, err := s.root.OpenFile(persistLockName, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, ErrStoreUnavailable
	}
	pathInfo, pathErr := s.root.Lstat(persistLockName)
	fileInfo, fileErr := file.Stat()
	if pathErr != nil || fileErr != nil || !pathInfo.Mode().IsRegular() || pathInfo.Mode()&os.ModeSymlink != 0 || !os.SameFile(pathInfo, fileInfo) {
		_ = file.Close()
		return nil, ErrStoreUnavailable
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return nil, ErrStoreUnavailable
	}
	lockErr := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if lockErr == nil {
		return file, nil
	}
	if !errors.Is(lockErr, unix.EWOULDBLOCK) && !errors.Is(lockErr, unix.EAGAIN) {
		_ = file.Close()
		return nil, ErrStoreUnavailable
	}
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = file.Close()
			return nil, errors.Join(ErrStoreUnavailable, ctx.Err())
		case <-ticker.C:
			lockErr = unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
			if lockErr == nil {
				return file, nil
			}
			if !errors.Is(lockErr, unix.EWOULDBLOCK) && !errors.Is(lockErr, unix.EAGAIN) {
				_ = file.Close()
				return nil, ErrStoreUnavailable
			}
		}
	}
}

func unlockStore(file *os.File) {
	if file == nil {
		return
	}
	_ = unix.Flock(int(file.Fd()), unix.LOCK_UN)
	_ = file.Close()
}

func (s *EncryptedStore) loadLocked(ctx context.Context) (DurableState, int, error) {
	if err := ctx.Err(); err != nil {
		return DurableState{}, 0, errors.Join(ErrStoreUnavailable, err)
	}
	file, err := s.root.Open(persistFileName)
	if errors.Is(err, os.ErrNotExist) {
		return DurableState{}, persistSchemaCurrent, nil
	}
	if err != nil {
		return DurableState{}, 0, ErrStoreUnavailable
	}
	defer file.Close()
	pathInfo, err := s.root.Lstat(persistFileName)
	if err != nil || !pathInfo.Mode().IsRegular() || pathInfo.Mode()&os.ModeSymlink != 0 {
		return DurableState{}, 0, ErrStoreCorrupt
	}
	info, err := file.Stat()
	if err != nil || !os.SameFile(pathInfo, info) || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() <= int64(persistHeaderBytes+persistNonceBytes) || info.Size() > maxPersistedBytes {
		return DurableState{}, 0, ErrStoreCorrupt
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxPersistedBytes+1))
	if err != nil {
		return DurableState{}, 0, ErrStoreUnavailable
	}
	if len(raw) > maxPersistedBytes {
		return DurableState{}, 0, ErrStoreCorrupt
	}
	key, err := s.loadKey(ctx)
	if err != nil {
		return DurableState{}, 0, err
	}
	defer zeroBytes(key)
	if err := ctx.Err(); err != nil {
		return DurableState{}, 0, errors.Join(ErrStoreUnavailable, err)
	}
	state, schema, err := openDurableState(raw, key)
	if err != nil {
		return DurableState{}, 0, err
	}
	return state, schema, nil
}

func (s *EncryptedStore) writeLocked(ctx context.Context, state DurableState) error {
	if err := ctx.Err(); err != nil {
		return errors.Join(ErrStoreUnavailable, err)
	}
	key, err := s.loadKey(ctx)
	if err != nil {
		return err
	}
	raw, err := sealDurableState(state, key, persistSchemaCurrent, rand.Reader)
	zeroBytes(key)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return errors.Join(ErrStoreUnavailable, err)
	}
	var randomName [16]byte
	if _, err := io.ReadFull(rand.Reader, randomName[:]); err != nil {
		return ErrStoreUnavailable
	}
	tmp := ".bindings-" + encodeTempName(randomName[:]) + ".tmp"
	file, err := s.root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return ErrStoreUnavailable
	}
	remove := true
	defer func() {
		_ = file.Close()
		if remove {
			_ = s.root.Remove(tmp)
		}
	}()
	if err := file.Chmod(0o600); err != nil {
		return ErrStoreUnavailable
	}
	if _, err := file.Write(raw); err != nil {
		return ErrStoreUnavailable
	}
	if err := file.Sync(); err != nil {
		return ErrStoreUnavailable
	}
	if err := file.Close(); err != nil {
		return ErrStoreUnavailable
	}
	if s.beforeRename != nil {
		s.beforeRename()
	}
	if err := ctx.Err(); err != nil {
		return errors.Join(ErrStoreUnavailable, err)
	}
	if err := s.root.Rename(tmp, persistFileName); err != nil {
		return ErrStoreUnavailable
	}
	remove = false
	if err := s.syncRoot(s.root); err != nil {
		return ErrCommitUncertain
	}
	return nil
}

func (s *EncryptedStore) loadKey(ctx context.Context) ([]byte, error) {
	key, err := s.key.LANOriginStoreKey(ctx)
	if err != nil || len(key) != persistKeyBytes {
		zeroBytes(key)
		if ctx.Err() != nil {
			return nil, errors.Join(ErrStoreUnavailable, ctx.Err())
		}
		return nil, ErrStoreUnavailable
	}
	copyKey := append([]byte(nil), key...)
	zeroBytes(key)
	return copyKey, nil
}

func (s *EncryptedStore) sweepTemps() error {
	dir, err := s.root.Open(".")
	if err != nil {
		return ErrStoreUnavailable
	}
	entries, err := dir.ReadDir(-1)
	closeErr := dir.Close()
	if err != nil || closeErr != nil {
		return ErrStoreUnavailable
	}
	removed := false
	for _, entry := range entries {
		name := entry.Name()
		if len(name) > len(".bindings-.tmp") && bytes.HasPrefix([]byte(name), []byte(".bindings-")) && bytes.HasSuffix([]byte(name), []byte(".tmp")) {
			if err := s.root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
				return ErrStoreUnavailable
			}
			removed = true
		}
	}
	if removed {
		if err := s.syncRoot(s.root); err != nil {
			return ErrStoreUnavailable
		}
	}
	return nil
}

type diskState struct {
	Schema     int          `json:"schema"`
	Generation uint64       `json:"generation"`
	Bindings   []Binding    `json:"bindings"`
	Epochs     []ScopeEpoch `json:"epochs,omitempty"`
}

func sealDurableState(state DurableState, key []byte, schema int, random io.Reader) ([]byte, error) {
	validationState := state
	if schema == persistSchemaV1 && len(validationState.Epochs) == 0 {
		var err error
		validationState.Epochs, err = deriveEpochs(validationState.Bindings)
		if err != nil {
			return nil, err
		}
	}
	if err := validateDurableState(validationState); err != nil {
		return nil, err
	}
	if schema != persistSchemaV1 && schema != persistSchemaCurrent {
		return nil, ErrStoreCorrupt
	}
	disk := diskState{Schema: schema, Generation: state.Generation, Bindings: state.Bindings, Epochs: state.Epochs}
	plain, err := json.Marshal(disk)
	if err != nil || len(plain) > maxPersistedBytes/2 {
		return nil, ErrStoreUnavailable
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrStoreUnavailable
	}
	aead, err := cipher.NewGCM(block)
	if err != nil || aead.NonceSize() != persistNonceBytes {
		return nil, ErrStoreUnavailable
	}
	header := make([]byte, persistHeaderBytes)
	copy(header, persistMagic)
	header[len(persistMagic)] = persistEnvelopeV1
	binary.BigEndian.PutUint64(header[len(persistMagic)+1:], state.Generation)
	nonce := make([]byte, persistNonceBytes)
	if _, err := io.ReadFull(random, nonce); err != nil {
		return nil, ErrStoreUnavailable
	}
	sealed := aead.Seal(nil, nonce, plain, header)
	if len(header)+len(nonce)+len(sealed) > maxPersistedBytes {
		return nil, ErrStoreUnavailable
	}
	result := append(header, nonce...)
	return append(result, sealed...), nil
}

func openDurableState(raw, key []byte) (DurableState, int, error) {
	if len(raw) <= persistHeaderBytes+persistNonceBytes || string(raw[:len(persistMagic)]) != persistMagic || raw[len(persistMagic)] != persistEnvelopeV1 {
		return DurableState{}, 0, ErrStoreCorrupt
	}
	header := raw[:persistHeaderBytes]
	generation := binary.BigEndian.Uint64(header[len(persistMagic)+1:])
	block, err := aes.NewCipher(key)
	if err != nil {
		return DurableState{}, 0, ErrStoreUnavailable
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return DurableState{}, 0, ErrStoreUnavailable
	}
	nonce := raw[persistHeaderBytes : persistHeaderBytes+persistNonceBytes]
	plain, err := aead.Open(nil, nonce, raw[persistHeaderBytes+persistNonceBytes:], header)
	if err != nil {
		return DurableState{}, 0, ErrStoreCorrupt
	}
	var disk diskState
	decoder := json.NewDecoder(io.LimitReader(bytes.NewReader(plain), maxPersistedBytes/2+1))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&disk); err != nil || decoder.Decode(new(any)) != io.EOF {
		return DurableState{}, 0, ErrStoreCorrupt
	}
	if disk.Generation != generation || (disk.Schema != persistSchemaV1 && disk.Schema != persistSchemaCurrent) {
		return DurableState{}, 0, ErrStoreCorrupt
	}
	if disk.Schema == persistSchemaV1 && len(disk.Epochs) != 0 {
		return DurableState{}, 0, ErrStoreCorrupt
	}
	state := DurableState{Generation: disk.Generation, Bindings: disk.Bindings, Epochs: disk.Epochs}
	if disk.Schema == persistSchemaV1 {
		var migrateErr error
		state.Epochs, migrateErr = deriveEpochs(state.Bindings)
		if migrateErr != nil {
			return DurableState{}, 0, migrateErr
		}
	}
	if err := validateDurableState(state); err != nil {
		return DurableState{}, 0, err
	}
	return cloneDurableState(state), disk.Schema, nil
}

func validateDurableState(state DurableState) error {
	if state.Generation == 0 || len(state.Bindings) > maxPersistedBindings || len(state.Epochs) > maxPersistedScopeRows {
		return ErrStoreCorrupt
	}
	epochs := make(map[Scope]uint64, len(state.Epochs))
	for _, row := range state.Epochs {
		if !validScope(row.Scope) || row.Epoch == 0 || row.Epoch == ^uint64(0) {
			return ErrStoreCorrupt
		}
		if _, exists := epochs[row.Scope]; exists {
			return ErrStoreCorrupt
		}
		epochs[row.Scope] = row.Epoch
	}
	ids := make(map[string]struct{}, len(state.Bindings))
	for _, binding := range state.Bindings {
		if !validOpaqueID(binding.ID) || binding.Version == 0 || binding.Version == ^uint64(0) || binding.Epoch == ^uint64(0) || !binding.OperatorApproved || !validPersistedTime(binding.ExpiresAt) || !validPersistedTime(binding.RevokedAt) {
			return ErrStoreCorrupt
		}
		if _, exists := ids[binding.ID]; exists {
			return ErrStoreCorrupt
		}
		ids[binding.ID] = struct{}{}
		request := IssueRequest{Scope: binding.Scope, Peer: binding.Peer, Zone: binding.Zone, Transport: binding.Transport, Verifier: binding.Verifier, Policy: binding.Policy, OperatorApproved: binding.OperatorApproved, ExpiresAt: binding.ExpiresAt, Epoch: binding.Epoch}
		if err := validateIssue(request); err != nil {
			return ErrStoreCorrupt
		}
		epoch, exists := epochs[binding.Scope]
		if !exists || (binding.RevokedAt.IsZero() && epoch != binding.Epoch) ||
			(!binding.RevokedAt.IsZero() && (binding.Epoch > epoch && (epoch == ^uint64(0) || binding.Epoch != epoch+1))) {
			return ErrStoreCorrupt
		}
	}
	return nil
}

func deriveEpochs(bindings []Binding) ([]ScopeEpoch, error) {
	byScope := make(map[Scope]uint64)
	for _, binding := range bindings {
		if current, exists := byScope[binding.Scope]; exists && current != binding.Epoch {
			return nil, ErrStoreCorrupt
		}
		byScope[binding.Scope] = binding.Epoch
	}
	result := make([]ScopeEpoch, 0, len(byScope))
	for scope, epoch := range byScope {
		result = append(result, ScopeEpoch{Scope: scope, Epoch: epoch})
	}
	sort.Slice(result, func(i, j int) bool {
		return scopeSortKey(result[i].Scope) < scopeSortKey(result[j].Scope)
	})
	return result, nil
}

func scopeSortKey(scope Scope) string {
	return scope.ServerID + "\x00" + scope.PluginID + "\x00" + scope.LibraryID + "\x00" + scope.DeviceID
}

func cloneDurableState(state DurableState) DurableState {
	result := DurableState{Generation: state.Generation, Epochs: append([]ScopeEpoch(nil), state.Epochs...), Bindings: make([]Binding, len(state.Bindings))}
	for i, binding := range state.Bindings {
		result.Bindings[i] = cloneBinding(binding)
	}
	return result
}

func (s *EncryptedStore) enter(ctx context.Context) error {
	select {
	case s.gate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return errors.Join(ErrStoreUnavailable, ctx.Err())
	}
}

func (s *EncryptedStore) leave() { <-s.gate }

func validPersistedTime(value time.Time) bool {
	if value.IsZero() {
		return true
	}
	year := value.UTC().Year()
	return year >= 2000 && year <= 3000
}

func zeroBytes(value []byte) {
	for i := range value {
		value[i] = 0
	}
}

func encodeTempName(value []byte) string {
	const alphabet = "0123456789abcdef"
	result := make([]byte, len(value)*2)
	for i, b := range value {
		result[i*2] = alphabet[b>>4]
		result[i*2+1] = alphabet[b&15]
	}
	return string(result)
}

func syncRoot(root *os.Root) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	err = dir.Sync()
	return errors.Join(err, dir.Close())
}

func mkdirRootDirectory(root *os.Root, name string) error {
	err := root.Mkdir(name, 0o700)
	if err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := root.Lstat(name)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return ErrStoreUnavailable
	}
	return root.Chmod(name, 0o700)
}
