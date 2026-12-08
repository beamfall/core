package exportv1

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type loadedRecord struct {
	rec      Record
	rawObj   map[string]any
	payload  map[string]any
	refs     []Reference
	libIDs   []string // optional typed ID references populated per class
	profile  *string
	mediaID  *string
	parentID *string
	tagID    *string
	collID   *string
	objPaths []string
}

// ValidatePackage validates a Beamfall Export Format v1.0.0 package directory at dir.
// It checks embedded immutable schema equality, recursive duplicate JSON keys, strict schemas,
// path safety and symlink exclusion, SHA-256 digests and byte lengths, canonical ordering,
// exclusion completeness, forbidden biometric/secret fields, and post-read referential integrity.
func ValidatePackage(dir string) (*ValidatedPackage, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("exportv1: package directory is empty")
	}
	rootInfo, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("exportv1: stat package root %q: %w", dir, err)
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("exportv1: package root %q must not be a symlink", dir)
	}
	if !rootInfo.IsDir() {
		return nil, fmt.Errorf("exportv1: package root %q is not a directory", dir)
	}

	if err := ensureNoSymlinks(dir); err != nil {
		return nil, err
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("exportv1: open package root %q: %w", dir, err)
	}
	defer func() { _ = root.Close() }()

	wantManifestSchema, wantRecordSchema, err := EmbeddedSchemas()
	if err != nil {
		return nil, err
	}
	gotManifestSchema, err := readRegularRelFile(root, dir, ManifestSchemaPath)
	if err != nil {
		return nil, fmt.Errorf("exportv1: read %s: %w", ManifestSchemaPath, err)
	}
	if !bytes.Equal(gotManifestSchema, wantManifestSchema) {
		return nil, fmt.Errorf("exportv1: %s does not match immutable v1.0.0 schema", ManifestSchemaPath)
	}
	gotRecordSchema, err := readRegularRelFile(root, dir, RecordSchemaPath)
	if err != nil {
		return nil, fmt.Errorf("exportv1: read %s: %w", RecordSchemaPath, err)
	}
	if !bytes.Equal(gotRecordSchema, wantRecordSchema) {
		return nil, fmt.Errorf("exportv1: %s does not match immutable v1.0.0 schema", RecordSchemaPath)
	}

	manifestRaw, err := readRegularRelFile(root, dir, "manifest.json")
	if err != nil {
		return nil, fmt.Errorf("exportv1: read manifest.json: %w", err)
	}
	manifest, err := parseAndValidateManifest(manifestRaw)
	if err != nil {
		return nil, err
	}

	// Verify schema/, records/, and media/ contain no undeclared files.
	if err := verifyDirectoryInventory(dir, manifest); err != nil {
		return nil, err
	}

	// Validate media objects on disk against declared byteLength and SHA-256.
	mediaObjByPath := make(map[string]MediaObject, len(manifest.MediaObjects))
	mediaPathsByID := make(map[string]map[string]struct{})
	for _, mo := range manifest.MediaObjects {
		if err := verifyRegularRelFileDigest(root, dir, mo.Path, mo.ByteLength, mo.SHA256); err != nil {
			return nil, err
		}
		mediaObjByPath[mo.Path] = mo
		if mediaPathsByID[mo.MediaID] == nil {
			mediaPathsByID[mo.MediaID] = make(map[string]struct{})
		}
		mediaPathsByID[mo.MediaID][mo.Path] = struct{}{}
	}

	// Read and validate every declared dataFile and its JSONL records.
	allRecords := make([]Record, 0)
	byClass := make(map[string][]Record, len(manifest.DataFiles))
	loaded := make([]loadedRecord, 0)
	present := make(map[string]map[string]struct{}, len(canonicalClasses))

	for _, df := range manifest.DataFiles {
		raw, err := readRegularRelFile(root, dir, df.Path)
		if err != nil {
			return nil, fmt.Errorf("exportv1: read dataFile %q: %w", df.Path, err)
		}
		if int64(len(raw)) != df.ByteLength {
			return nil, fmt.Errorf("exportv1: dataFile %q byteLength=%d, got %d", df.Path, df.ByteLength, len(raw))
		}
		sum := sha256Hex(raw)
		if sum != df.SHA256 {
			return nil, fmt.Errorf("exportv1: dataFile %q sha256=%s, got %s", df.Path, df.SHA256, sum)
		}

		fileLoaded, err := parseDataFileRecords(df, raw)
		if err != nil {
			return nil, err
		}
		if len(fileLoaded) != df.RecordCount {
			return nil, fmt.Errorf("exportv1: dataFile %q recordCount=%d, parsed %d lines", df.Path, df.RecordCount, len(fileLoaded))
		}

		classSet := present[df.Class]
		if classSet == nil {
			classSet = make(map[string]struct{}, len(fileLoaded))
			present[df.Class] = classSet
		}
		classRecs := make([]Record, 0, len(fileLoaded))
		for _, lr := range fileLoaded {
			if _, dup := classSet[lr.rec.ID]; dup {
				return nil, fmt.Errorf("exportv1: duplicate record (%s, %s)", lr.rec.Class, lr.rec.ID)
			}
			classSet[lr.rec.ID] = struct{}{}
			classRecs = append(classRecs, lr.rec)
			allRecords = append(allRecords, lr.rec)
			loaded = append(loaded, lr)
		}
		byClass[df.Class] = classRecs
	}

	// Post-read referential integrity, media object matching, and cycle checks.
	if err := verifyReferences(loaded, present, manifest.MediaObjects, mediaObjByPath, mediaPathsByID); err != nil {
		return nil, err
	}

	return &ValidatedPackage{
		Manifest:       manifest,
		Records:        allRecords,
		RecordsByClass: byClass,
	}, nil
}

