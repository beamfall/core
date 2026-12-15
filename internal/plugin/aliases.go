package plugin

import sdk "github.com/beamfall/plugin-sdk"

type (
	ID                     = sdk.ID
	Bundle                 = sdk.Bundle
	LocaleString           = sdk.LocaleString
	LibraryDefaults        = sdk.LibraryDefaults
	Engagement             = sdk.Engagement
	IdentificationPolicy   = sdk.IdentificationPolicy
	EntityKind             = sdk.EntityKind
	FieldSpec              = sdk.FieldSpec
	MediaSortSpec          = sdk.MediaSortSpec
	ConfigFieldSpec        = sdk.ConfigFieldSpec
	ConfigCondition        = sdk.ConfigCondition
	ConfigOption           = sdk.ConfigOption
	PermissionSpec         = sdk.PermissionSpec
	ActionSpec             = sdk.ActionSpec
	RelationSpec           = sdk.RelationSpec
	LayoutSpec             = sdk.LayoutSpec
	SectionSpec            = sdk.SectionSpec
	FilterOption           = sdk.FilterOption
	SourceSpec             = sdk.SourceSpec
	CreditRoleSpec         = sdk.CreditRoleSpec
	EntityFilter           = sdk.EntityFilter
	MediaFieldRoute        = sdk.MediaFieldRoute
	ScraperSpec            = sdk.ScraperSpec
	ClientAuthSpec         = sdk.ClientAuthSpec
	EntityEnrichmentSpec   = sdk.EntityEnrichmentSpec
	Attribution            = sdk.Attribution
	EntityMap              = sdk.EntityMap
	LabelMapSpec           = sdk.LabelMapSpec
	LoginSpec              = sdk.LoginSpec
	ImporterSpec           = sdk.ImporterSpec
	FamilyScopeSpec        = sdk.FamilyScopeSpec
	SurfaceSpec            = sdk.SurfaceSpec
	SurfaceSlotBinding     = sdk.SurfaceSlotBinding
	SurfacePresentation    = sdk.SurfacePresentation
	SurfaceTemplateDef     = sdk.SurfaceTemplateDef
	SurfaceSlotSchema      = sdk.SurfaceSlotSchema
	CalendarSpec           = sdk.CalendarSpec
	CalendarProjectionSpec = sdk.CalendarProjectionSpec
	Candidate              = sdk.Candidate
	ParsedMedia            = sdk.ParsedMedia
	MatchScorer            = sdk.MatchScorer
	LiveSourceProvider     = sdk.LiveSourceProvider
	LiveSource             = sdk.LiveSource
	LiveOrigin             = sdk.LiveOrigin
	OriginHeader           = sdk.OriginHeader
	ScheduleSlot           = sdk.ScheduleSlot
	ScheduleWindow         = sdk.ScheduleWindow
)

func ArtworkSlots() []string                 { return sdk.ArtworkSlots() }
func Archetypes() []string                   { return sdk.Archetypes() }
func LayoutRoles() []string                  { return sdk.LayoutRoles() }
func LayoutArchetypes() []string             { return sdk.LayoutArchetypes() }
func SectionKinds() []string                 { return sdk.SectionKinds() }
func CardStyles() []string                   { return sdk.CardStyles() }
func CalendarArtworkSlots() []string         { return sdk.CalendarArtworkSlots() }
func CalendarCardStyles() []string           { return sdk.CalendarCardStyles() }
func PlaybackAffordances() []string          { return sdk.PlaybackAffordances() }
func SourceKinds() []string                  { return sdk.SourceKinds() }
func AvailabilityValues() []string           { return sdk.AvailabilityValues() }
func WatchedByAnyProfileValues() []string    { return sdk.WatchedByAnyProfileValues() }
func ValuedSourceKinds() map[string][]string { return sdk.ValuedSourceKinds() }

// OptionalValueSourceKinds re-exports the SDK's optional-value Source kinds
// (next-up's media class).
func OptionalValueSourceKinds() map[string][]string { return sdk.OptionalValueSourceKinds() }
func FieldTypes() []string                          { return sdk.FieldTypes() }
func AuthStyleForms() []string                      { return sdk.AuthStyleForms() }
func TransformKinds() []string                      { return sdk.TransformKinds() }
func FilterableSourceKinds() []string               { return sdk.FilterableSourceKinds() }
func PermissionKinds() []string                     { return sdk.PermissionKinds() }
func ConfigScopes() []string                        { return sdk.ConfigScopes() }
func EffectiveConfigScopes(field ConfigFieldSpec) []string {
	return sdk.EffectiveConfigScopes(field)
}
func ConfigFieldAllowsScope(field ConfigFieldSpec, scope string) bool {
	return sdk.ConfigFieldAllowsScope(field, scope)
}
func ValidateConfigFieldValue(field ConfigFieldSpec, raw string) error {
	return sdk.ValidateConfigFieldValue(field, raw)
}
func SurfacePlacements() []string   { return sdk.SurfacePlacements() }
func SurfaceBindingKinds() []string { return sdk.SurfaceBindingKinds() }
func SurfaceDensities() []string    { return sdk.SurfaceDensities() }
func SurfaceEmphases() []string     { return sdk.SurfaceEmphases() }
func SurfaceTemplateDefinitions() []SurfaceTemplateDef {
	return sdk.SurfaceTemplateDefinitions()
}
func ValidateSurfaceSpecs(pluginID ID, bundle Bundle) error {
	return sdk.ValidateSurfaceSpecs(pluginID, bundle)
}

const (
	IdentificationPolicyQueue = sdk.IdentificationPolicyQueue
	MediaFieldKeyPrefix       = sdk.MediaFieldKeyPrefix
	MediaKindName             = sdk.MediaKindName
	FeatureAudioStation       = sdk.FeatureAudioStation
	FeatureLiveSource         = sdk.FeatureLiveSource
	FeatureParty              = sdk.FeatureParty
)

func L(value string) LocaleString { return sdk.L(value) }

// RenderMediaSubtitle renders a bundle's MediaSubtitle for one Media item in
// one locale (CORE-1226).
func RenderMediaSubtitle(segments []LocaleString, locale string, lookup func(name string) (string, bool)) string {
	return sdk.RenderMediaSubtitle(segments, locale, lookup)
}

// MediaSubtitleLocales lists the locale tags a MediaSubtitle declares.
func MediaSubtitleLocales(segments []LocaleString) []string {
	return sdk.MediaSubtitleLocales(segments)
}

// MediaSubtitleOrdinals lists the structural ordinal placeholders a
// MediaSubtitle may name without declaring them as fields.
func MediaSubtitleOrdinals() []string { return sdk.MediaSubtitleOrdinals() }

// MediaSubtitleFields lists the placeholder names a MediaSubtitle reads.
func MediaSubtitleFields(segments []LocaleString) []string { return sdk.MediaSubtitleFields(segments) }

func LocalFileScraperKind(kind string) bool { return sdk.LocalFileScraperKind(kind) }

func ClassifyMediaFieldKey(key string, mediaFields map[string]string) (MediaFieldRoute, error) {
	return sdk.ClassifyMediaFieldKey(key, mediaFields)
}

// Live Source tune errors (ADR-0244 D4): Resolve returns ErrUnknownLocator
// for a locator the provider no longer recognizes, and LiveOrigin.Validate
// wraps ErrInvalidLiveOrigin.
var (
	ErrUnknownLocator    = sdk.ErrUnknownLocator
	ErrInvalidLiveOrigin = sdk.ErrInvalidLiveOrigin
)
