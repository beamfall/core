// Package photoexport is the bulk photo-export substrate (ADR-0045 §2.9 mode 2,
// extending the My Data export of ADR-0036). It runs a job-substrate job that
// emits every byte-exact original backing a Custodial Library, plus a portable,
// Takeout-style sidecar manifest (album membership, EXIF, Location, captions),
// so a Profile's own photo data exports to another service.
//
// The export is free (§2.7) and read-only: it never mutates the Library. It
// carries NO domain vocabulary (invariant 1) — "album membership" is a generic
// (relation, kind, title) tuple, EXIF/Location/captions are generic Media
// fields, and the manifest reproduces them verbatim without core naming a
// plugin's concepts.
//
// A Sealed Encrypted Library is absent until Unsealed: its plane is unreadable,
// so the store read surfaces store.ErrEncryptedLibraryDBDisabled and the export
// reports the Library as skipped rather than emitting partial data. The
// export-time step-up authorization gate is PANEL-18, not this package; the job
// payload carries the already-authorized request.
//
// While the server setting privacy.strip_photo_metadata is on (CORE-3806), the
// export follows the media byte route (CORE-3805): image-class originals are
// written through photometa without their location and device metadata, the
// manifest digests describe those written bytes, and the location fields and
// memberships the scan derived from the photo are left out of the manifest.
package photoexport

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/beamfall/core/internal/photometa"
	"github.com/beamfall/core/internal/store"
)

// JobKind is the ADR-0013 job-substrate kind for a bulk photo export.
const JobKind store.JobKind = "photo-export"

// ManifestVersion is the schema version stamped into every export manifest so a
// third-party reader can branch on shape. Bump on any breaking manifest change.
const ManifestVersion = 1

// manifestName is the Takeout-style root sidecar a third party reads first.
const manifestName = "export-manifest.json"

// originalsDir is the subtree under the export root that holds the byte-exact
// original files, one directory per Media item.
const originalsDir = "originals"

// ByteDecryptor recovers the byte-exact plaintext original for one file in an
// Encrypted Library from its at-rest ciphertext path. It is the same seam the
// media byte route uses (mediahttp.SetEncryptedBytes); composition wires it off
// libencrypt.Manager. A plaintext Library never calls it (the bytes are copied
// as-is), so a deployment without library encryption may leave it nil.
type ByteDecryptor interface {
	DecryptBytes(libraryID store.LibraryID, ciphertextPath, objectClass, immutableObjectID string) ([]byte, error)
}

// encryptedClassMediaBytes mirrors libencrypt's closed media-bytes ObjectClass
// as a plain string so this package stays decoupled from the crypto layer; the
// adapter validates it fail-closed.
const encryptedClassMediaBytes = "media-bytes"

// Store is the read surface the export needs: the per-Library Media walk, the
// per-Media export payload, both plane-aware, and the server's photo metadata
// privacy setting.
type Store interface {
	MediaIDsForLibrary(ctx context.Context, libraryID store.LibraryID) ([]store.MediaID, error)
	ExportItem(ctx context.Context, mediaID store.MediaID) (store.ExportItem, error)
	StripPhotoMetadata(ctx context.Context) (bool, error)
}

// JobPayload is the durable payload for JobKind. It names the Library to export
// and the destination directory the bytes + manifest are written to. The
// caller's export authority (PANEL-18 step-up) is assumed already granted before
// the job is enqueued; the job is a pure data-plane producer.
type JobPayload struct {
	LibraryID store.LibraryID `json:"libraryID"`
	Dest      string          `json:"dest"`
}

// Marshal encodes a JobPayload for store.EnqueueJob.
func (p JobPayload) Marshal() ([]byte, error) { return json.Marshal(p) }

// Service runs photo-export jobs over a Store, decrypting Encrypted-Library
// originals through the ByteDecryptor.
type Service struct {
	store     Store
	decryptor ByteDecryptor
	now       func() time.Time
}