func parseAndValidateManifest(raw []byte) (Manifest, error) {
	val, err := decodeStrictJSON(raw)
	if err != nil {
		return Manifest{}, fmt.Errorf("exportv1: manifest.json: %w", err)
	}
	obj, ok := val.(map[string]any)
	if !ok {
		return Manifest{}, fmt.Errorf("exportv1: manifest.json top-level must be an object")
	}
	if err := requireExactKeys(obj, []string{
		"format", "formatVersion", "exportID", "createdAt", "generator",
		"householdDataDisclosureAcknowledged", "dataFiles", "mediaObjects", "exclusions",
	}, "manifest"); err != nil {
		return Manifest{}, err
	}

	format, ok := asNonEmptyString(obj["format"])
	if !ok || format != FormatName {
		return Manifest{}, fmt.Errorf("exportv1: manifest.format must be %q", FormatName)
	}
	version, ok := asNonEmptyString(obj["formatVersion"])
	if !ok || version != FormatVersion {
		return Manifest{}, fmt.Errorf("exportv1: manifest.formatVersion must be %q", FormatVersion)
	}
	exportID, ok := asNonEmptyString(obj["exportID"])
	if !ok {
		return Manifest{}, fmt.Errorf("exportv1: manifest.exportID must be a non-empty string")
	}
	createdAt, ok := asNonEmptyString(obj["createdAt"])
	if !ok || !isValidRFC3339(createdAt) {
		return Manifest{}, fmt.Errorf("exportv1: manifest.createdAt must be a valid RFC 3339 date-time")
	}

	genObj, ok := obj["generator"].(map[string]any)
	if !ok {
		return Manifest{}, fmt.Errorf("exportv1: manifest.generator must be an object")
	}
	if err := requireExactKeys(genObj, []string{"name", "version"}, "manifest.generator"); err != nil {
		return Manifest{}, err
	}
	genName, ok := asNonEmptyString(genObj["name"])
	if !ok {
		return Manifest{}, fmt.Errorf("exportv1: manifest.generator.name must be a non-empty string")
	}
	genVer, ok := asNonEmptyString(genObj["version"])
	if !ok {
		return Manifest{}, fmt.Errorf("exportv1: manifest.generator.version must be a non-empty string")
	}

	ack, ok := obj["householdDataDisclosureAcknowledged"].(bool)
	if !ok || !ack {
		return Manifest{}, fmt.Errorf("exportv1: manifest.householdDataDisclosureAcknowledged must be true")
	}

	rawDataFiles, ok := obj["dataFiles"].([]any)
	if !ok {
		return Manifest{}, fmt.Errorf("exportv1: manifest.dataFiles must be an array")
	}
	dataFiles := make([]DataFile, 0, len(rawDataFiles))
	seenClasses := make(map[string]struct{}, len(rawDataFiles))
	seenDataPaths := make(map[string]struct{}, len(rawDataFiles))
	prevClassOrder := -1
	for i, item := range rawDataFiles {
		m, ok := item.(map[string]any)
		if !ok {
			return Manifest{}, fmt.Errorf("exportv1: manifest.dataFiles[%d] must be an object", i)
		}
		if err := requireExactKeys(m, []string{"class", "path", "recordSchema", "recordCount", "byteLength", "sha256"}, fmt.Sprintf("manifest.dataFiles[%d]", i)); err != nil {
			return Manifest{}, err
		}
		cls, ok := asNonEmptyString(m["class"])
		if !ok || !IsValidClass(cls) {
			return Manifest{}, fmt.Errorf("exportv1: manifest.dataFiles[%d].class %q is invalid", i, m["class"])
		}
		if _, dup := seenClasses[cls]; dup {
			return Manifest{}, fmt.Errorf("exportv1: duplicate dataFile class %q", cls)
		}
		seenClasses[cls] = struct{}{}
		orderIdx := classOrderIndex[cls]
		if orderIdx <= prevClassOrder {
			return Manifest{}, fmt.Errorf("exportv1: manifest.dataFiles is not in canonical entity-class order at class %q", cls)
		}
		prevClassOrder = orderIdx

		dfPath, ok := asNonEmptyString(m["path"])
		if !ok || !isValidRecordsRelPath(dfPath) {
			return Manifest{}, fmt.Errorf("exportv1: manifest.dataFiles[%d].path %q is invalid", i, m["path"])
		}
		if _, dup := seenDataPaths[dfPath]; dup {
			return Manifest{}, fmt.Errorf("exportv1: duplicate dataFile path %q", dfPath)
		}
		seenDataPaths[dfPath] = struct{}{}

		recSchema, ok := asNonEmptyString(m["recordSchema"])
		if !ok || recSchema != RecordSchemaPath {
			return Manifest{}, fmt.Errorf("exportv1: manifest.dataFiles[%d].recordSchema must be %q", i, RecordSchemaPath)
		}
		recCount64, ok := asInt64(m["recordCount"])
		if !ok || recCount64 < 0 || recCount64 > int64(math.MaxInt) {
			return Manifest{}, fmt.Errorf("exportv1: manifest.dataFiles[%d].recordCount must be a non-negative integer", i)
		}
		byteLen, ok := asInt64(m["byteLength"])
		if !ok || byteLen < 0 {
			return Manifest{}, fmt.Errorf("exportv1: manifest.dataFiles[%d].byteLength must be a non-negative integer", i)
		}
		sum, ok := asNonEmptyString(m["sha256"])
		if !ok || !isValidSHA256(sum) {
			return Manifest{}, fmt.Errorf("exportv1: manifest.dataFiles[%d].sha256 %q is invalid", i, m["sha256"])
		}
		dataFiles = append(dataFiles, DataFile{
			Class:        cls,
			Path:         dfPath,
			RecordSchema: recSchema,
			RecordCount:  int(recCount64),
			ByteLength:   byteLen,
			SHA256:       sum,
		})
	}

	rawMediaObjects, ok := obj["mediaObjects"].([]any)
	if !ok {
		return Manifest{}, fmt.Errorf("exportv1: manifest.mediaObjects must be an array")
	}
	mediaObjects := make([]MediaObject, 0, len(rawMediaObjects))
	seenMediaIDs := make(map[string]struct{}, len(rawMediaObjects))
	seenMediaPaths := make(map[string]struct{}, len(rawMediaObjects))
	for i, item := range rawMediaObjects {
		m, ok := item.(map[string]any)
		if !ok {
			return Manifest{}, fmt.Errorf("exportv1: manifest.mediaObjects[%d] must be an object", i)
		}
		if err := requireExactKeys(m, []string{"mediaID", "path", "byteLength", "sha256", "protection"}, fmt.Sprintf("manifest.mediaObjects[%d]", i)); err != nil {
			return Manifest{}, err
		}
		mediaID, ok := asNonEmptyString(m["mediaID"])
		if !ok {
			return Manifest{}, fmt.Errorf("exportv1: manifest.mediaObjects[%d].mediaID must be a non-empty string", i)
		}
		if _, dup := seenMediaIDs[mediaID]; dup {
			return Manifest{}, fmt.Errorf("exportv1: duplicate mediaObject mediaID %q", mediaID)
		}
		seenMediaIDs[mediaID] = struct{}{}

		moPath, ok := asNonEmptyString(m["path"])
		if !ok || !isValidMediaRelPath(moPath) {
			return Manifest{}, fmt.Errorf("exportv1: manifest.mediaObjects[%d].path %q is invalid", i, m["path"])
		}
		if _, dup := seenMediaPaths[moPath]; dup {
			return Manifest{}, fmt.Errorf("exportv1: duplicate mediaObject path %q", moPath)
		}
		seenMediaPaths[moPath] = struct{}{}

		byteLen, ok := asInt64(m["byteLength"])
		if !ok || byteLen < 0 {
			return Manifest{}, fmt.Errorf("exportv1: manifest.mediaObjects[%d].byteLength must be a non-negative integer", i)
		}
		sum, ok := asNonEmptyString(m["sha256"])
		if !ok || !isValidSHA256(sum) {
			return Manifest{}, fmt.Errorf("exportv1: manifest.mediaObjects[%d].sha256 %q is invalid", i, m["sha256"])
		}
		prot, ok := asNonEmptyString(m["protection"])
		if !ok || (prot != ProtectionPlaintext && prot != ProtectionEncrypted) {
			return Manifest{}, fmt.Errorf("exportv1: manifest.mediaObjects[%d].protection %q is invalid", i, m["protection"])
		}
		mo := MediaObject{
			MediaID:    mediaID,
			Path:       moPath,
			ByteLength: byteLen,
			SHA256:     sum,
			Protection: prot,
		}
		if i > 0 {
			prev := mediaObjects[i-1]
			if prev.Path > mo.Path || (prev.Path == mo.Path && prev.MediaID >= mo.MediaID) {
				return Manifest{}, fmt.Errorf("exportv1: manifest.mediaObjects is not ordered by (path, mediaID) at %q", mo.Path)
			}
		}
		mediaObjects = append(mediaObjects, mo)
	}

	rawExclusions, ok := obj["exclusions"].([]any)
	if !ok {
		return Manifest{}, fmt.Errorf("exportv1: manifest.exclusions must be an array")
	}
	exclusions := make([]Exclusion, 0, len(rawExclusions))
	seenExcl := make(map[string]Exclusion, len(rawExclusions))
	for i, item := range rawExclusions {
		m, ok := item.(map[string]any)
		if !ok {
			return Manifest{}, fmt.Errorf("exportv1: manifest.exclusions[%d] must be an object", i)
		}
		if err := requireExactKeys(m, []string{"category", "reason", "permanent"}, fmt.Sprintf("manifest.exclusions[%d]", i)); err != nil {
			return Manifest{}, err
		}
		cat, ok := asNonEmptyString(m["category"])
		if !ok {
			return Manifest{}, fmt.Errorf("exportv1: manifest.exclusions[%d].category must be a non-empty string", i)
		}
		if _, dup := seenExcl[cat]; dup {
			return Manifest{}, fmt.Errorf("exportv1: duplicate exclusion category %q", cat)
		}
		reason, ok := asNonEmptyString(m["reason"])
		if !ok {
			return Manifest{}, fmt.Errorf("exportv1: manifest.exclusions[%d].reason must be a non-empty string", i)
		}
		perm, ok := m["permanent"].(bool)
		if !ok {
			return Manifest{}, fmt.Errorf("exportv1: manifest.exclusions[%d].permanent must be a boolean", i)
		}
		ex := Exclusion{Category: cat, Reason: reason, Permanent: perm}
		if i > 0 && exclusions[i-1].Category >= ex.Category {
			return Manifest{}, fmt.Errorf("exportv1: manifest.exclusions is not ordered by category at %q", ex.Category)
		}
		seenExcl[cat] = ex
		exclusions = append(exclusions, ex)
	}

	for _, reqCat := range []string{ExclusionDeviceBoundSecrets, ExclusionFaceBiometricTemplates} {
		ex, ok := seenExcl[reqCat]
		if !ok {
			return Manifest{}, fmt.Errorf("exportv1: manifest.exclusions missing required category %q", reqCat)
		}
		if !ex.Permanent {
			return Manifest{}, fmt.Errorf("exportv1: manifest.exclusions category %q must have permanent=true", reqCat)
		}
	}

	return Manifest{
		Format:                              format,
		FormatVersion:                       version,
		ExportID:                            exportID,
		CreatedAt:                           createdAt,
		Generator:                           Generator{Name: genName, Version: genVer},
		HouseholdDataDisclosureAcknowledged: ack,
		DataFiles:                           dataFiles,
		MediaObjects:                        mediaObjects,
		Exclusions:                          exclusions,
	}, nil
}

