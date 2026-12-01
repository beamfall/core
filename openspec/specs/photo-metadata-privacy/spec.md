# photo-metadata-privacy Specification

## Purpose

Keep a household's location and device metadata private when photo bytes leave the server. While the admin-only strip setting is on, served photo originals and the bulk photo export carry no GPS, location or camera-identifying metadata, and a recognised photo that cannot be parsed safely is refused rather than served unstripped (CORE-3805, CORE-3806).

## Requirements

### Requirement: Served photo originals carry no location or device metadata

While the admin setting `stripPhotoMetadata` is on, the direct byte route SHALL serve image-class
Media without EXIF, XMP and IPTC location and device metadata, keeping orientation and the ICC
colour profile, and SHALL NOT modify files on disk.

#### Scenario: GPS removed from a JPEG

- **WHEN** the setting is on and a Profile fetches the direct bytes of a JPEG whose EXIF carries
  GPS coordinates and orientation 6
- **THEN** the response contains no GPS field and no XMP, and carries an Exif segment whose only
  tag is Orientation 6, with the original ICC profile

#### Scenario: Range requests stay consistent

- **WHEN** the setting is on and a client requests a byte range of a stripped photo
- **THEN** the range is taken from the stripped body and `Content-Length` and `Content-Range`
  describe that body

#### Scenario: Setting off

- **WHEN** an admin turns the setting off
- **THEN** the direct byte route serves the original bytes unchanged

### Requirement: Unparseable recognised photos are refused while stripping

While `stripPhotoMetadata` is on, a recognised JPEG, PNG, WebP, HEIF/AVIF or TIFF file that cannot
be parsed SHALL be refused rather than served with its metadata.

#### Scenario: Truncated JPEG header

- **WHEN** the setting is on and a JPEG's segment list is cut off before its first scan
- **THEN** the direct byte route answers 404 and sends no image bytes

### Requirement: Photo metadata stripping is an admin-only setting

`stripPhotoMetadata` SHALL be readable and writable only through the admin operations that
already gate server configuration, and an absent stored value SHALL read as on.

#### Scenario: Fresh server

- **WHEN** a new server's configuration is read
- **THEN** `stripPhotoMetadata` is true

### Requirement: The bulk photo export honours photo metadata stripping

While the admin setting `stripPhotoMetadata` is on, the bulk photo export SHALL write image-class
Media files without the location and device metadata the direct byte route removes, SHALL record
in the manifest the SHA-256 of the bytes it wrote, and SHALL leave location fields and location
memberships of those items out of the manifest. With the setting off it SHALL export byte-exact
originals and every field.

#### Scenario: GPS JPEG exported with the setting on

- **WHEN** the setting is on and a Library holding a JPEG whose EXIF carries GPS coordinates, with
  a `place` field and a `located-in` location membership, is exported
- **THEN** the exported JPEG has no Exif segment carrying GPS, its manifest digest matches the
  exported bytes, the manifest has no location field or membership, and its album membership is kept

#### Scenario: Setting off

- **WHEN** the setting is off and the same Library is exported
- **THEN** the exported JPEG is byte-exact with the original and the manifest keeps every field and
  membership

#### Scenario: Unparseable photo while stripping

- **WHEN** the setting is on and a recognised JPEG cannot be parsed
- **THEN** the export fails without writing that file and publishes no manifest
