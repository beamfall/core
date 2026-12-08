package exportv1

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// NewRecord constructs and validates a single Export v1 Record for class and id.
func NewRecord(class, id string, updatedAt time.Time, payload any) (Record, error) {
	if !IsValidClass(class) {
		return Record{}, fmt.Errorf("exportv1: unknown entity class %q", class)
	}
	if strings.TrimSpace(id) == "" {
		return Record{}, fmt.Errorf("exportv1: record id must be non-empty")
	}
	if updatedAt.IsZero() {
		return Record{}, fmt.Errorf("exportv1: record updatedAt must be non-zero")
	}
	var payloadBuf bytes.Buffer
	enc := json.NewEncoder(&payloadBuf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		return Record{}, fmt.Errorf("exportv1: marshal payload for (%s, %s): %w", class, id, err)
	}
	rec := Record{
		FormatVersion: FormatVersion,
		Class:         class,
		ID:            id,
		UpdatedAt:     updatedAt.UTC().Format(time.RFC3339Nano),
		Payload:       bytes.TrimSpace(payloadBuf.Bytes()),
	}
	raw, err := marshalJSONNoEscape(rec)
	if err != nil {
		return Record{}, fmt.Errorf("exportv1: marshal record (%s, %s): %w", class, id, err)
	}
	if _, err := parseAndValidateRecord(class, raw); err != nil {
		return Record{}, fmt.Errorf("exportv1: invalid record (%s, %s): %w", class, id, err)
	}
	return rec, nil
}