func parseDataFileRecords(df DataFile, raw []byte) ([]loadedRecord, error) {
	if !utf8.Valid(raw) {
		return nil, fmt.Errorf("exportv1: dataFile %q is not valid UTF-8", df.Path)
	}
	if len(raw) == 0 {
		return nil, nil
	}
	if bytes.ContainsRune(raw, '\r') {
		return nil, fmt.Errorf("exportv1: dataFile %q must use LF line endings without CR", df.Path)
	}
	text := string(raw)
	text = strings.TrimSuffix(text, "\n")
	lines := strings.Split(text, "\n")

	out := make([]loadedRecord, 0, len(lines))
	var prevID string
	for lineIdx, line := range lines {
		if strings.TrimSpace(line) == "" {
			return nil, fmt.Errorf("exportv1: dataFile %q line %d is empty", df.Path, lineIdx+1)
		}
		lr, err := parseAndValidateRecord(df.Class, []byte(line))
		if err != nil {
			return nil, fmt.Errorf("exportv1: %s line %d: %w", df.Path, lineIdx+1, err)
		}
		if lineIdx > 0 && prevID >= lr.rec.ID {
			if prevID == lr.rec.ID {
				return nil, fmt.Errorf("exportv1: %s line %d: duplicate record id %q", df.Path, lineIdx+1, lr.rec.ID)
			}
			return nil, fmt.Errorf("exportv1: %s line %d: record id %q out of canonical order after %q", df.Path, lineIdx+1, lr.rec.ID, prevID)
		}
		prevID = lr.rec.ID
		out = append(out, lr)
	}
	return out, nil
}

func parseAndValidateRecord(expectedClass string, raw []byte) (loadedRecord, error) {
	val, err := decodeStrictJSON(raw)
	if err != nil {
		return loadedRecord{}, err
	}
	obj, ok := val.(map[string]any)
	if !ok {
		return loadedRecord{}, fmt.Errorf("record must be a JSON object")
	}
	if err := requireExactKeys(obj, []string{"formatVersion", "class", "id", "updatedAt", "payload"}, "record"); err != nil {
		return loadedRecord{}, err
	}

	ver, ok := asNonEmptyString(obj["formatVersion"])
	if !ok || ver != FormatVersion {
		return loadedRecord{}, fmt.Errorf("record.formatVersion must be %q", FormatVersion)
	}
	cls, ok := asNonEmptyString(obj["class"])
	if !ok || !IsValidClass(cls) {
		return loadedRecord{}, fmt.Errorf("record.class %q is invalid", obj["class"])
	}
	if expectedClass != "" && cls != expectedClass {
		return loadedRecord{}, fmt.Errorf("record.class %q does not match declared file class %q", cls, expectedClass)
	}
	id, ok := asNonEmptyString(obj["id"])
	if !ok {
		return loadedRecord{}, fmt.Errorf("record.id must be a non-empty string")
	}
	updatedAt, ok := asNonEmptyString(obj["updatedAt"])
	if !ok || !isValidRFC3339(updatedAt) {
		return loadedRecord{}, fmt.Errorf("record.updatedAt must be a valid RFC 3339 date-time")
	}
	payload, ok := obj["payload"].(map[string]any)
	if !ok {
		return loadedRecord{}, fmt.Errorf("record.payload must be an object")
	}

	if err := checkNoExcludedContentValue(payload, "payload"); err != nil {
		return loadedRecord{}, err
	}

	lr := loadedRecord{
		rec: Record{
			FormatVersion: ver,
			Class:         cls,
			ID:            id,
			UpdatedAt:     updatedAt,
			Payload:       append(json.RawMessage(nil), raw...), // placeholder; replaced below
		},
		rawObj:  obj,
		payload: payload,
	}
	// Preserve canonical encoded payload bytes cleanly from parsed payload object or raw JSON.
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return loadedRecord{}, fmt.Errorf("marshal payload: %w", err)
	}
	lr.rec.Payload = payloadBytes

	switch cls {
	case ClassLibrary:
		err = validateLibraryPayload(payload)
	case ClassProfile:
		lr.libIDs, err = validateProfilePayload(payload)
	case ClassProfilePolicy:
		var pid string
		pid, err = validateProfilePolicyPayload(payload)
		if err == nil {
			lr.profile = &pid
		}
	case ClassMedia:
		var libID string
		var paths []string
		var refs []Reference
		libID, paths, refs, err = validateMediaPayload(payload)
		if err == nil {
			lr.libIDs = []string{libID}
			lr.objPaths = paths
			lr.refs = refs
		}
	case ClassEntity:
		var libID string
		var refs []Reference
		libID, refs, err = validateEntityPayload(payload)
		if err == nil {
			lr.libIDs = []string{libID}
			lr.refs = refs
		}
	case ClassMetadataEdit:
		var ref Reference
		var prof *string
		ref, prof, err = validateMetadataEditPayload(payload)
		if err == nil {
			lr.refs = []Reference{ref}
			lr.profile = prof
		}
	case ClassDisposition:
		var ref Reference
		var prof *string
		ref, prof, err = validateDispositionPayload(payload)
		if err == nil {
			lr.refs = []Reference{ref}
			lr.profile = prof
		}
	case ClassTag:
		lr.parentID, err = validateTagPayload(payload)
	case ClassTagAssignment:
		var tagID string
		var ref Reference
		tagID, ref, err = validateTagAssignmentPayload(payload)
		if err == nil {
			lr.tagID = &tagID
			lr.refs = []Reference{ref}
		}
	case ClassCollection:
		var libID string
		var parent *string
		libID, parent, err = validateCollectionPayload(payload)
		if err == nil {
			lr.libIDs = []string{libID}
			lr.parentID = parent
		}
	case ClassCollectionItem:
		var collID string
		var ref Reference
		collID, ref, err = validateCollectionItemPayload(payload)
		if err == nil {
			lr.collID = &collID
			lr.refs = []Reference{ref}
		}
	case ClassMarker:
		var mid string
		mid, err = validateMarkerPayload(payload)
		if err == nil {
			lr.mediaID = &mid
		}
	case ClassWatchState:
		var pid, mid string
		pid, mid, err = validateWatchStatePayload(payload)
		if err == nil {
			lr.profile = &pid
			lr.mediaID = &mid
		}
	case ClassFieldLock:
		var ref Reference
		var prof *string
		ref, prof, err = validateFieldLockPayload(payload)
		if err == nil {
			lr.refs = []Reference{ref}
			lr.profile = prof
		}
	case ClassObjectHistory:
		var ref Reference
		var actor *string
		ref, actor, err = validateObjectHistoryPayload(payload)
		if err == nil {
			lr.refs = []Reference{ref}
			lr.profile = actor
		}
	default:
		err = fmt.Errorf("unknown entity class %q", cls)
	}
	if err != nil {
		return loadedRecord{}, err
	}
	return lr, nil
}