// NewService builds a Service. decryptor may be nil when no Encrypted Library is
// ever exported; an Encrypted Library then fails closed rather than emitting
// ciphertext.
func NewService(st Store, decryptor ByteDecryptor) *Service {
	return &Service{store: st, decryptor: decryptor, now: time.Now}
}

// RunJob decodes a JobPayload and performs the export. Composition adapts this
// to the jobs.Handler signature (like offlinepack.HandleBuildJob), so this
// package never imports the jobs substrate.
func (s *Service) RunJob(ctx context.Context, payload []byte) error {
	var job JobPayload
	if err := json.Unmarshal(payload, &job); err != nil {
		return err
	}
	_, err := s.Export(ctx, job.LibraryID, job.Dest)
	return err
}

// Manifest is the portable, Takeout-style root sidecar: a third party reads it
// to reconstruct the export without any Beamfall knowledge.
type Manifest struct {
	Version    int             `json:"version"`
	ExportedAt time.Time       `json:"exportedAt"`
	LibraryID  store.LibraryID `json:"libraryID"`
	Encrypted  bool            `json:"encrypted"`
	// MetadataStripped reports that image-class originals were written without
	// their location and device metadata and that location fields and
	// memberships were left out (privacy.strip_photo_metadata, CORE-3806).
	MetadataStripped bool           `json:"metadataStripped,omitempty"`
	Items            []ManifestItem `json:"items"`
}

// ManifestItem is one exported Media item: its descriptive row, the byte-exact
// files written for it (with the relative path they were written to), the
// plugin-enriched fields (EXIF, Location, …), sidecar caption tracks, and the
// generic Entity memberships (album membership, …).
type ManifestItem struct {
	MediaID     store.MediaID     `json:"mediaID"`
	Title       string            `json:"title"`
	Summary     string            `json:"summary,omitempty"`
	Year        int               `json:"year,omitempty"`
	Class       string            `json:"class"`
	Files       []ManifestFile    `json:"files"`
	Fields      []ManifestField   `json:"fields,omitempty"`
	Captions    []ManifestCaption `json:"captions,omitempty"`
	Memberships []ManifestMember  `json:"memberships,omitempty"`
}

// ManifestFile names one byte-exact original written under the originals subtree
// and the full SHA-256 digest a third party can verify the bytes against.
type ManifestFile struct {
	// RelPath is the file's location relative to the export root, using forward
	// slashes so the manifest is portable across operating systems.
	RelPath            string `json:"relPath"`
	ContentFingerprint string `json:"contentFingerprint"`
	VersionLabel       string `json:"versionLabel,omitempty"`
	PartOrdinal        int    `json:"partOrdinal"`
	// PartRole is omitted for an ordinary Part and "motion" for a still's
	// companion clip (ADR-0045 amendment A.1), so a re-import can pair them.
	PartRole string `json:"partRole,omitempty"`
}

// ManifestField is one plugin-declared Media field carried verbatim (EXIF,
// Location, captions text, …). Exactly the member matching Type is set.
type ManifestField struct {
	Name   string     `json:"name"`
	Type   string     `json:"type"`
	Text   string     `json:"text,omitempty"`
	Number float64    `json:"number,omitempty"`
	Flag   bool       `json:"flag,omitempty"`
	Date   *time.Time `json:"date,omitempty"`
}

// ManifestCaption is one sidecar caption track recorded for the item's bytes.
type ManifestCaption struct {
	RelPath  string `json:"relPath"`
	Kind     string `json:"kind"`
	Format   string `json:"format"`
	Language string `json:"language,omitempty"`
	Forced   bool   `json:"forced,omitempty"`
	SDH      bool   `json:"sdh,omitempty"`
}

// ManifestMember is one generic Entity membership: the relation name, the target
// Entity's bare Kind, and its Title. "album membership" is just one such tuple.
type ManifestMember struct {
	Relation string `json:"relation"`
	Kind     string `json:"kind"`
	Title    string `json:"title"`
}

// ErrNoDecryptor is returned when an Encrypted Library is exported but no
// ByteDecryptor was wired — the export fails closed rather than emit ciphertext.
var ErrNoDecryptor = errors.New("photo export: encrypted library requires a byte decryptor")

