import { settingsHelp3Strings } from "./settings-help-3";
// Continues settings-help.ts (CORE-2445), split to keep each string file under 20 KB.
export const settingsHelp2Strings = {
  en: {
    ...settingsHelp3Strings.en,
    updateVersionUnknown: "Unknown",
    // Libraries
    previewClipsTip:
      "Makes short preview clips that play when you hover over or focus an item. Uses disk space and background time after each scan.",
    skipDetectionLabel: "Detect intros and credits",
    skipDetectionTip:
      "Finds intros and end credits so players can offer Skip buttons. Runs in the background after a scan.",
    sonicAnalysisLabel: "Analyze music for similar tracks",
    sonicAnalysisTip:
      "Analyzes this Library's music on this server so Beamfall can suggest similar tracks. Runs in the background and uses CPU after a scan.",
    sonicAnalysisUnavailable: "Not available on this server: no analyzer is installed.",
    stripPhotoMetadata: "Strip photo metadata",
    stripPhotoMetadataHelp:
      "Removes location, camera and other details from photos when they are viewed or downloaded. Files on disk are not changed.",
    // Optional features
    optionalFeaturesLead:
      "Extra tools you can switch on or off for the whole server. Features marked as detected are found automatically and cannot be switched.",
    capabilityConversion: "File conversion",
    capabilityConversionTip:
      "Turning this off blocks retries of conversion jobs. While this is off, Manage hides Convert during an Admin Session.",
    capabilityRename: "Rename files",
    capabilityRenameTip:
      "Turning this off blocks single and batch renames. While this is off, Manage hides Rename during an Admin Session.",
    capabilityShareMount: "Network shares",
    capabilityShareMountTip:
      "Whether this server can mount network shares (SMB or NFS) for libraries. It is detected from the operating system automatically, so there is nothing to switch.",
  },
  fr: {
    ...settingsHelp3Strings.fr,
    updateVersionUnknown: "Inconnue",
    previewClipsTip:
      "Crée de courts extraits qui se lisent quand vous survolez ou sélectionnez un élément. Utilise de l’espace disque et du temps de fond après chaque analyse.",
    skipDetectionLabel: "Détecter les génériques",
    skipDetectionTip:
      "Repère les génériques de début et de fin pour que les lecteurs proposent un bouton Passer. S’exécute en arrière-plan après une analyse.",
    sonicAnalysisLabel: "Analyser la musique pour les titres similaires",
    sonicAnalysisTip:
      "Analyse la musique de cette bibliothèque sur ce serveur pour suggérer des titres similaires. S’exécute en arrière-plan et utilise le processeur après une analyse.",
    sonicAnalysisUnavailable: "Indisponible sur ce serveur : aucun analyseur n’est installé.",
    stripPhotoMetadata: "Supprimer les métadonnées des photos",
    stripPhotoMetadataHelp:
      "Retire la position, l’appareil et d’autres détails des photos lorsqu’elles sont affichées ou téléchargées. Les fichiers sur le disque ne sont pas modifiés.",
    optionalFeaturesLead:
      "Des outils supplémentaires à activer ou désactiver pour tout le serveur. Les fonctions marquées comme détectées sont trouvées automatiquement et ne peuvent pas être modifiées.",
    capabilityConversion: "Conversion de fichiers",
    capabilityConversionTip:
      "Désactiver cette option empêche de relancer les tâches de conversion. Lorsque cette option est désactivée, Gérer masque Convertir pendant une session administrateur.",
    capabilityRename: "Renommer les fichiers",
    capabilityRenameTip:
      "Désactiver cette option bloque le renommage individuel et par lot. Lorsque cette option est désactivée, Gérer masque Renommer pendant une session administrateur.",
    capabilityShareMount: "Partages réseau",
    capabilityShareMountTip:
      "Indique si ce serveur peut monter des partages réseau (SMB ou NFS) pour les bibliothèques. C’est détecté automatiquement depuis le système, il n’y a donc rien à modifier.",
  },
  de: {
    ...settingsHelp3Strings.de,
    updateVersionUnknown: "Unbekannt",
    previewClipsTip:
      "Erstellt kurze Vorschauclips, die abspielen, wenn Sie über einen Eintrag fahren oder ihn fokussieren. Kostet nach jedem Scan Speicherplatz und Hintergrundzeit.",
    skipDetectionLabel: "Intros und Abspann erkennen",
    skipDetectionTip:
      "Findet Intros und Abspann, damit Player eine Überspringen-Taste anbieten können. Läuft nach einem Scan im Hintergrund.",
    sonicAnalysisLabel: "Musik auf ähnliche Titel analysieren",
    sonicAnalysisTip:
      "Analysiert die Musik dieser Mediathek auf diesem Server, damit Beamfall ähnliche Titel vorschlagen kann. Läuft nach einem Scan im Hintergrund und braucht CPU.",
    sonicAnalysisUnavailable:
      "Auf diesem Server nicht verfügbar: Es ist kein Analysator installiert.",
    stripPhotoMetadata: "Foto-Metadaten entfernen",
    stripPhotoMetadataHelp:
      "Entfernt Standort, Kamera und weitere Angaben aus Fotos, wenn sie angezeigt oder heruntergeladen werden. Dateien auf dem Datenträger bleiben unverändert.",
    optionalFeaturesLead:
      "Zusätzliche Werkzeuge, die Sie für den ganzen Server ein- oder ausschalten können. Als erkannt markierte Funktionen werden automatisch gefunden und lassen sich nicht umschalten.",
    capabilityConversion: "Dateiumwandlung",
    capabilityConversionTip:
      "Das Ausschalten verhindert, dass Umwandlungsaufträge erneut gestartet werden. Solange die Option ausgeschaltet ist, blendet Verwalten den Eintrag Umwandeln in einer Admin-Sitzung aus.",
    capabilityRename: "Dateien umbenennen",
    capabilityRenameTip:
      "Das Ausschalten blockiert das einzelne und stapelweise Umbenennen. Solange die Option ausgeschaltet ist, blendet Verwalten den Eintrag Umbenennen in einer Admin-Sitzung aus.",
    capabilityShareMount: "Netzwerkfreigaben",
    capabilityShareMountTip:
      "Ob dieser Server Netzwerkfreigaben (SMB oder NFS) für Bibliotheken einbinden kann. Das wird automatisch am Betriebssystem erkannt, es gibt also nichts umzuschalten.",
  },
  es: {
    ...settingsHelp3Strings.es,
    updateVersionUnknown: "Desconocida",
    previewClipsTip:
      "Crea clips cortos de vista previa que se reproducen al pasar el ratón o enfocar un elemento. Usa espacio en disco y tiempo en segundo plano tras cada escaneo.",
    skipDetectionLabel: "Detectar intros y créditos",
    skipDetectionTip:
      "Encuentra las intros y los créditos finales para que los reproductores ofrezcan un botón Saltar. Se ejecuta en segundo plano tras un escaneo.",
    sonicAnalysisLabel: "Analizar la música para temas similares",
    sonicAnalysisTip:
      "Analiza la música de esta biblioteca en este servidor para que Beamfall sugiera temas similares. Se ejecuta en segundo plano y usa CPU tras un escaneo.",
    sonicAnalysisUnavailable: "No disponible en este servidor: no hay ningún analizador instalado.",
    stripPhotoMetadata: "Quitar metadatos de las fotos",
    stripPhotoMetadataHelp:
      "Quita la ubicación, la cámara y otros datos de las fotos al verlas o descargarlas. Los archivos del disco no se modifican.",
    optionalFeaturesLead:
      "Herramientas adicionales que puedes activar o desactivar para todo el servidor. Las funciones marcadas como detectadas se encuentran automáticamente y no se pueden cambiar.",
    capabilityConversion: "Conversión de archivos",
    capabilityConversionTip:
      "Al desactivar esta opción se impide reintentar las tareas de conversión. Mientras esta opción esté desactivada, Gestionar oculta Convertir durante una sesión de administrador.",
    capabilityRename: "Renombrar archivos",
    capabilityRenameTip:
      "Al desactivar esta opción se bloquea el cambio de nombre individual y por lotes. Mientras esta opción esté desactivada, Gestionar oculta Renombrar durante una sesión de administrador.",
    capabilityShareMount: "Recursos compartidos de red",
    capabilityShareMountTip:
      "Si este servidor puede montar recursos compartidos de red (SMB o NFS) para las bibliotecas. Se detecta automáticamente desde el sistema operativo, así que no hay nada que cambiar.",
  },
  pt: {
    ...settingsHelp3Strings.pt,
    updateVersionUnknown: "Desconhecida",
    previewClipsTip:
      "Cria clipes curtos de prévia que tocam ao passar o mouse ou focar um item. Usa espaço em disco e tempo em segundo plano após cada varredura.",
    skipDetectionLabel: "Detectar aberturas e créditos",
    skipDetectionTip:
      "Encontra aberturas e créditos finais para que os players ofereçam um botão Pular. Roda em segundo plano após uma varredura.",
    sonicAnalysisLabel: "Analisar a música para faixas semelhantes",
    sonicAnalysisTip:
      "Analisa a música desta biblioteca neste servidor para que o Beamfall sugira faixas semelhantes. Roda em segundo plano e usa CPU após uma varredura.",
    sonicAnalysisUnavailable: "Indisponível neste servidor: nenhum analisador está instalado.",
    stripPhotoMetadata: "Remover metadados das fotos",
    stripPhotoMetadataHelp:
      "Remove a localização, a câmera e outros detalhes das fotos quando são vistas ou baixadas. Os arquivos no disco não são alterados.",
    optionalFeaturesLead:
      "Ferramentas extras que você pode ativar ou desativar para todo o servidor. Recursos marcados como detectados são encontrados automaticamente e não podem ser alterados.",
    capabilityConversion: "Conversão de arquivos",
    capabilityConversionTip:
      "Desativar esta opção impede novas tentativas de tarefas de conversão. Enquanto a opção estiver desativada, Gerenciar oculta Converter durante uma sessão de administrador.",
    capabilityRename: "Renomear arquivos",
    capabilityRenameTip:
      "Desativar esta opção bloqueia a renomeação individual e em lote. Enquanto a opção estiver desativada, Gerenciar oculta Renomear durante uma sessão de administrador.",
    capabilityShareMount: "Compartilhamentos de rede",
    capabilityShareMountTip:
      "Se este servidor pode montar compartilhamentos de rede (SMB ou NFS) para bibliotecas. É detectado automaticamente pelo sistema operacional, então não há nada para alterar.",
  },
} as const;