func validateLibraryPayload(p map[string]any) error {
	if err := requireExactKeys(p, []string{"title", "pluginID", "restricted", "configuration"}, "library.payload"); err != nil {
		return err
	}
	if _, ok := asNonEmptyString(p["title"]); !ok {
		return fmt.Errorf("library.payload.title must be a non-empty string")
	}
	if p["pluginID"] != nil {
		if _, ok := p["pluginID"].(string); !ok {
			return fmt.Errorf("library.payload.pluginID must be string or null")
		}
	}
	if _, ok := p["restricted"].(bool); !ok {
		return fmt.Errorf("library.payload.restricted must be a boolean")
	}
	if _, ok := p["configuration"].(map[string]any); !ok {
		return fmt.Errorf("library.payload.configuration must be an object")
	}
	return nil
}

func validateProfilePayload(p map[string]any) ([]string, error) {
	if err := requireExactKeys(p, []string{"name", "kind", "libraryIDs"}, "profile.payload"); err != nil {
		return nil, err
	}
	if _, ok := asNonEmptyString(p["name"]); !ok {
		return nil, fmt.Errorf("profile.payload.name must be a non-empty string")
	}
	if _, ok := asNonEmptyString(p["kind"]); !ok {
		return nil, fmt.Errorf("profile.payload.kind must be a non-empty string")
	}
	arr, ok := p["libraryIDs"].([]any)
	if !ok {
		return nil, fmt.Errorf("profile.payload.libraryIDs must be an array")
	}
	seen := make(map[string]struct{}, len(arr))
	libIDs := make([]string, 0, len(arr))
	for i, item := range arr {
		id, ok := asNonEmptyString(item)
		if !ok {
			return nil, fmt.Errorf("profile.payload.libraryIDs[%d] must be a non-empty string", i)
		}
		if _, dup := seen[id]; dup {
			return nil, fmt.Errorf("profile.payload.libraryIDs contains duplicate %q", id)
		}
		seen[id] = struct{}{}
		libIDs = append(libIDs, id)
	}
	return libIDs, nil
}

func validateProfilePolicyPayload(p map[string]any) (string, error) {
	if err := requireExactKeys(p, []string{"profileID", "configuration"}, "profilePolicy.payload"); err != nil {
		return "", err
	}
	pid, ok := asNonEmptyString(p["profileID"])
	if !ok {
		return "", fmt.Errorf("profilePolicy.payload.profileID must be a non-empty string")
	}
	if _, ok := p["configuration"].(map[string]any); !ok {
		return "", fmt.Errorf("profilePolicy.payload.configuration must be an object")
	}
	return pid, nil
}

func validateMediaPayload(p map[string]any) (string, []string, []Reference, error) {
	if err := requireExactKeys(p, []string{"libraryID", "title", "fields", "relations", "objects"}, "media.payload"); err != nil {
		return "", nil, nil, err
	}
	libID, ok := asNonEmptyString(p["libraryID"])
	if !ok {
		return "", nil, nil, fmt.Errorf("media.payload.libraryID must be a non-empty string")
	}
	if _, ok := asNonEmptyString(p["title"]); !ok {
		return "", nil, nil, fmt.Errorf("media.payload.title must be a non-empty string")
	}
	if _, ok := p["fields"].(map[string]any); !ok {
		return "", nil, nil, fmt.Errorf("media.payload.fields must be an object")
	}
	refs, err := validateRelationsArray(p["relations"], "media.payload.relations")
	if err != nil {
		return "", nil, nil, err
	}
	rawObjs, ok := p["objects"].([]any)
	if !ok {
		return "", nil, nil, fmt.Errorf("media.payload.objects must be an array")
	}
	paths := make([]string, 0, len(rawObjs))
	for i, item := range rawObjs {
		m, ok := item.(map[string]any)
		if !ok {
			return "", nil, nil, fmt.Errorf("media.payload.objects[%d] must be an object", i)
		}
		if err := requireExactKeys(m, []string{"path"}, fmt.Sprintf("media.payload.objects[%d]", i)); err != nil {
			return "", nil, nil, err
		}
		moPath, ok := asNonEmptyString(m["path"])
		if !ok || !isValidMediaRelPath(moPath) {
			return "", nil, nil, fmt.Errorf("media.payload.objects[%d].path %q is invalid", i, m["path"])
		}
		paths = append(paths, moPath)
	}
	return libID, paths, refs, nil
}

