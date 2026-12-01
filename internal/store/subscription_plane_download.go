package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

// subscriptionEnclosureObjectClass is the libencrypt object class of a
// downloaded enclosure: the same class playback decrypts Media bytes with.
const subscriptionEnclosureObjectClass = "media-bytes"

// SubscriptionEnclosureCipher encrypts and decrypts an Encrypted Library's
// subscription downloads; the app's libencrypt adapter implements it. Both
// directions stream, so plaintext never reaches the disk.
type SubscriptionEnclosureCipher interface {
	EncryptObject(libraryID LibraryID, src io.Reader, ciphertextPath, objectClass, immutableObjectID string) error
	OpenDecryptReader(libraryID LibraryID, ciphertextPath, objectClass, immutableObjectID string) (io.ReadSeekCloser, error)
}

// EncryptedEnclosureDownload is one feed entry to download into an Encrypted
// Library. Download streams the enclosure bytes into w; it runs without the
// store lock held.
type EncryptedEnclosureDownload struct {
	SubscriptionID SubscriptionID
	GUID           string
	MIMEType       string
	Position       int
	Now            time.Time
	Cipher         SubscriptionEnclosureCipher
	Download       func(w io.Writer) error
}

// StoreEncryptedSubscriptionEnclosure downloads one entry of an Encrypted
// Library's Subscription and binds it to the entry's Media (CORE-3811). The
// bytes stream into a staging ciphertext object while they are hashed; that
// object is then re-encrypted into the final object bound to the content
// fingerprint, which is what playback decrypts with. No plaintext is written,
// and nothing about the entry leaves the Library's plane.
func (s *Store) StoreEncryptedSubscriptionEnclosure(ctx context.Context, req EncryptedEnclosureDownload) (Media, error) {
	if req.Cipher == nil || req.Download == nil {
		return Media{}, errors.New("encrypted subscription download needs a cipher and a source")
	}
	subscription, title, err := s.encryptedEnclosureTarget(ctx, req.SubscriptionID, req.GUID)
	if err != nil {
		return Media{}, err
	}
	if err := s.SetSubscriptionEntryDownload(ctx, req.SubscriptionID, req.GUID, EntryDownloadQueued, ""); err != nil {
		return Media{}, err
	}
	media, err := s.storeEncryptedEnclosure(ctx, subscription, title, req)
	if err != nil {
		// Best effort: the caller reports err, and the entry stays a
		// download candidate for the next poll.
		_ = s.SetSubscriptionEntryDownload(ctx, req.SubscriptionID, req.GUID, EntryDownloadFailed, "")
		return Media{}, err
	}
	return media, nil
}

// encryptedEnclosureTarget resolves the Encrypted Library Subscription and the
// title of the entry's catalogued Media.
func (s *Store) encryptedEnclosureTarget(ctx context.Context, id SubscriptionID, guid string) (Subscription, string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Subscription{}, "", err
	}
	subscription, plane, err := s.subscriptionOnPlaneLocked(ctx, id)
	if err != nil {
		return Subscription{}, "", err
	}
	if !plane.encrypted {
		return Subscription{}, "", ValidationError("subscription is not in an Encrypted Library")
	}
	var title string
	err = plane.reader.QueryRowContext(ctx, `
		SELECT m.title FROM subscription_entry se JOIN media m ON m.id = se.media_id
		WHERE se.subscription_id = ? AND se.guid = ?
	`, id, guid).Scan(&title)
	if errors.Is(err, sql.ErrNoRows) {
		return Subscription{}, "", ValidationError("subscription entry not found")
	}
	return subscription, title, err
}

// storeEncryptedEnclosure writes the final ciphertext object, records it as
// the entry's download path, and imports it onto the plane.
func (s *Store) storeEncryptedEnclosure(ctx context.Context, subscription Subscription, title string, req EncryptedEnclosureDownload) (Media, error) {
	dir := s.encryptedSubscriptionDir(subscription.LibraryID, subscription.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Media{}, err
	}
	fingerprint, size, err := encryptEnclosureObject(subscription.LibraryID, dir, req)
	if err != nil {
		return Media{}, err
	}
	final := filepath.Join(dir, encryptedEnclosureObjectName(req.GUID))
	if err := s.SetSubscriptionEntryDownload(ctx, req.SubscriptionID, req.GUID, EntryDownloadQueued, final); err != nil {
		_ = os.Remove(final)
		return Media{}, err
	}
	container, codec, class := enclosureMediaFacts(req.MIMEType)
	media, _, err := s.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID:          subscription.LibraryID,
		Path:               final,
		Title:              title,
		Container:          container,
		Codec:              codec,
		Class:              class,
		ContentFingerprint: fingerprint,
		SizeBytes:          size,
		ModTime:            req.Now,
	})
	if err != nil {
		_ = os.Remove(final)
		return Media{}, err
	}
	// The object is now the Media's file. A failure below leaves the entry
	// unseen, so the next poll rewrites the same object and re-binds it.
	if err := s.SetSubscriptionEntryDownload(ctx, req.SubscriptionID, req.GUID, EntryDownloadDownloaded, final); err != nil {
		return Media{}, err
	}
	if err := s.MarkSubscriptionFeedEntrySeen(ctx, req.SubscriptionID, req.GUID, final, req.Now, req.Position); err != nil {
		return Media{}, err
	}
	return media, nil
}

// encryptEnclosureObject streams the download into a staging ciphertext
// object while hashing it, then re-encrypts the staged object into the final
// object bound to the content fingerprint. It returns that fingerprint and the
// plaintext size.
func encryptEnclosureObject(libraryID LibraryID, dir string, req EncryptedEnclosureDownload) (string, int64, error) {
	stagingID := "subscription-staging:" + rand.Text()
	staging := filepath.Join(dir, "."+rand.Text()+".staging.libencrypt")
	defer os.Remove(staging)
	hash := sha256.New()
	counter := &countingWriter{}
	reader, writer := io.Pipe()
	downloaded := make(chan error, 1)
	go func() {
		err := req.Download(io.MultiWriter(writer, hash, counter))
		_ = writer.CloseWithError(err)
		downloaded <- err
	}()
	encryptErr := req.Cipher.EncryptObject(libraryID, reader, staging, subscriptionEnclosureObjectClass, stagingID)
	// Unblock the download if encryption stopped reading early.
	_ = reader.CloseWithError(errors.New("encrypted subscription staging closed"))
	if err := <-downloaded; err != nil {
		return "", 0, err
	}
	if encryptErr != nil {
		return "", 0, encryptErr
	}
	fingerprint := "sha256:" + hex.EncodeToString(hash.Sum(nil))
	staged, err := req.Cipher.OpenDecryptReader(libraryID, staging, subscriptionEnclosureObjectClass, stagingID)
	if err != nil {
		return "", 0, err
	}
	defer staged.Close()
	final := filepath.Join(dir, encryptedEnclosureObjectName(req.GUID))
	if err := req.Cipher.EncryptObject(libraryID, staged, final, subscriptionEnclosureObjectClass, fingerprint); err != nil {
		return "", 0, err
	}
	return fingerprint, counter.n, nil
}

// encryptedEnclosureObjectName names one entry's ciphertext object. Each entry
// has its own object, so retiring one download never touches another's bytes.
func encryptedEnclosureObjectName(guid string) string {
	sum := sha256.Sum256([]byte(guid))
	return hex.EncodeToString(sum[:16]) + ".libencrypt"
}

type countingWriter struct{ n int64 }

func (c *countingWriter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}
