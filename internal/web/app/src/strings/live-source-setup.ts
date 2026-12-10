// Live TV library setup (CORE-3984): a live-source plugin reads its channels
// from a playlist address instead of a folder on the server.
export const liveSourceSetupStrings = {
  en: {
    liveSourceHeading: "Live source",
    liveSourcePlaylist: "Playlist address",
    liveSourcePlaylistHint: "The http or https address of an M3U playlist.",
    liveSourcePlaylistRequired: "Enter the playlist's address.",
    liveSourceAddressInvalid: "Enter an http or https address without a user name or password.",
    liveSourceGuide: "Guide address (optional)",
    liveSourceGuideHint: "The http or https address of an XMLTV guide.",
    liveSourceHeaders: "Headers (optional)",
    liveSourceHeadersHint:
      "Sent to the playlist's server, and to the guide when it is on the same server. Saved as secrets and never shown again.",
    liveSourceHeaderName: "Header {number} name",
    liveSourceHeaderValue: "Header {number} value",
    liveSourceHeaderInvalid: "Give each header a name of letters, digits or hyphens, and a value.",
    addLiveSourceHeader: "Add a header",
    removeLiveSourceHeader: "Remove header {number}",
    liveSourceGroups: "Channel groups (optional)",
    liveSourceGroupsHint: "List only channels in these groups. Separate them with commas.",
    liveSourceConfigured:
      "A source is saved. Enter a new one to replace it; saved addresses and headers are never shown.",
    liveSourceNotConfigured:
      "No source saved yet. Add a playlist address so channels can be listed.",
    saveLiveSource: "Save source",
    saveLiveSourceBusy: "Saving…",
    liveSourceSaved: "Source saved. Reading channels now.",
    librarySourceAndOptions: "Source and options",
    couldNotSaveLiveSource: "Could not save the source",
    libraryCreatedLive: "Added {library}. Reading its channels now.",
  },
  fr: {
    liveSourceHeading: "Source en direct",
    liveSourcePlaylist: "Adresse de la playlist",
    liveSourcePlaylistHint: "L’adresse http ou https d’une playlist M3U.",
    liveSourcePlaylistRequired: "Saisissez l’adresse de la playlist.",
    liveSourceAddressInvalid:
      "Saisissez une adresse http ou https sans nom d’utilisateur ni mot de passe.",
    liveSourceGuide: "Adresse du guide (facultatif)",
    liveSourceGuideHint: "L’adresse http ou https d’un guide XMLTV.",
    liveSourceHeaders: "En-têtes (facultatif)",
    liveSourceHeadersHint:
      "Envoyés au serveur de la playlist, et au guide s’il est sur le même serveur. Enregistrés comme secrets et jamais réaffichés.",
    liveSourceHeaderName: "Nom de l’en-tête {number}",
    liveSourceHeaderValue: "Valeur de l’en-tête {number}",
    liveSourceHeaderInvalid:
      "Donnez à chaque en-tête un nom fait de lettres, de chiffres ou de tirets, et une valeur.",
    addLiveSourceHeader: "Ajouter un en-tête",
    removeLiveSourceHeader: "Supprimer l’en-tête {number}",
    liveSourceGroups: "Groupes de chaînes (facultatif)",
    liveSourceGroupsHint:
      "N’afficher que les chaînes de ces groupes. Séparez-les par des virgules.",
    liveSourceConfigured:
      "Une source est enregistrée. Saisissez-en une nouvelle pour la remplacer ; les adresses et en-têtes enregistrés ne sont jamais affichés.",
    liveSourceNotConfigured:
      "Aucune source enregistrée. Ajoutez l’adresse d’une playlist pour lister les chaînes.",
    saveLiveSource: "Enregistrer la source",
    saveLiveSourceBusy: "Enregistrement…",
    liveSourceSaved: "Source enregistrée. Lecture des chaînes en cours.",
    librarySourceAndOptions: "Source et options",
    couldNotSaveLiveSource: "Impossible d’enregistrer la source",
    libraryCreatedLive: "{library} ajoutée. Lecture de ses chaînes en cours.",
  },
  de: {
    liveSourceHeading: "Live-Quelle",
    liveSourcePlaylist: "Playlist-Adresse",
    liveSourcePlaylistHint: "Die http- oder https-Adresse einer M3U-Playlist.",
    liveSourcePlaylistRequired: "Gib die Adresse der Playlist ein.",
    liveSourceAddressInvalid:
      "Gib eine http- oder https-Adresse ohne Benutzernamen und Passwort ein.",
    liveSourceGuide: "Programmführer-Adresse (optional)",
    liveSourceGuideHint: "Die http- oder https-Adresse eines XMLTV-Programmführers.",
    liveSourceHeaders: "Header (optional)",
    liveSourceHeadersHint:
      "Werden an den Server der Playlist gesendet und an den Programmführer, wenn er auf demselben Server liegt. Als Geheimnisse gespeichert und nie wieder angezeigt.",
    liveSourceHeaderName: "Name von Header {number}",
    liveSourceHeaderValue: "Wert von Header {number}",
    liveSourceHeaderInvalid:
      "Gib jedem Header einen Namen aus Buchstaben, Ziffern oder Bindestrichen und einen Wert.",
    addLiveSourceHeader: "Header hinzufügen",
    removeLiveSourceHeader: "Header {number} entfernen",
    liveSourceGroups: "Sendergruppen (optional)",
    liveSourceGroupsHint: "Nur Sender aus diesen Gruppen anzeigen. Trenne sie mit Kommas.",
    liveSourceConfigured:
      "Eine Quelle ist gespeichert. Gib eine neue ein, um sie zu ersetzen; gespeicherte Adressen und Header werden nie angezeigt.",
    liveSourceNotConfigured:
      "Noch keine Quelle gespeichert. Füge eine Playlist-Adresse hinzu, damit Sender angezeigt werden.",
    saveLiveSource: "Quelle speichern",
    saveLiveSourceBusy: "Wird gespeichert…",
    liveSourceSaved: "Quelle gespeichert. Die Sender werden jetzt gelesen.",
    librarySourceAndOptions: "Quelle und Optionen",
    couldNotSaveLiveSource: "Die Quelle konnte nicht gespeichert werden",
    libraryCreatedLive: "{library} hinzugefügt. Die Sender werden jetzt gelesen.",
  },
  es: {
    liveSourceHeading: "Fuente en directo",
    liveSourcePlaylist: "Dirección de la lista",
    liveSourcePlaylistHint: "La dirección http o https de una lista M3U.",
    liveSourcePlaylistRequired: "Escribe la dirección de la lista.",
    liveSourceAddressInvalid:
      "Escribe una dirección http o https sin nombre de usuario ni contraseña.",
    liveSourceGuide: "Dirección de la guía (opcional)",
    liveSourceGuideHint: "La dirección http o https de una guía XMLTV.",
    liveSourceHeaders: "Cabeceras (opcional)",
    liveSourceHeadersHint:
      "Se envían al servidor de la lista, y a la guía si está en el mismo servidor. Se guardan como secretos y no se vuelven a mostrar.",
    liveSourceHeaderName: "Nombre de la cabecera {number}",
    liveSourceHeaderValue: "Valor de la cabecera {number}",
    liveSourceHeaderInvalid:
      "Da a cada cabecera un nombre de letras, dígitos o guiones, y un valor.",
    addLiveSourceHeader: "Añadir una cabecera",
    removeLiveSourceHeader: "Quitar la cabecera {number}",
    liveSourceGroups: "Grupos de canales (opcional)",
    liveSourceGroupsHint: "Mostrar solo los canales de estos grupos. Sepáralos con comas.",
    liveSourceConfigured:
      "Hay una fuente guardada. Escribe una nueva para sustituirla; las direcciones y cabeceras guardadas nunca se muestran.",
    liveSourceNotConfigured:
      "Aún no hay ninguna fuente guardada. Añade la dirección de una lista para mostrar los canales.",
    saveLiveSource: "Guardar fuente",
    saveLiveSourceBusy: "Guardando…",
    liveSourceSaved: "Fuente guardada. Leyendo los canales.",
    librarySourceAndOptions: "Fuente y opciones",
    couldNotSaveLiveSource: "No se pudo guardar la fuente",
    libraryCreatedLive: "Se añadió {library}. Leyendo sus canales.",
  },
  pt: {
    liveSourceHeading: "Fonte ao vivo",
    liveSourcePlaylist: "Endereço da playlist",
    liveSourcePlaylistHint: "O endereço http ou https de uma playlist M3U.",
    liveSourcePlaylistRequired: "Digite o endereço da playlist.",
    liveSourceAddressInvalid: "Digite um endereço http ou https sem nome de usuário nem senha.",
    liveSourceGuide: "Endereço do guia (opcional)",
    liveSourceGuideHint: "O endereço http ou https de um guia XMLTV.",
    liveSourceHeaders: "Cabeçalhos (opcional)",
    liveSourceHeadersHint:
      "Enviados ao servidor da playlist, e ao guia quando ele está no mesmo servidor. Salvos como segredos e nunca mostrados de novo.",
    liveSourceHeaderName: "Nome do cabeçalho {number}",
    liveSourceHeaderValue: "Valor do cabeçalho {number}",
    liveSourceHeaderInvalid:
      "Dê a cada cabeçalho um nome com letras, dígitos ou hífens, e um valor.",
    addLiveSourceHeader: "Adicionar um cabeçalho",
    removeLiveSourceHeader: "Remover o cabeçalho {number}",
    liveSourceGroups: "Grupos de canais (opcional)",
    liveSourceGroupsHint: "Listar só os canais destes grupos. Separe-os com vírgulas.",
    liveSourceConfigured:
      "Há uma fonte salva. Digite uma nova para substituí-la; endereços e cabeçalhos salvos nunca são mostrados.",
    liveSourceNotConfigured:
      "Nenhuma fonte salva ainda. Adicione o endereço de uma playlist para listar os canais.",
    saveLiveSource: "Salvar fonte",
    saveLiveSourceBusy: "Salvando…",
    liveSourceSaved: "Fonte salva. Lendo os canais agora.",
    librarySourceAndOptions: "Fonte e opções",
    couldNotSaveLiveSource: "Não foi possível salvar a fonte",
    libraryCreatedLive: "{library} adicionada. Lendo seus canais agora.",
  },
} as const;