func validateEntityPayload(p map[string]any) (string, []Reference, error) {
	if err := requireExactKeys(p, []string{"libraryID", "kind", "title", "fields", "relations"}, "entity.payload"); err != nil {
		return "", nil, err
	}
	libID, ok := asNonEmptyString(p["libraryID"])
	if !ok {
		return "", nil, fmt.Errorf("entity.payload.libraryID must be a non-empty string")
	}
	if _, ok := asNonEmptyString(p["kind"]); !ok {
		return "", nil, fmt.Errorf("entity.payload.kind must be a non-empty string")
	}
	if _, ok := asNonEmptyString(p["title"]); !ok {
		return "", nil, fmt.Errorf("entity.payload.title must be a non-empty string")
	}
	if _, ok := p["fields"].(map[string]any); !ok {
		return "", nil, fmt.Errorf("entity.payload.fields must be an object")
	}
	refs, err := validateRelationsArray(p["relations"], "entity.payload.relations")
	if err != nil {
		return "", nil, err
	}
	return libID, refs, nil
}

func validateRelationsArray(v any, ctx string) ([]Reference, error) {
	arr, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%s must be an array", ctx)
	}
	var refs []Reference
	for i, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s[%d] must be an object", ctx, i)
		}
		if rawTarget, hasTarget := m["target"]; hasTarget {
			ref, err := parseReference(rawTarget, fmt.Sprintf("%s[%d].target", ctx, i))
			if err != nil {
				return nil, err
			}
			refs = append(refs, ref)
		}
	}
	return refs, nil
}

func validateMetadataEditPayload(p map[string]any) (Reference, *string, error) {
	if err := requireExactKeys(p, []string{"target", "field", "value", "profileID"}, "metadataEdit.payload"); err != nil {
		return Reference{}, nil, err
	}
	ref, err := parseReference(p["target"], "metadataEdit.payload.target")
	if err != nil {
		return Reference{}, nil, err
	}
	field, ok := asNonEmptyString(p["field"])
	if !ok {
		return Reference{}, nil, fmt.Errorf("metadataEdit.payload.field must be a non-empty string")
	}
	if isForbiddenFieldName(field) {
		return Reference{}, nil, fmt.Errorf("metadataEdit.payload.field %q names a permanently excluded category", field)
	}
	prof, ok := asNullableID(p["profileID"])
	if !ok {
		return Reference{}, nil, fmt.Errorf("metadataEdit.payload.profileID must be non-empty string or null")
	}
	return ref, prof, nil
}

func validateDispositionPayload(p map[string]any) (Reference, *string, error) {
	if err := requireExactKeys(p, []string{"target", "profileID", "value"}, "disposition.payload"); err != nil {
		return Reference{}, nil, err
	}
	ref, err := parseReference(p["target"], "disposition.payload.target")
	if err != nil {
		return Reference{}, nil, err
	}
	prof, ok := asNullableID(p["profileID"])
	if !ok {
		return Reference{}, nil, fmt.Errorf("disposition.payload.profileID must be non-empty string or null")
	}
	if _, ok := asNonEmptyString(p["value"]); !ok {
		return Reference{}, nil, fmt.Errorf("disposition.payload.value must be a non-empty string")
	}
	return ref, prof, nil
}

func validateTagPayload(p map[string]any) (*string, error) {
	if err := requireExactKeys(p, []string{"name", "parentTagID"}, "tag.payload"); err != nil {
		return nil, err
	}
	if _, ok := asNonEmptyString(p["name"]); !ok {
		return nil, fmt.Errorf("tag.payload.name must be a non-empty string")
	}
	parent, ok := asNullableID(p["parentTagID"])
	if !ok {
		return nil, fmt.Errorf("tag.payload.parentTagID must be non-empty string or null")
	}
	return parent, nil
}

func validateTagAssignmentPayload(p map[string]any) (string, Reference, error) {
	if err := requireExactKeys(p, []string{"tagID", "target"}, "tagAssignment.payload"); err != nil {
		return "", Reference{}, err
	}
	tagID, ok := asNonEmptyString(p["tagID"])
	if !ok {
		return "", Reference{}, fmt.Errorf("tagAssignment.payload.tagID must be a non-empty string")
	}
	ref, err := parseReference(p["target"], "tagAssignment.payload.target")
	if err != nil {
		return "", Reference{}, err
	}
	return tagID, ref, nil
}

func validateCollectionPayload(p map[string]any) (string, *string, error) {
	if err := requireExactKeys(p, []string{"libraryID", "name", "parentCollectionID", "sortOrder"}, "collection.payload"); err != nil {
		return "", nil, err
	}
	libID, ok := asNonEmptyString(p["libraryID"])
	if !ok {
		return "", nil, fmt.Errorf("collection.payload.libraryID must be a non-empty string")
	}
	if _, ok := asNonEmptyString(p["name"]); !ok {
		return "", nil, fmt.Errorf("collection.payload.name must be a non-empty string")
	}
	parent, ok := asNullableID(p["parentCollectionID"])
	if !ok {
		return "", nil, fmt.Errorf("collection.payload.parentCollectionID must be non-empty string or null")
	}
	if _, ok := asInt64(p["sortOrder"]); !ok {
		return "", nil, fmt.Errorf("collection.payload.sortOrder must be an integer")
	}
	return libID, parent, nil
}

func validateCollectionItemPayload(p map[string]any) (string, Reference, error) {
	if err := requireExactKeys(p, []string{"collectionID", "target", "sortOrder"}, "collectionItem.payload"); err != nil {
		return "", Reference{}, err
	}
	collID, ok := asNonEmptyString(p["collectionID"])
	if !ok {
		return "", Reference{}, fmt.Errorf("collectionItem.payload.collectionID must be a non-empty string")
	}
	ref, err := parseReference(p["target"], "collectionItem.payload.target")
	if err != nil {
		return "", Reference{}, err
	}
	if _, ok := asInt64(p["sortOrder"]); !ok {
		return "", Reference{}, fmt.Errorf("collectionItem.payload.sortOrder must be an integer")
	}
	return collID, ref, nil
}

func validateMarkerPayload(p map[string]any) (string, error) {
	if err := requireExactKeys(p, []string{"mediaID", "title", "startSeconds", "endSeconds", "segmentKind"}, "marker.payload"); err != nil {
		return "", err
	}
	mediaID, ok := asNonEmptyString(p["mediaID"])
	if !ok {
		return "", fmt.Errorf("marker.payload.mediaID must be a non-empty string")
	}
	if _, ok := p["title"].(string); !ok {
		return "", fmt.Errorf("marker.payload.title must be a string")
	}
	start, ok := asFloat64(p["startSeconds"])
	if !ok || start < 0 {
		return "", fmt.Errorf("marker.payload.startSeconds must be a non-negative finite number")
	}
	if p["endSeconds"] != nil {
		end, ok := asFloat64(p["endSeconds"])
		if !ok || end <= 0 {
			return "", fmt.Errorf("marker.payload.endSeconds must be > 0 or null")
		}
	}
	if p["segmentKind"] != nil {
		sk, ok := p["segmentKind"].(string)
		if !ok || !isValidSegmentKind(sk) {
			return "", fmt.Errorf("marker.payload.segmentKind %q is invalid", p["segmentKind"])
		}
	}
	return mediaID, nil
}