// Export writes every byte-exact original for libraryID plus a Takeout-style
// manifest under dest, returning the manifest it wrote. dest is created if
// absent. The walk is deterministic (stable Media order) so a re-run reproduces
// the same layout. A Sealed Encrypted Library surfaces its store error
// unchanged (absent until Unsealed).
func (s *Service) Export(ctx context.Context, libraryID store.LibraryID, dest string) (Manifest, error) {
	if libraryID == "" {
		return Manifest{}, errors.New("library ID is required")
	}
	if dest == "" {
		return Manifest{}, errors.New("destination is required")
	}
	ids, err := s.store.MediaIDsForLibrary(ctx, libraryID)
	if err != nil {
		return Manifest{}, err
	}
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return Manifest{}, err
	}
	destRoot, err := os.OpenRoot(dest)
	if err != nil {
		return Manifest{}, err
	}
	defer destRoot.Close()
	if err := destRoot.MkdirAll(originalsDir, 0o700); err != nil {
		return Manifest{}, err
	}
	if err := destRoot.Remove(manifestName); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Manifest{}, err
	}

	// A failed read of the setting strips, as the store's own default does.
	strip, err := s.store.StripPhotoMetadata(ctx)
	if err != nil {
		strip = true
	}

	man := Manifest{
		Version:          ManifestVersion,
		ExportedAt:       s.now().UTC(),
		LibraryID:        libraryID,
		MetadataStripped: strip,
		Items:            make([]ManifestItem, 0, len(ids)),
	}

	for _, id := range ids {
		item, err := s.store.ExportItem(ctx, id)
		if err != nil {
			return Manifest{}, fmt.Errorf("export item %s: %w", id, err)
		}
		man.Encrypted = man.Encrypted || item.Encrypted
		mi, err := s.writeItem(destRoot, item, strip)
		if err != nil {
			return Manifest{}, fmt.Errorf("write item %s: %w", id, err)
		}
		man.Items = append(man.Items, mi)
	}

	blob, err := json.MarshalIndent(man, "", "  ")
	if err != nil {
		return Manifest{}, err
	}
	if err := writeFileAtomicInRoot(destRoot, manifestName, blob); err != nil {
		return Manifest{}, err
	}
	return man, nil
}

// writeItem writes one item's files under originals/<mediaID>/ and returns its
// manifest entry. Every (Version, Part) file is emitted, so a RAW+JPEG pair or a
// Live Photo (still + motion) round-trips intact. With strip set, an image-class
// item's files lose their location and device metadata and its location fields
// and memberships are dropped; every digest is of the bytes actually written.
func (s *Service) writeItem(destRoot *os.Root, item store.ExportItem, strip bool) (ManifestItem, error) {
	strip = strip && item.Media.Class == store.MediaClassImage
	itemRelDir := filepath.Join(originalsDir, safeComponent(string(item.Media.ID)))
	if err := destRoot.MkdirAll(itemRelDir, 0o700); err != nil {
		return ManifestItem{}, err
	}

	mi := ManifestItem{
		MediaID: item.Media.ID,
		Title:   item.Media.Title,
		Summary: item.Media.Summary,
		Year:    item.Media.Year,
		Class:   string(item.Media.Class),
	}

	for i, f := range item.Files {
		name := exportFileName(i, f)
		relOut := filepath.Join(itemRelDir, name)
		digest, err := s.writeExportFile(destRoot, relOut, item, f, strip)
		if err != nil {
			return ManifestItem{}, fmt.Errorf("file %s: %w", name, err)
		}
		mi.Files = append(mi.Files, ManifestFile{
			RelPath:            filepath.ToSlash(filepath.Join(originalsDir, safeComponent(string(item.Media.ID)), name)),
			ContentFingerprint: digest,
			VersionLabel:       f.VersionLabel,
			PartOrdinal:        f.PartOrdinal,
			PartRole:           f.PartRole,
		})
	}

	for _, fld := range item.Fields {
		if strip && isLocationField(fld.Name) {
			continue
		}
		entry := ManifestField{Name: fld.Name, Type: string(fld.Type), Text: fld.Text, Number: fld.Number, Flag: fld.Flag}
		if !fld.Date.IsZero() {
			d := fld.Date.UTC()
			entry.Date = &d
		}
		mi.Fields = append(mi.Fields, entry)
	}
	for _, c := range item.Captions {
		mi.Captions = append(mi.Captions, ManifestCaption{
			RelPath: c.RelPath, Kind: c.Kind, Format: c.Format,
			Language: c.Language, Forced: c.Forced, SDH: c.SDH,
		})
	}
	for _, m := range item.Memberships {
		if strip && isLocationMembership(m) {
			continue
		}
		mi.Memberships = append(mi.Memberships, ManifestMember{Relation: m.Relation, Kind: m.Kind, Title: m.Title})
	}
	return mi, nil
}

