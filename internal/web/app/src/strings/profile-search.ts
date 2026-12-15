export const profileSearchStrings = {
  en: {
    // Profile Settings (ADR-0082 — viewer-resident, self-service per-Profile prefs).
    settingsTitle: "Profile settings",
    settingsLead:
      "Preferences for this profile on this device. Settings for the whole server are in the Console.",
    settingsPlaybackHeading: "Playback",
    settingsAutoSkipHeading: "Auto-skip",
    settingsAutoSkipLead: "Automatically skip these segments instead of showing a skip button.",
    settingsAutoSkipIntro: "Skip intros",
    settingsAutoSkipRecap: "Skip recaps",
    settingsAutoSkipCredits: "Skip credits",
    settingsAutoSkipAd: "Skip ads",
    settingsPlaybackSpeedLabel: "Default playback speed",
    settingsTrimSilence: "Remove long pauses",
    settingsTrimSilenceLead: "Skips long silent gaps when the server has found them in the file.",
    profileSettingsGaplessPlayback: "Gapless playback",
    profileSettingsGaplessPlaybackHint:
      "Pre-buffers the next track for seamless transitions between songs.",
    settingsPrePlay: "Play intros and previews first",
    settingsPrePlayLead:
      "Plays the server's intro clips, then previews where an extension offers them, before a title starts.",
    settingsPrePlayExtrasLabel: "Previews before a title",
    settingsSkipIntervalLabel: "Skip buttons",
    settingsSkipBackLabel: "Skip back",
    settingsSkipForwardLabel: "Skip forward",
    settingsSkipMediaDefault: "Media default",
    settingsSmartRewind: "Smart rewind for spoken audio",
    settingsStillWatchingLabel: "Ask if anyone is still watching",
    settingsStillWatchingLead:
      "After this many items in a row start on their own, pause and ask before the next one.",
    settingsStillWatchingNever: "Never",
    settingsStillWatchingAfter: "{count, plural, one {After # item} other {After # items}}",
    settingsDownstreamAudioLabel: "Audio output",
    settingsDownstreamAudioLead:
      "Choose stereo for TV speakers, or surround when your browser routes audio to a receiver.",
    settingsDownstreamAudioStereo: "Stereo",
    settingsDownstreamAudioSurround: "Surround",
    settingsAccessibilityHeading: "Accessibility",
    settingsReduceMotion: "Reduce motion",
    settingsReduceMotionLead: "Minimize non-essential animations across the app.",
    settingsRecommendHeading: "Recommendations",
    settingsRecommendOptIn: "Personalized recommendations",
    settingsRecommendOptInLead: "Let “Suggested for you” search use what this profile has watched.",
    settingsHouseholdHeading: "Household sharing",
    settingsShareWatchActivity: "Share what I watch with my household",
    settingsShareWatchActivityLead:
      "Let other profiles on this server see titles you watch, favorite, or rate. Restricted libraries are never shared.",
    settingsCreditsHeading: "Credits",
    settingsCreditsLead: "Metadata on this server comes from these sources.",
    settingsManagedNote:
      "Some settings are set by the person who runs the server and are not shown here.",
    settingsSaveFailed: "Could not save this preference.",
    settingsUnavailable: "Preferences are unavailable right now.",
    // Mode-aware search (ADR-0083 §30; ported from internal/web/static/strings.js).
    searchModeLabel: "Search by",
    searchModeKeyword: "Matching words",
    searchModeSemantic: "Similar meaning",
    searchModeRecommend: "Suggested for you",
    searchModeFellBackToKeyword:
      "Search by meaning is not available right now, so these results match your words.",
    searchRestrictedNotice: "Some results may be hidden by your access settings.",
    // Leak-safe no-access / stale deep-link terminal surface (ADR-0083 §32).
  },
  fr: {
    settingsTitle: "Paramètres du profil",
    settingsLead:
      "Préférences de ce profil sur cet appareil. Les réglages de tout le serveur se trouvent dans la Console.",
    settingsPlaybackHeading: "Lecture",
    settingsAutoSkipHeading: "Saut automatique",
    settingsAutoSkipLead: "Sauter automatiquement ces segments au lieu d’afficher un bouton.",
    settingsAutoSkipIntro: "Sauter les introductions",
    settingsAutoSkipRecap: "Sauter les résumés",
    settingsAutoSkipCredits: "Sauter le générique",
    settingsAutoSkipAd: "Sauter les publicités",
    settingsPlaybackSpeedLabel: "Vitesse de lecture par défaut",
    settingsTrimSilence: "Supprimer les longues pauses",
    settingsTrimSilenceLead:
      "Saute les longs silences lorsque le serveur les a repérés dans le fichier.",
    profileSettingsGaplessPlayback: "Lecture sans interruption",
    profileSettingsGaplessPlaybackHint:
      "Précharge la piste suivante pour des transitions fluides entre les morceaux.",
    settingsPrePlay: "Lire d’abord les intros et les aperçus",
    settingsPrePlayLead:
      "Lit les clips d’intro du serveur, puis les aperçus proposés par une extension, avant le début d’un titre.",
    settingsPrePlayExtrasLabel: "Aperçus avant un titre",
    settingsSkipIntervalLabel: "Boutons de saut",
    settingsSkipBackLabel: "Reculer de",
    settingsSkipForwardLabel: "Avancer de",
    settingsSkipMediaDefault: "Selon le média",
    settingsSmartRewind: "Recul intelligent pour les contenus parlés",
    settingsStillWatchingLabel: "Demander si quelqu’un regarde encore",
    settingsStillWatchingLead:
      "Après ce nombre d’éléments lancés automatiquement à la suite, mettre en pause et demander avant le suivant.",
    settingsStillWatchingNever: "Jamais",
    settingsStillWatchingAfter: "{count, plural, one {Après # élément} other {Après # éléments}}",
    settingsDownstreamAudioLabel: "Sortie audio",
    settingsDownstreamAudioLead:
      "Choisissez stéréo pour les haut-parleurs du téléviseur, ou ambiophonique si votre navigateur envoie le son vers un récepteur.",
    settingsDownstreamAudioStereo: "Stéréo",
    settingsDownstreamAudioSurround: "Ambiophonique",
    settingsAccessibilityHeading: "Accessibilité",
    settingsReduceMotion: "Réduire les animations",
    settingsReduceMotionLead: "Limiter les animations non essentielles dans l’application.",
    settingsRecommendHeading: "Recommandations",
    settingsRecommendOptIn: "Recommandations personnalisées",
    settingsRecommendOptInLead:
      "Permettre à la recherche « Suggestions pour vous » d’utiliser ce que ce profil a regardé.",
    settingsHouseholdHeading: "Partage familial",
    settingsShareWatchActivity: "Partager ce que je regarde avec mon foyer",
    settingsShareWatchActivityLead:
      "Permet aux autres profils de ce serveur de voir les titres que vous regardez, mettez en favoris ou notez. Les bibliothèques restreintes ne sont jamais partagées.",
    settingsCreditsHeading: "Crédits",
    settingsCreditsLead: "Les métadonnées de ce serveur proviennent de ces sources.",
    settingsManagedNote:
      "Certains paramètres sont définis par la personne qui gère le serveur et ne sont pas affichés ici.",
    settingsSaveFailed: "Impossible d’enregistrer cette préférence.",
    settingsUnavailable: "Les préférences sont indisponibles pour le moment.",
    searchModeLabel: "Rechercher par",
    searchModeKeyword: "Mots correspondants",
    searchModeSemantic: "Sens proche",
    searchModeRecommend: "Suggestions pour vous",
    searchModeFellBackToKeyword:
      "La recherche par sens n’est pas disponible pour le moment. Ces résultats correspondent à vos mots.",
    searchRestrictedNotice: "Certains résultats peuvent être masqués par vos réglages d’accès.",
  },
  de: {
    settingsTitle: "Profileinstellungen",
    settingsLead:
      "Einstellungen für dieses Profil auf diesem Gerät. Einstellungen für den gesamten Server findest du in der Console.",
    settingsPlaybackHeading: "Wiedergabe",
    settingsAutoSkipHeading: "Automatisch überspringen",
    settingsAutoSkipLead:
      "Diese Abschnitte automatisch überspringen, statt eine Überspringen-Schaltfläche zu zeigen.",
    settingsAutoSkipIntro: "Intros überspringen",
    settingsAutoSkipRecap: "Rückblicke überspringen",
    settingsAutoSkipCredits: "Abspann überspringen",
    settingsAutoSkipAd: "Werbung überspringen",
    settingsPlaybackSpeedLabel: "Standard-Wiedergabegeschwindigkeit",
    settingsTrimSilence: "Lange Pausen entfernen",
    settingsTrimSilenceLead:
      "Überspringt lange stille Lücken, wenn der Server sie in der Datei gefunden hat.",
    profileSettingsGaplessPlayback: "Lückenlose Wiedergabe",
    profileSettingsGaplessPlaybackHint:
      "Puffert den nächsten Titel vorab für nahtlose Übergänge zwischen Liedern.",
    settingsPrePlay: "Intros und Vorschauen zuerst abspielen",
    settingsPrePlayLead:
      "Spielt die Intro-Clips des Servers und dann Vorschauen, die eine Erweiterung anbietet, bevor ein Titel startet.",
    settingsPrePlayExtrasLabel: "Vorschauen vor einem Titel",
    settingsSkipIntervalLabel: "Überspringen-Tasten",
    settingsSkipBackLabel: "Rückwärts springen",
    settingsSkipForwardLabel: "Vorwärts springen",
    settingsSkipMediaDefault: "Je nach Medium",
    settingsSmartRewind: "Intelligentes Zurückspringen bei Sprachinhalten",
    settingsStillWatchingLabel: "Nachfragen, ob noch jemand zuschaut",
    settingsStillWatchingLead:
      "Nach so vielen automatisch startenden Titeln in Folge pausieren und vor dem nächsten nachfragen.",
    settingsStillWatchingNever: "Nie",
    settingsStillWatchingAfter: "{count, plural, one {Nach # Titel} other {Nach # Titeln}}",
    settingsDownstreamAudioLabel: "Audioausgabe",
    settingsDownstreamAudioLead:
      "Wähle Stereo für Fernsehlautsprecher oder Surround, wenn dein Browser den Ton an einen Receiver leitet.",
    settingsDownstreamAudioStereo: "Stereo",
    settingsDownstreamAudioSurround: "Surround",
    settingsAccessibilityHeading: "Barrierefreiheit",
    settingsReduceMotion: "Bewegung reduzieren",
    settingsReduceMotionLead: "Nicht notwendige Animationen in der gesamten App minimieren.",
    settingsRecommendHeading: "Empfehlungen",
    settingsRecommendOptIn: "Personalisierte Empfehlungen",
    settingsRecommendOptInLead:
      "Erlaubt der Suche „Für dich vorgeschlagen“, zu nutzen, was dieses Profil angesehen hat.",
    settingsHouseholdHeading: "Haushaltsfreigabe",
    settingsShareWatchActivity: "Teilen, was ich in meinem Haushalt ansehe",
    settingsShareWatchActivityLead:
      "Ermöglicht anderen Profilen auf diesem Server zu sehen, welche Titel du ansiehst, favorisierst oder bewertest. Eingeschränkte Mediatheken werden nie geteilt.",
    settingsCreditsHeading: "Quellenangaben",
    settingsCreditsLead: "Die Metadaten auf diesem Server stammen aus diesen Quellen.",
    settingsManagedNote:
      "Einige Einstellungen legt die Person fest, die den Server betreibt; sie werden hier nicht angezeigt.",
    settingsSaveFailed: "Diese Einstellung konnte nicht gespeichert werden.",
    settingsUnavailable: "Einstellungen sind gerade nicht verfügbar.",
    searchModeLabel: "Suchen nach",
    searchModeKeyword: "Passende Wörter",
    searchModeSemantic: "Ähnliche Bedeutung",
    searchModeRecommend: "Für dich vorgeschlagen",
    searchModeFellBackToKeyword:
      "Die Suche nach Bedeutung ist gerade nicht verfügbar, deshalb passen diese Ergebnisse zu deinen Wörtern.",
    searchRestrictedNotice:
      "Einige Ergebnisse sind durch deine Zugriffseinstellungen möglicherweise ausgeblendet.",
  },
  es: {
    settingsTitle: "Ajustes del perfil",
    settingsLead:
      "Preferencias de este perfil en este dispositivo. Los ajustes de todo el servidor están en la Console.",
    settingsPlaybackHeading: "Reproducción",
    settingsAutoSkipHeading: "Omisión automática",
    settingsAutoSkipLead:
      "Omitir automáticamente estos segmentos en lugar de mostrar un botón para omitir.",
    settingsAutoSkipIntro: "Omitir introducciones",
    settingsAutoSkipRecap: "Omitir resúmenes",
    settingsAutoSkipCredits: "Omitir créditos",
    settingsAutoSkipAd: "Omitir anuncios",
    settingsPlaybackSpeedLabel: "Velocidad de reproducción predeterminada",
    settingsTrimSilence: "Quitar pausas largas",
    settingsTrimSilenceLead:
      "Omite los silencios largos cuando el servidor los ha encontrado en el archivo.",
    profileSettingsGaplessPlayback: "Reproducción sin pausas",
    profileSettingsGaplessPlaybackHint:
      "Precarga la pista siguiente para lograr transiciones fluidas entre canciones.",
    settingsPrePlay: "Reproducir antes intros y avances",
    settingsPrePlayLead:
      "Reproduce los clips de introducción del servidor y luego los avances que ofrezca una extensión, antes de que empiece un título.",
    settingsPrePlayExtrasLabel: "Avances antes de un título",
    settingsSkipIntervalLabel: "Botones de salto",
    settingsSkipBackLabel: "Saltar hacia atrás",
    settingsSkipForwardLabel: "Saltar hacia delante",
    settingsSkipMediaDefault: "Según el contenido",
    settingsSmartRewind: "Retroceso inteligente para contenido hablado",
    settingsStillWatchingLabel: "Preguntar si alguien sigue viendo",
    settingsStillWatchingLead:
      "Tras esta cantidad de elementos seguidos que empiezan solos, pausa y pregunta antes del siguiente.",
    settingsStillWatchingNever: "Nunca",
    settingsStillWatchingAfter:
      "{count, plural, one {Después de # elemento} other {Después de # elementos}}",
    settingsDownstreamAudioLabel: "Salida de audio",
    settingsDownstreamAudioLead:
      "Elige estéreo para los altavoces del televisor, o envolvente si tu navegador envía el audio a un receptor.",
    settingsDownstreamAudioStereo: "Estéreo",
    settingsDownstreamAudioSurround: "Envolvente",
    settingsAccessibilityHeading: "Accesibilidad",
    settingsReduceMotion: "Reducir movimiento",
    settingsReduceMotionLead: "Minimiza las animaciones no esenciales en toda la aplicación.",
    settingsRecommendHeading: "Recomendaciones",
    settingsRecommendOptIn: "Recomendaciones personalizadas",
    settingsRecommendOptInLead:
      "Permite que la búsqueda «Sugerencias para ti» use lo que este perfil ha visto.",
    settingsHouseholdHeading: "Compartir en el hogar",
    settingsShareWatchActivity: "Compartir lo que veo con mi hogar",
    settingsShareWatchActivityLead:
      "Permite que otros perfiles de este servidor vean los títulos que ves, marcas como favoritos o valoras. Las bibliotecas restringidas nunca se comparten.",
    settingsCreditsHeading: "Créditos",
    settingsCreditsLead: "Los metadatos de este servidor provienen de estas fuentes.",
    settingsManagedNote:
      "Algunos ajustes los define la persona que administra el servidor y no se muestran aquí.",
    settingsSaveFailed: "No se pudo guardar esta preferencia.",
    settingsUnavailable: "Las preferencias no están disponibles ahora mismo.",
    searchModeLabel: "Buscar por",
    searchModeKeyword: "Palabras coincidentes",
    searchModeSemantic: "Significado similar",
    searchModeRecommend: "Sugerencias para ti",
    searchModeFellBackToKeyword:
      "La búsqueda por significado no está disponible en este momento, así que estos resultados coinciden con tus palabras.",
    searchRestrictedNotice: "Es posible que tus ajustes de acceso oculten algunos resultados.",
  },
  pt: {
    settingsTitle: "Configurações do perfil",
    settingsLead:
      "Preferências deste perfil neste dispositivo. As configurações de todo o servidor ficam no Console.",
    settingsPlaybackHeading: "Reprodução",
    settingsAutoSkipHeading: "Pular automaticamente",
    settingsAutoSkipLead:
      "Pular esses trechos automaticamente em vez de mostrar um botão de pular.",
    settingsAutoSkipIntro: "Pular aberturas",
    settingsAutoSkipRecap: "Pular recapitulações",
    settingsAutoSkipCredits: "Pular créditos",
    settingsAutoSkipAd: "Pular anúncios",
    settingsPlaybackSpeedLabel: "Velocidade de reprodução padrão",
    settingsTrimSilence: "Remover pausas longas",
    settingsTrimSilenceLead:
      "Pula longos intervalos de silêncio quando o servidor os encontrou no arquivo.",
    profileSettingsGaplessPlayback: "Reprodução contínua",
    profileSettingsGaplessPlaybackHint:
      "Faz o pré-carregamento da próxima faixa para transições contínuas entre músicas.",
    settingsPrePlay: "Reproduzir aberturas e prévias primeiro",
    settingsPrePlayLead:
      "Reproduz os clipes de abertura do servidor e depois as prévias oferecidas por uma extensão, antes de um título começar.",
    settingsPrePlayExtrasLabel: "Prévias antes de um título",
    settingsSkipIntervalLabel: "Botões de pular",
    settingsSkipBackLabel: "Pular para trás",
    settingsSkipForwardLabel: "Pular para frente",
    settingsSkipMediaDefault: "Conforme o conteúdo",
    settingsSmartRewind: "Retrocesso inteligente para conteúdo falado",
    settingsStillWatchingLabel: "Perguntar se alguém ainda está assistindo",
    settingsStillWatchingLead:
      "Depois desta quantidade de itens seguidos que começam sozinhos, pausar e perguntar antes do próximo.",
    settingsStillWatchingNever: "Nunca",
    settingsStillWatchingAfter: "{count, plural, one {Após # item} other {Após # itens}}",
    settingsDownstreamAudioLabel: "Saída de áudio",
    settingsDownstreamAudioLead:
      "Escolha estéreo para os alto-falantes da TV, ou surround se seu navegador enviar o áudio para um receiver.",
    settingsDownstreamAudioStereo: "Estéreo",
    settingsDownstreamAudioSurround: "Surround",
    settingsAccessibilityHeading: "Acessibilidade",
    settingsReduceMotion: "Reduzir movimento",
    settingsReduceMotionLead: "Minimiza as animações não essenciais em todo o app.",
    settingsRecommendHeading: "Recomendações",
    settingsRecommendOptIn: "Recomendações personalizadas",
    settingsRecommendOptInLead:
      "Permite que a busca “Sugestões para você” use o que este perfil assistiu.",
    settingsHouseholdHeading: "Compartilhamento doméstico",
    settingsShareWatchActivity: "Compartilhar o que assisto com minha casa",
    settingsShareWatchActivityLead:
      "Permite que outros perfis neste servidor vejam os títulos que você assiste, favorita ou avalia. Bibliotecas restritas nunca são compartilhadas.",
    settingsCreditsHeading: "Créditos",
    settingsCreditsLead: "Os metadados deste servidor vêm destas fontes.",
    settingsManagedNote:
      "Algumas configurações são definidas pela pessoa que administra o servidor e não aparecem aqui.",
    settingsSaveFailed: "Não foi possível salvar esta preferência.",
    settingsUnavailable: "As preferências não estão disponíveis agora.",
    searchModeLabel: "Buscar por",
    searchModeKeyword: "Palavras correspondentes",
    searchModeSemantic: "Significado parecido",
    searchModeRecommend: "Sugestões para você",
    searchModeFellBackToKeyword:
      "A busca por significado não está disponível no momento, então estes resultados correspondem às suas palavras.",
    searchRestrictedNotice:
      "Alguns resultados podem estar ocultos pelas suas configurações de acesso.",
  },
} as const;