func validateWatchStatePayload(p map[string]any) (string, string, error) {
	if err := requireExactKeys(p, []string{"profileID", "mediaID", "positionSeconds", "durationSeconds", "watched", "rating", "playCount"}, "watchState.payload"); err != nil {
		return "", "", err
	}
	pid, ok := asNonEmptyString(p["profileID"])
	if !ok {
		return "", "", fmt.Errorf("watchState.payload.profileID must be a non-empty string")
	}
	mid, ok := asNonEmptyString(p["mediaID"])
	if !ok {
		return "", "", fmt.Errorf("watchState.payload.mediaID must be a non-empty string")
	}
	pos, ok := asFloat64(p["positionSeconds"])
	if !ok || pos < 0 {
		return "", "", fmt.Errorf("watchState.payload.positionSeconds must be a non-negative finite number")
	}
	dur, ok := asFloat64(p["durationSeconds"])
	if !ok || dur < 0 {
		return "", "", fmt.Errorf("watchState.payload.durationSeconds must be a non-negative finite number")
	}
	if _, ok := p["watched"].(bool); !ok {
		return "", "", fmt.Errorf("watchState.payload.watched must be a boolean")
	}
	if p["rating"] != nil {
		if _, ok := asFloat64(p["rating"]); !ok {
			return "", "", fmt.Errorf("watchState.payload.rating must be a finite number or null")
		}
	}
	playCount, ok := asInt64(p["playCount"])
	if !ok || playCount < 0 {
		return "", "", fmt.Errorf("watchState.payload.playCount must be a non-negative integer")
	}
	return pid, mid, nil
}

func validateFieldLockPayload(p map[string]any) (Reference, *string, error) {
	if err := requireExactKeys(p, []string{"target", "field", "locked", "profileID"}, "fieldLock.payload"); err != nil {
		return Reference{}, nil, err
	}
	ref, err := parseReference(p["target"], "fieldLock.payload.target")
	if err != nil {
		return Reference{}, nil, err
	}
	field, ok := asNonEmptyString(p["field"])
	if !ok {
		return Reference{}, nil, fmt.Errorf("fieldLock.payload.field must be a non-empty string")
	}
	if isForbiddenFieldName(field) {
		return Reference{}, nil, fmt.Errorf("fieldLock.payload.field %q names a permanently excluded category", field)
	}
	if _, ok := p["locked"].(bool); !ok {
		return Reference{}, nil, fmt.Errorf("fieldLock.payload.locked must be a boolean")
	}
	prof, ok := asNullableID(p["profileID"])
	if !ok {
		return Reference{}, nil, fmt.Errorf("fieldLock.payload.profileID must be non-empty string or null")
	}
	return ref, prof, nil
}

func validateObjectHistoryPayload(p map[string]any) (Reference, *string, error) {
	if err := requireExactKeys(p, []string{"target", "actorProfileID", "kind", "occurredAt", "before", "after"}, "objectHistory.payload"); err != nil {
		return Reference{}, nil, err
	}
	ref, err := parseReference(p["target"], "objectHistory.payload.target")
	if err != nil {
		return Reference{}, nil, err
	}
	actor, ok := asNullableID(p["actorProfileID"])
	if !ok {
		return Reference{}, nil, fmt.Errorf("objectHistory.payload.actorProfileID must be non-empty string or null")
	}
	if _, ok := asNonEmptyString(p["kind"]); !ok {
		return Reference{}, nil, fmt.Errorf("objectHistory.payload.kind must be a non-empty string")
	}
	occ, ok := asNonEmptyString(p["occurredAt"])
	if !ok || !isValidRFC3339(occ) {
		return Reference{}, nil, fmt.Errorf("objectHistory.payload.occurredAt must be a valid RFC 3339 date-time")
	}
	if p["before"] != nil {
		if _, ok := p["before"].(map[string]any); !ok {
			return Reference{}, nil, fmt.Errorf("objectHistory.payload.before must be object or null")
		}
	}
	if p["after"] != nil {
		if _, ok := p["after"].(map[string]any); !ok {
			return Reference{}, nil, fmt.Errorf("objectHistory.payload.after must be object or null")
		}
	}
	return ref, actor, nil
}

func parseReference(v any, ctx string) (Reference, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return Reference{}, fmt.Errorf("%s must be an object", ctx)
	}
	if err := requireExactKeys(m, []string{"class", "id"}, ctx); err != nil {
		return Reference{}, err
	}
	cls, ok := asNonEmptyString(m["class"])
	if !ok || !IsValidClass(cls) {
		return Reference{}, fmt.Errorf("%s.class %q is unknown", ctx, m["class"])
	}
	id, ok := asNonEmptyString(m["id"])
	if !ok {
		return Reference{}, fmt.Errorf("%s.id must be a non-empty string", ctx)
	}
	return Reference{Class: cls, ID: id}, nil
}

func verifyReferences(
	loaded []loadedRecord,
	present map[string]map[string]struct{},
	mediaObjects []MediaObject,
	mediaObjByPath map[string]MediaObject,
	mediaPathsByID map[string]map[string]struct{},
) error {
	hasRecord := func(class, id string) bool {
		m := present[class]
		if m == nil {
			return false
		}
		_, ok := m[id]
		return ok
	}

	// Build parent graphs for cycle checks on tags and collections.
	tagParents := make(map[string]string)
	collParents := make(map[string]string)

	for _, lr := range loaded {
		for _, ref := range lr.refs {
			if !hasRecord(ref.Class, ref.ID) {
				return fmt.Errorf("exportv1: record (%s, %s) references missing target (%s, %s)", lr.rec.Class, lr.rec.ID, ref.Class, ref.ID)
			}
		}
		for _, libID := range lr.libIDs {
			if !hasRecord(ClassLibrary, libID) {
				return fmt.Errorf("exportv1: record (%s, %s) references missing library %q", lr.rec.Class, lr.rec.ID, libID)
			}
		}
		if lr.profile != nil && !hasRecord(ClassProfile, *lr.profile) {
			return fmt.Errorf("exportv1: record (%s, %s) references missing profile %q", lr.rec.Class, lr.rec.ID, *lr.profile)
		}
		if lr.mediaID != nil && !hasRecord(ClassMedia, *lr.mediaID) {
			return fmt.Errorf("exportv1: record (%s, %s) references missing media %q", lr.rec.Class, lr.rec.ID, *lr.mediaID)
		}
		if lr.tagID != nil && !hasRecord(ClassTag, *lr.tagID) {
			return fmt.Errorf("exportv1: record (%s, %s) references missing tag %q", lr.rec.Class, lr.rec.ID, *lr.tagID)
		}
		if lr.collID != nil && !hasRecord(ClassCollection, *lr.collID) {
			return fmt.Errorf("exportv1: record (%s, %s) references missing collection %q", lr.rec.Class, lr.rec.ID, *lr.collID)
		}
		if lr.rec.Class == ClassTag && lr.parentID != nil {
			if !hasRecord(ClassTag, *lr.parentID) {
				return fmt.Errorf("exportv1: tag %q references missing parentTagID %q", lr.rec.ID, *lr.parentID)
			}
			tagParents[lr.rec.ID] = *lr.parentID
		}
		if lr.rec.Class == ClassCollection && lr.parentID != nil {
			if !hasRecord(ClassCollection, *lr.parentID) {
				return fmt.Errorf("exportv1: collection %q references missing parentCollectionID %q", lr.rec.ID, *lr.parentID)
			}
			collParents[lr.rec.ID] = *lr.parentID
		}
		if lr.rec.Class == ClassMedia {
			seenPaths := make(map[string]struct{}, len(lr.objPaths))
			for _, objPath := range lr.objPaths {
				if _, dup := seenPaths[objPath]; dup {
					return fmt.Errorf("exportv1: media %q lists duplicate object path %q", lr.rec.ID, objPath)
				}
				seenPaths[objPath] = struct{}{}
				mo, ok := mediaObjByPath[objPath]
				if !ok {
					return fmt.Errorf("exportv1: media %q object path %q missing from manifest.mediaObjects", lr.rec.ID, objPath)
				}
				if mo.MediaID != lr.rec.ID {
					return fmt.Errorf("exportv1: media %q object path %q belongs to mediaID %q in manifest.mediaObjects", lr.rec.ID, objPath, mo.MediaID)
				}
			}
			for declaredPath := range mediaPathsByID[lr.rec.ID] {
				if _, ok := seenPaths[declaredPath]; !ok {
					return fmt.Errorf("exportv1: media %q omits declared mediaObject path %q", lr.rec.ID, declaredPath)
				}
			}
		}
	}

	for _, mo := range mediaObjects {
		if !hasRecord(ClassMedia, mo.MediaID) {
			return fmt.Errorf("exportv1: manifest.mediaObjects references missing media record %q", mo.MediaID)
		}
	}

	if err := checkAcyclic(tagParents, ClassTag); err != nil {
		return err
	}
	if err := checkAcyclic(collParents, ClassCollection); err != nil {
		return err
	}
	return nil
}

