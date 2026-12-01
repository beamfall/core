## ADDED Requirements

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