// writeExportFile streams one file into destRoot/<relOut> atomically and
// returns its sha256:<hex> content fingerprint. Plaintext originals are
// streamed directly (after regular-file/no-symlink verification) with no fixed
// file-size ceiling so large camera videos export without buffering into RAM.
func (s *Service) writeExportFile(destRoot *os.Root, relOut string, item store.ExportItem, f store.ExportFile, strip bool) (string, error) {
	if item.Encrypted {
		plain, err := s.fileBytes(item, f)
		if err != nil {
			return "", err
		}
		if strip {
			if plain, err = stripPhoto(plain, f.PartRole); err != nil {
				return "", err
			}
		}
		if err := writeFileAtomicInRoot(destRoot, relOut, plain); err != nil {
			return "", err
		}
		return fmt.Sprintf("sha256:%x", sha256.Sum256(plain)), nil
	}
	return streamRegularFileToRoot(destRoot, relOut, f.Path, strip, f.PartRole)
}

func streamRegularFileToRoot(destRoot *os.Root, relOut, srcPath string, strip bool, partRole string) (string, error) {
	srcRoot, err := os.OpenRoot(filepath.Dir(srcPath))
	if err != nil {
		return "", err
	}
	defer srcRoot.Close()
	name := filepath.Base(srcPath)
	entry, err := srcRoot.Lstat(name)
	if err != nil {
		return "", err
	}
	if !entry.Mode().IsRegular() {
		return "", errNotRegularFile
	}
	file, err := srcRoot.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(entry, opened) {
		return "", errNotRegularFile
	}
	var reader io.Reader = file
	if strip {
		stripFn := photometa.Strip
		if partRole == store.PartRoleMotion {
			stripFn = photometa.StripMovie
		}
		view, err := stripFn(file, opened.Size())
		if err != nil {
			return "", fmt.Errorf("strip photo metadata: %w", err)
		}
		if view == nil {
			return "", fmt.Errorf("strip photo metadata: %w", photometa.ErrUnsupported)
		}
		reader = view
	}
	return writeStreamAtomicInRoot(destRoot, relOut, reader)
}

// fileBytes returns the byte-exact original for one file: the at-rest ciphertext
// decrypted for an Encrypted Library, or the file read as-is for a plaintext one.
func (s *Service) fileBytes(item store.ExportItem, f store.ExportFile) ([]byte, error) {
	if item.Encrypted {
		if s.decryptor == nil {
			return nil, ErrNoDecryptor
		}
		// The object identity is the file's persisted content fingerprint —
		// never its path. A file without one has no immutable identity and the
		// export fails closed rather than guessing.
		if f.ContentFingerprint == "" {
			return nil, errors.New("photoexport: encrypted file has no content fingerprint")
		}
		return s.decryptor.DecryptBytes(item.Media.LibraryID, f.Path, encryptedClassMediaBytes, f.ContentFingerprint)
	}
	return readRegularFile(f.Path)
}

var errNotRegularFile = errors.New("photoexport: not a regular file")

