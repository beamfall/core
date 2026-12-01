## ADDED Requirements

### Requirement: A Photos Library lists its places by country and city

A Photos Library SHALL offer a Places view that lists its `location` Entities grouped by country,
then city, each with a cover and the number of photos the viewer can see there, and SHALL leave out
any place with no photo the viewer can see.

#### Scenario: Places grouped by country

- **WHEN** a viewer opens the Places pivot of a Photos Library with photos in Paris and Lyon, France
- **THEN** a "France" heading lists Lyon and Paris, each with its photo count, and opening one shows
  that place's photos

#### Scenario: Empty places hidden

- **WHEN** a place has no photo the viewer can see
- **THEN** it is not listed, and a Library with no such place shows an empty message

#### Scenario: Only Photos Libraries

- **WHEN** a viewer opens another kind of Library
- **THEN** it shows no Places pivot, and its `/places` address returns to the Library page

### Requirement: Place data never outlives the viewer that read it

Cached place lists, covers and libraryEntities reads SHALL be dropped when the viewer identity
changes, and a read begun before the change SHALL NOT be cached after it.

#### Scenario: Profile switch

- **WHEN** a viewer switches profile after opening Places
- **THEN** the next profile reads its own places and never sees the previous profile's