// WritePackage writes a deterministic, spec-compliant Beamfall Export Format v1.0.0 directory at dir,
// then verifies the generated package via ValidatePackage before returning its Manifest.
func WritePackage(dir string, pkg Package) (*Manifest, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("exportv1: output directory is empty")
	}
	if strings.TrimSpace(pkg.ExportID) == "" {
		return nil, fmt.Errorf("exportv1: exportID must be non-empty")
	}
	if strings.TrimSpace(pkg.Generator.Name) == "" || strings.TrimSpace(pkg.Generator.Version) == "" {
		return nil, fmt.Errorf("exportv1: generator name and version must be non-empty")
	}
	if !pkg.HouseholdDataDisclosureAcknowledged {
		return nil, fmt.Errorf("exportv1: householdDataDisclosureAcknowledged must be true")
	}
	createdTS, err := time.Parse(time.RFC3339Nano, pkg.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("exportv1: createdAt %q must be valid RFC 3339: %w", pkg.CreatedAt, err)
	}
	createdUTC := createdTS.UTC().Format(time.RFC3339Nano)

	exclusions := make([]Exclusion, 0, len(pkg.Exclusions)+2)
	if pkg.Exclusions == nil {
		exclusions = DefaultPermanentExclusions()
	} else {
		seenCat := make(map[string]struct{}, len(pkg.Exclusions))
		for _, ex := range pkg.Exclusions {
			if ex.Category == "" || ex.Reason == "" {
				return nil, fmt.Errorf("exportv1: exclusion category and reason must be non-empty")
			}
			if _, dup := seenCat[ex.Category]; dup {
				return nil, fmt.Errorf("exportv1: duplicate exclusion category %q", ex.Category)
			}
			seenCat[ex.Category] = struct{}{}
			exclusions = append(exclusions, ex)
		}
		sort.Slice(exclusions, func(i, j int) bool {
			return exclusions[i].Category < exclusions[j].Category
		})
	}

	// Validate and sort records per canonical entity class and record ID.
	byClass := make(map[string][]Record)
	seenRec := make(map[string]map[string]struct{})
	for i, rec := range pkg.Records {
		if rec.FormatVersion == "" {
			rec.FormatVersion = FormatVersion
		}
		raw, err := marshalJSONNoEscape(rec)
		if err != nil {
			return nil, fmt.Errorf("exportv1: marshal record[%d]: %w", i, err)
		}
		lr, err := parseAndValidateRecord("", raw)
		if err != nil {
			return nil, fmt.Errorf("exportv1: invalid record[%d] (%s, %s): %w", i, rec.Class, rec.ID, err)
		}
		if seenRec[lr.rec.Class] == nil {
			seenRec[lr.rec.Class] = make(map[string]struct{})
		}
		if _, dup := seenRec[lr.rec.Class][lr.rec.ID]; dup {
			return nil, fmt.Errorf("exportv1: duplicate record (%s, %s)", lr.rec.Class, lr.rec.ID)
		}
		seenRec[lr.rec.Class][lr.rec.ID] = struct{}{}
		byClass[lr.rec.Class] = append(byClass[lr.rec.Class], lr.rec)
	}
	for cls := range byClass {
		recs := byClass[cls]
		sort.Slice(recs, func(i, j int) bool {
			return recs[i].ID < recs[j].ID
		})
		byClass[cls] = recs
	}

	// Validate and sort media blobs deterministically by (path, mediaID).
	blobs := make([]MediaBlob, len(pkg.MediaBlobs))
	copy(blobs, pkg.MediaBlobs)
	seenMediaIDs := make(map[string]struct{}, len(blobs))
	seenMediaPaths := make(map[string]struct{}, len(blobs))
	for _, b := range blobs {
		if b.MediaID == "" {
			return nil, fmt.Errorf("exportv1: mediaBlob mediaID must be non-empty")
		}
		if !isValidMediaRelPath(b.Path) {
			return nil, fmt.Errorf("exportv1: mediaBlob path %q is invalid", b.Path)
		}
		if b.Protection != ProtectionPlaintext && b.Protection != ProtectionEncrypted {
			return nil, fmt.Errorf("exportv1: mediaBlob protection %q is invalid", b.Protection)
		}
		if _, dup := seenMediaIDs[b.MediaID]; dup {
			return nil, fmt.Errorf("exportv1: duplicate mediaBlob mediaID %q", b.MediaID)
		}
		seenMediaIDs[b.MediaID] = struct{}{}
		if _, dup := seenMediaPaths[b.Path]; dup {
			return nil, fmt.Errorf("exportv1: duplicate mediaBlob path %q", b.Path)
		}
		seenMediaPaths[b.Path] = struct{}{}
	}
	sort.Slice(blobs, func(i, j int) bool {
		if blobs[i].Path != blobs[j].Path {
			return blobs[i].Path < blobs[j].Path
		}
		return blobs[i].MediaID < blobs[j].MediaID
	})

	// Materialize directory tree and files.
	if err := os.MkdirAll(filepath.Join(dir, "schema"), 0o750); err != nil {
		return nil, fmt.Errorf("exportv1: create schema directory: %w", err)
	}
	manifestSchema, recordSchema, err := EmbeddedSchemas()
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(ManifestSchemaPath)), manifestSchema, 0o600); err != nil {
		return nil, fmt.Errorf("exportv1: write %s: %w", ManifestSchemaPath, err)
	}
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(RecordSchemaPath)), recordSchema, 0o600); err != nil {
		return nil, fmt.Errorf("exportv1: write %s: %w", RecordSchemaPath, err)
	}

	mediaObjects := make([]MediaObject, 0, len(blobs))
	for _, b := range blobs {
		dst := filepath.Join(dir, filepath.FromSlash(b.Path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
			return nil, fmt.Errorf("exportv1: create media parent dir for %q: %w", b.Path, err)
		}
		if err := os.WriteFile(dst, b.Content, 0o600); err != nil {
			return nil, fmt.Errorf("exportv1: write media blob %q: %w", b.Path, err)
		}
		mediaObjects = append(mediaObjects, MediaObject{
			MediaID:    b.MediaID,
			Path:       b.Path,
			ByteLength: int64(len(b.Content)),
			SHA256:     sha256Hex(b.Content),
			Protection: b.Protection,
		})
	}

	dataFiles := make([]DataFile, 0, len(byClass))
	if len(byClass) > 0 {
		if err := os.MkdirAll(filepath.Join(dir, "records"), 0o750); err != nil {
			return nil, fmt.Errorf("exportv1: create records directory: %w", err)
		}
	}
	for _, cls := range canonicalClasses {
		recs := byClass[cls]
		if len(recs) == 0 {
			continue
		}
		relPath, err := CanonicalDataFilePath(cls)
		if err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		for _, rec := range recs {
			line, err := marshalJSONNoEscape(rec)
			if err != nil {
				return nil, fmt.Errorf("exportv1: marshal record (%s, %s): %w", rec.Class, rec.ID, err)
			}
			buf.Write(line)
			buf.WriteByte('\n')
		}
		rawFile := buf.Bytes()
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(relPath)), rawFile, 0o600); err != nil {
			return nil, fmt.Errorf("exportv1: write %s: %w", relPath, err)
		}
		dataFiles = append(dataFiles, DataFile{
			Class:        cls,
			Path:         relPath,
			RecordSchema: RecordSchemaPath,
			RecordCount:  len(recs),
			ByteLength:   int64(len(rawFile)),
			SHA256:       sha256Hex(rawFile),
		})
	}

	manifest := Manifest{
		Format:                              FormatName,
		FormatVersion:                       FormatVersion,
		ExportID:                            pkg.ExportID,
		CreatedAt:                           createdUTC,
		Generator:                           pkg.Generator,
		HouseholdDataDisclosureAcknowledged: pkg.HouseholdDataDisclosureAcknowledged,
		DataFiles:                           dataFiles,
		MediaObjects:                        mediaObjects,
		Exclusions:                          exclusions,
	}

	var manifestBuf bytes.Buffer
	mEnc := json.NewEncoder(&manifestBuf)
	mEnc.SetEscapeHTML(false)
	mEnc.SetIndent("", "  ")
	if err := mEnc.Encode(manifest); err != nil {
		return nil, fmt.Errorf("exportv1: marshal manifest.json: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), manifestBuf.Bytes(), 0o600); err != nil {
		return nil, fmt.Errorf("exportv1: write manifest.json: %w", err)
	}

	validated, err := ValidatePackage(dir)
	if err != nil {
		return nil, err
	}
	return &validated.Manifest, nil
}

func marshalJSONNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}