func readRegularFile(path string) ([]byte, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	name := filepath.Base(path)
	entry, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !entry.Mode().IsRegular() {
		return nil, errNotRegularFile
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(entry, opened) {
		return nil, errNotRegularFile
	}
	return io.ReadAll(file)
}

// stripPhoto returns plain without its location and device metadata. A Live
// Photo's motion clip (partRole motion) goes through the QuickTime/MP4 strip
// (CORE-4303), every other file through the still one. A recognised container
// that does not parse or an unstrippable/unrecognised format (nil view) fails
// the export rather than writing raw bytes with metadata, the same refusal the
// media byte route makes (CORE-5045).
func stripPhoto(plain []byte, partRole string) ([]byte, error) {
	strip := photometa.Strip
	if partRole == store.PartRoleMotion {
		strip = photometa.StripMovie
	}
	view, err := strip(bytes.NewReader(plain), int64(len(plain)))
	if err != nil {
		return nil, fmt.Errorf("strip photo metadata: %w", err)
	}
	if view == nil {
		return nil, fmt.Errorf("strip photo metadata: %w", photometa.ErrUnsupported)
	}
	return io.ReadAll(view)
}

// isLocationField reports whether a Media field carries where a photo was
// taken: the scan's "place" and any GPS, coordinate or location field.
func isLocationField(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	switch n {
	case "place", "location", "latitude", "longitude", "altitude", "lat", "lon", "lng", "coordinates":
		return true
	}
	return strings.HasPrefix(n, "gps") || strings.HasPrefix(n, "geo")
}

// isLocationMembership reports whether an Entity membership names where a
// photo was taken: a "location" Entity or a "located-in" relation.
func isLocationMembership(m store.MediaMembership) bool {
	return strings.EqualFold(m.Kind, "location") || strings.EqualFold(m.Relation, "located-in")
}

// exportFileName names a file in the originals directory. Multi-file Media
// disambiguate by (version, part) so a RAW+JPEG pair or a Live Photo's two parts
// never collide; the original extension is preserved for third-party readers.
func exportFileName(index int, f store.ExportFile) string {
	ext := filepath.Ext(f.Path)
	base := fmt.Sprintf("file-%02d", index)
	if f.VersionLabel != "" {
		base = fmt.Sprintf("%s-%s", base, safeComponent(f.VersionLabel))
	}
	base = fmt.Sprintf("%s-p%d", base, f.PartOrdinal)
	return base + ext
}

// safeComponent renders an identifier safe as a single path component: any
// separator or traversal char becomes '_', so a hostile id can never escape the
// export root.
func safeComponent(s string) string {
	if s == "" {
		return "_"
	}
	out := []rune(s)
	for i, r := range out {
		switch r {
		case '/', '\\', ':', 0:
			out[i] = '_'
		}
	}
	cleaned := string(out)
	if cleaned == "." || cleaned == ".." {
		return "_"
	}
	return cleaned
}

// writeFileAtomicInRoot writes bytes to relPath inside root via a temp file +
// rename so a crash never leaves a half-written original or manifest. The file
// is 0600 (invariant 5: the export may contain decrypted Encrypted-Library
// bytes).
func writeFileAtomicInRoot(root *os.Root, relPath string, data []byte) error {
	_, err := writeStreamAtomicInRoot(root, relPath, bytes.NewReader(data))
	return err
}

func writeStreamAtomicInRoot(root *os.Root, relPath string, src io.Reader) (string, error) {
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", err
	}
	dir := filepath.Dir(relPath)
	tmpName := ".export-" + hex.EncodeToString(suffix[:]) + ".tmp"
	tmpRel := tmpName
	if dir != "." {
		tmpRel = filepath.Join(dir, tmpName)
	}
	tmp, err := root.OpenFile(tmpRel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, hasher), src); err != nil {
		_ = tmp.Close()
		_ = root.Remove(tmpRel)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = root.Remove(tmpRel)
		return "", err
	}
	if err := root.Chmod(tmpRel, 0o600); err != nil {
		_ = root.Remove(tmpRel)
		return "", err
	}
	if err := root.Rename(tmpRel, relPath); err != nil {
		_ = root.Remove(tmpRel)
		return "", err
	}
	return fmt.Sprintf("sha256:%x", hasher.Sum(nil)), nil
}
