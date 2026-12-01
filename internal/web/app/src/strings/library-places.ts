// CORE-2993 — a Photos Library's Places pivot: its places grouped by country,
// then city, each with a cover and a photo count.
export const libraryPlacesStrings = {
  en: {
    libraryPivotPlaces: "Places",
    libraryPlacesLabel: "Places by country",
    libraryPlacesEmpty: "No places yet. Photos with a location appear here.",
    libraryPlacesLoadFailed: "Could not load places.",
    libraryPlacesPhotoCount: "{count, plural, one {# photo} other {# photos}}",
    libraryPlacesOther: "Other places",
  },
  fr: {
    libraryPivotPlaces: "Lieux",
    libraryPlacesLabel: "Lieux par pays",
    libraryPlacesEmpty: "Aucun lieu pour l’instant. Les photos localisées apparaissent ici.",
    libraryPlacesLoadFailed: "Impossible de charger les lieux.",
    libraryPlacesPhotoCount: "{count, plural, one {# photo} other {# photos}}",
    libraryPlacesOther: "Autres lieux",
  },
  de: {
    libraryPivotPlaces: "Orte",
    libraryPlacesLabel: "Orte nach Land",
    libraryPlacesEmpty: "Noch keine Orte. Fotos mit Standort erscheinen hier.",
    libraryPlacesLoadFailed: "Orte konnten nicht geladen werden.",
    libraryPlacesPhotoCount: "{count, plural, one {# Foto} other {# Fotos}}",
    libraryPlacesOther: "Weitere Orte",
  },
  es: {
    libraryPivotPlaces: "Lugares",
    libraryPlacesLabel: "Lugares por país",
    libraryPlacesEmpty: "Aún no hay lugares. Las fotos con ubicación aparecen aquí.",
    libraryPlacesLoadFailed: "No se pudieron cargar los lugares.",
    libraryPlacesPhotoCount: "{count, plural, one {# foto} other {# fotos}}",
    libraryPlacesOther: "Otros lugares",
  },
  pt: {
    libraryPivotPlaces: "Lugares",
    libraryPlacesLabel: "Lugares por país",
    libraryPlacesEmpty: "Ainda não há lugares. As fotos com localização aparecem aqui.",
    libraryPlacesLoadFailed: "Não foi possível carregar os lugares.",
    libraryPlacesPhotoCount: "{count, plural, one {# foto} other {# fotos}}",
    libraryPlacesOther: "Outros lugares",
  },
} as const;