func checkAcyclic(parents map[string]string, className string) error {
	for start := range parents {
		seen := make(map[string]struct{})
		cur := start
		for {
			if _, ok := seen[cur]; ok {
				return fmt.Errorf("exportv1: %s hierarchy contains cycle at %q", className, cur)
			}
			seen[cur] = struct{}{}
			next, ok := parents[cur]
			if !ok {
				break
			}
			cur = next
		}
	}
	return nil
}

func checkNoExcludedContentValue(v any, ctx string) error {
	switch tv := v.(type) {
	case map[string]any:
		for k, elem := range tv {
			if isForbiddenFieldName(k) {
				return fmt.Errorf("exportv1: forbidden non-portable key %q at %s", k, ctx)
			}
			if err := checkNoExcludedContentValue(elem, ctx+"."+k); err != nil {
				return err
			}
		}
	case []any:
		for i, elem := range tv {
			if err := checkNoExcludedContentValue(elem, fmt.Sprintf("%s[%d]", ctx, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

var forbiddenNormalizedFieldNames = map[string]struct{}{
	"facebiometrictemplate":  {},
	"facebiometrictemplates": {},
	"faceembedding":          {},
	"faceembeddings":         {},
	"facetemplate":           {},
	"facetemplates":          {},
	"biometrictemplate":      {},
	"biometrictemplates":     {},
	"deviceboundsecret":      {},
	"deviceboundsecrets":     {},
	"devicesecret":           {},
	"devicesecrets":          {},
	"signingkey":             {},
	"signingkeys":            {},
	"signingmaterial":        {},
	"privatekey":             {},
	"privatekeys":            {},
	"secretkey":              {},
	"secretkeys":             {},
	"secretkeybytes":         {},
	"encryptionkey":          {},
	"encryptionkeys":         {},
	"recoverykey":            {},
	"recoverykeys":           {},
	"authcredential":         {},
	"authcredentials":        {},
	"passwordhash":           {},
	"passwordhashes":         {},
	"sessionsecret":          {},
	"sessionsecrets":         {},
	"apitoken":               {},
	"apitokens":              {},
	"bearertoken":            {},
	"bearertokens":           {},
	"dekwrap":                {},
	"kek":                    {},
}

func isForbiddenFieldName(name string) bool {
	_, bad := forbiddenNormalizedFieldNames[normalizeExclusionToken(name)]
	return bad
}

func ensureNoSymlinks(dir string) error {
	var visit func(cur string) error
	visit = func(cur string) error {
		entries, err := os.ReadDir(cur)
		if err != nil {
			return fmt.Errorf("exportv1: read directory %q: %w", cur, err)
		}
		for _, ent := range entries {
			full := filepath.Join(cur, ent.Name())
			info, err := os.Lstat(full)
			if err != nil {
				return fmt.Errorf("exportv1: lstat %q: %w", full, err)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("exportv1: symlink forbidden at %q", full)
			}
			if info.IsDir() {
				if err := visit(full); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return visit(dir)
}

func verifyDirectoryInventory(dir string, manifest Manifest) error {
	// Root directory may only contain manifest.json (regular file) and canonical
	// subdirectories schema/, records/, and media/.
	rootEntries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("exportv1: read package root: %w", err)
	}
	for _, ent := range rootEntries {
		info, err := os.Lstat(filepath.Join(dir, ent.Name()))
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("exportv1: symlink forbidden at package root %q", ent.Name())
		}
		switch ent.Name() {
		case "manifest.json", "NOTICE.md":
			if !info.Mode().IsRegular() {
				return fmt.Errorf("exportv1: %s must be a regular file", ent.Name())
			}
		case "schema", "records", "media":
			if !info.IsDir() {
				return fmt.Errorf("exportv1: %s must be a directory", ent.Name())
			}
		default:
			return fmt.Errorf("exportv1: unexpected entry %q in package root", ent.Name())
		}
	}

	// schema/ may only contain the two canonical schema files.
	schemaEntries, err := os.ReadDir(filepath.Join(dir, "schema"))
	if err != nil {
		return fmt.Errorf("exportv1: read schema dir: %w", err)
	}
	for _, ent := range schemaEntries {
		if ent.IsDir() || (ent.Name() != "manifest.schema.json" && ent.Name() != "record.schema.json") {
			return fmt.Errorf("exportv1: unexpected entry %q in schema/", ent.Name())
		}
	}

	// records/ (if present) may only contain declared dataFiles.
	declaredData := make(map[string]struct{}, len(manifest.DataFiles))
	for _, df := range manifest.DataFiles {
		declaredData[df.Path] = struct{}{}
	}
	recordsRoot := filepath.Join(dir, "records")
	if _, err := os.Lstat(recordsRoot); err == nil {
		var walkRecords func(cur, relPrefix string) error //nolint:staticcheck // recursive closure
		walkRecords = func(cur, relPrefix string) error {
			entries, err := os.ReadDir(cur)
			if err != nil {
				return fmt.Errorf("exportv1: read records dir %q: %w", cur, err)
			}
			for _, ent := range entries {
				rel := path.Join(relPrefix, ent.Name())
				full := filepath.Join(cur, ent.Name())
				if ent.IsDir() {
					return fmt.Errorf("exportv1: unexpected directory %q in records/", rel)
				}
				info, err := os.Lstat(full)
				if err != nil {
					return err
				}
				if !info.Mode().IsRegular() {
					return fmt.Errorf("exportv1: non-regular file %q in records/", rel)
				}
				if _, ok := declaredData[rel]; !ok {
					return fmt.Errorf("exportv1: undeclared data file %q", rel)
				}
			}
			return nil
		}
		if err := walkRecords(recordsRoot, "records"); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	// media/ (if present) may only contain declared mediaObjects regular files.
	declaredMedia := make(map[string]struct{}, len(manifest.MediaObjects))
	for _, mo := range manifest.MediaObjects {
		declaredMedia[mo.Path] = struct{}{}
	}
	mediaRoot := filepath.Join(dir, "media")
	if _, err := os.Lstat(mediaRoot); err == nil {
		var walkMedia func(cur, relPrefix string) error
		walkMedia = func(cur, relPrefix string) error {
			entries, err := os.ReadDir(cur)
			if err != nil {
				return fmt.Errorf("exportv1: read media dir %q: %w", cur, err)
			}
			for _, ent := range entries {
				rel := path.Join(relPrefix, ent.Name())
				full := filepath.Join(cur, ent.Name())
				info, err := os.Lstat(full)
				if err != nil {
					return err
				}
				if info.IsDir() {
					if err := walkMedia(full, rel); err != nil {
						return err
					}
					continue
				}
				if !info.Mode().IsRegular() {
					return fmt.Errorf("exportv1: non-regular file %q in media/", rel)
				}
				if _, ok := declaredMedia[rel]; !ok {
					return fmt.Errorf("exportv1: undeclared media object %q", rel)
				}
			}
			return nil
		}
		if err := walkMedia(mediaRoot, "media"); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return nil
}

func ensureRegularRelFile(dir, rel string) error {
	if err := validateRelativePath(rel); err != nil {
		return err
	}
	parts := strings.Split(rel, "/")
	cur := dir
	for i, seg := range parts {
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink forbidden at %q", rel)
		}
		if i < len(parts)-1 {
			if !info.IsDir() {
				return fmt.Errorf("non-directory component along %q", rel)
			}
		} else if !info.Mode().IsRegular() {
			return fmt.Errorf("%q is not a regular file", rel)
		}
	}
	return nil
}

func readRegularRelFile(root *os.Root, dir, rel string) ([]byte, error) {
	if err := ensureRegularRelFile(dir, rel); err != nil {
		return nil, err
	}
	return root.ReadFile(rel)
}

func verifyRegularRelFileDigest(root *os.Root, dir, rel string, wantLen int64, wantSHA string) error {
	if err := ensureRegularRelFile(dir, rel); err != nil {
		return fmt.Errorf("exportv1: read media object %q: %w", rel, err)
	}
	f, err := root.Open(rel)
	if err != nil {
		return fmt.Errorf("exportv1: read media object %q: %w", rel, err)
	}
	defer f.Close()

	h := sha256.New()
	written, err := io.Copy(h, f)
	if err != nil {
		return fmt.Errorf("exportv1: read media object %q: %w", rel, err)
	}
	if written != wantLen {
		return fmt.Errorf("exportv1: media object %q byteLength=%d, got %d", rel, wantLen, written)
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if sum != wantSHA {
		return fmt.Errorf("exportv1: media object %q sha256=%s, got %s", rel, wantSHA, sum)
	}
	return nil
}

func validateRelativePath(p string) error {
	if p == "" || !utf8.ValidString(p) {
		return fmt.Errorf("exportv1: path must be a non-empty valid UTF-8 string")
	}
	if strings.HasPrefix(p, "/") || strings.Contains(p, "//") || strings.Contains(p, "\\") || strings.ContainsRune(p, 0) {
		return fmt.Errorf("exportv1: invalid relative path %q", p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("exportv1: invalid path segment in %q", p)
		}
	}
	return nil
}

func isValidRecordsRelPath(p string) bool {
	if err := validateRelativePath(p); err != nil {
		return false
	}
	if !strings.HasPrefix(p, "records/") || !strings.HasSuffix(p, ".jsonl") {
		return false
	}
	stem := strings.TrimSuffix(strings.TrimPrefix(p, "records/"), ".jsonl")
	if len(stem) == 0 || strings.Contains(stem, "/") {
		return false
	}
	first := stem[0]
	if (first < 'a' || first > 'z') && (first < 'A' || first > 'Z') {
		return false
	}
	for i := 1; i < len(stem); i++ {
		c := stem[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

func isValidMediaRelPath(p string) bool {
	if err := validateRelativePath(p); err != nil {
		return false
	}
	return strings.HasPrefix(p, "media/") && len(p) > len("media/")
}

func isValidSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func isValidRFC3339(s string) bool {
	_, err := time.Parse(time.RFC3339Nano, s)
	return err == nil
}

func isValidSegmentKind(s string) bool {
	switch s {
	case "intro", "credits", "recap", "preview", "commercial":
		return true
	default:
		return false
	}
}

func sha256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func decodeStrictJSON(raw []byte) (any, error) {
	if !utf8.Valid(raw) {
		return nil, fmt.Errorf("invalid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	val, err := readStrictJSONValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("unexpected trailing JSON token")
	}
	return val, nil
}

func readStrictJSONValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch tv := tok.(type) {
	case json.Delim:
		switch tv {
		case '{':
			obj := make(map[string]any)
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := keyTok.(string)
				if !ok {
					return nil, fmt.Errorf("expected string key")
				}
				if _, dup := obj[key]; dup {
					return nil, fmt.Errorf("duplicate JSON object key %q", key)
				}
				val, err := readStrictJSONValue(dec)
				if err != nil {
					return nil, err
				}
				obj[key] = val
			}
			endTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			if endDelim, ok := endTok.(json.Delim); !ok || endDelim != '}' {
				return nil, fmt.Errorf("expected '}'")
			}
			return obj, nil
		case '[':
			arr := make([]any, 0)
			for dec.More() {
				val, err := readStrictJSONValue(dec)
				if err != nil {
					return nil, err
				}
				arr = append(arr, val)
			}
			endTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			if endDelim, ok := endTok.(json.Delim); !ok || endDelim != ']' {
				return nil, fmt.Errorf("expected ']'")
			}
			return arr, nil
		default:
			return nil, fmt.Errorf("unexpected delimiter %v", tv)
		}
	default:
		return tok, nil
	}
}

func requireExactKeys(obj map[string]any, required []string, ctx string) error {
	for _, k := range required {
		if _, ok := obj[k]; !ok {
			return fmt.Errorf("exportv1: %s missing required property %q", ctx, k)
		}
	}
	if len(obj) != len(required) {
		reqSet := make(map[string]struct{}, len(required))
		for _, k := range required {
			reqSet[k] = struct{}{}
		}
		for k := range obj {
			if _, ok := reqSet[k]; !ok {
				return fmt.Errorf("exportv1: %s contains unknown property %q", ctx, k)
			}
		}
	}
	return nil
}

func asNonEmptyString(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok && len(s) >= 1
}

func asNullableID(v any) (*string, bool) {
	if v == nil {
		return nil, true
	}
	s, ok := asNonEmptyString(v)
	if !ok {
		return nil, false
	}
	return &s, true
}

func asInt64(v any) (int64, bool) {
	num, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	r, ok := new(big.Rat).SetString(num.String())
	if !ok || !r.IsInt() {
		return 0, false
	}
	i := r.Num()
	if !i.IsInt64() {
		return 0, false
	}
	return i.Int64(), true
}

func asFloat64(v any) (float64, bool) {
	num, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(num.String(), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}
