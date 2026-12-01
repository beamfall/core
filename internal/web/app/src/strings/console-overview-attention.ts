// Overview "Needs attention" and first-value step (CORE-2310, CORE-2309), plus
// the Layout & Navigation and Admin Session expiry strings (CORE-0059).
export const consoleOverviewAttentionStrings = {
  en: {
    consoleAttentionHealthCount: "{label}: {count, plural, one {# item} other {# items}}",
    consoleAttentionJobFailed: "{job} failed",
    consoleAttentionBackupKey: "The backup key is not saved yet",
    consoleOverviewJobsFailed: "{count, plural, one {# failed} other {# failed}}",
    setupChecklistScanRunning: "A scan is running. Items appear as it brings them in.",
    setupChecklistContentPending:
      "Items are ready to browse, but no recent scan has finished. Rescan to finish this step.",
    consoleOverviewStatus: "Status",
    // Layout & Navigation's unavailable state and the top-bar Admin Session
    // expiry (CORE-0059).
    navLayoutNavigation: "Layout & navigation",
    consoleLayoutLead: "What each profile’s Home and navigation show, and in what order.",
    consoleLayoutUnavailable:
      "This server can’t edit layouts and navigation yet. Every profile uses the default Home and navigation; you can still choose which libraries each profile sees.",
    consoleLayoutOpenAccess: "Open profile access",
    adminSessionMinutesLeft: "Admin session: {minutes, plural, one {# min} other {# min}} left",
    adminSessionSecondsLeft: "Admin session: {seconds} s left",
    adminSessionEndsAt: "Admin session ends at {time}",
  },
  fr: {
    consoleAttentionHealthCount: "{label} : {count, plural, one {# élément} other {# éléments}}",
    consoleAttentionJobFailed: "Échec : {job}",
    consoleAttentionBackupKey: "La clé de sauvegarde n’est pas encore enregistrée",
    consoleOverviewJobsFailed: "{count, plural, one {# en échec} other {# en échec}}",
    setupChecklistScanRunning:
      "Une analyse est en cours. Les éléments apparaissent au fur et à mesure.",
    setupChecklistContentPending:
      "Des éléments sont consultables, mais aucune analyse récente n’a abouti. Relancez une analyse pour finir cette étape.",
    consoleOverviewStatus: "État",
    navLayoutNavigation: "Disposition et navigation",
    consoleLayoutLead:
      "Ce que l’accueil et la navigation de chaque profil affichent, et dans quel ordre.",
    consoleLayoutUnavailable:
      "Ce serveur ne permet pas encore de modifier la disposition et la navigation. Chaque profil utilise l’accueil et la navigation par défaut ; vous pouvez toujours choisir les bibliothèques visibles par chaque profil.",
    consoleLayoutOpenAccess: "Ouvrir l’accès des profils",
    adminSessionMinutesLeft:
      "Session admin : {minutes, plural, one {# min} other {# min}} restantes",
    adminSessionSecondsLeft: "Session admin : {seconds} s restantes",
    adminSessionEndsAt: "La session admin se termine à {time}",
  },
  de: {
    consoleAttentionHealthCount: "{label}: {count, plural, one {# Eintrag} other {# Einträge}}",
    consoleAttentionJobFailed: "{job} fehlgeschlagen",
    consoleAttentionBackupKey: "Der Sicherungsschlüssel ist noch nicht gesichert",
    consoleOverviewJobsFailed: "{count, plural, one {# fehlgeschlagen} other {# fehlgeschlagen}}",
    setupChecklistScanRunning: "Ein Scan läuft. Einträge erscheinen, sobald er sie aufnimmt.",
    setupChecklistContentPending:
      "Einträge sind schon abrufbar, aber kein aktueller Scan wurde abgeschlossen. Scanne erneut, um diesen Schritt abzuschließen.",
    consoleOverviewStatus: "Status",
    navLayoutNavigation: "Layout und Navigation",
    consoleLayoutLead:
      "Was Startseite und Navigation jedes Profils zeigen und in welcher Reihenfolge.",
    consoleLayoutUnavailable:
      "Dieser Server kann Layout und Navigation noch nicht bearbeiten. Jedes Profil nutzt die Standard-Startseite und -Navigation; welche Mediatheken ein Profil sieht, kannst du weiterhin festlegen.",
    consoleLayoutOpenAccess: "Profilzugriff öffnen",
    adminSessionMinutesLeft: "Admin-Sitzung: noch {minutes, plural, one {# Min.} other {# Min.}}",
    adminSessionSecondsLeft: "Admin-Sitzung: noch {seconds} s",
    adminSessionEndsAt: "Admin-Sitzung endet um {time}",
  },
  es: {
    consoleAttentionHealthCount: "{label}: {count, plural, one {# elemento} other {# elementos}}",
    consoleAttentionJobFailed: "Error: {job}",
    consoleAttentionBackupKey: "La clave de copia de seguridad aún no está guardada",
    consoleOverviewJobsFailed: "{count, plural, one {# con error} other {# con error}}",
    setupChecklistScanRunning:
      "Hay un análisis en curso. Los elementos aparecen a medida que los incorpora.",
    setupChecklistContentPending:
      "Ya hay elementos para explorar, pero ningún análisis reciente ha terminado. Vuelve a analizar para completar este paso.",
    consoleOverviewStatus: "Estado",
    navLayoutNavigation: "Diseño y navegación",
    consoleLayoutLead: "Lo que muestran el inicio y la navegación de cada perfil, y en qué orden.",
    consoleLayoutUnavailable:
      "Este servidor aún no permite editar el diseño y la navegación. Todos los perfiles usan el inicio y la navegación predeterminados; aún puedes elegir qué bibliotecas ve cada perfil.",
    consoleLayoutOpenAccess: "Abrir acceso de perfiles",
    adminSessionMinutesLeft: "Sesión de admin: quedan {minutes, plural, one {# min} other {# min}}",
    adminSessionSecondsLeft: "Sesión de admin: quedan {seconds} s",
    adminSessionEndsAt: "La sesión de admin termina a las {time}",
  },
  pt: {
    consoleAttentionHealthCount: "{label}: {count, plural, one {# item} other {# itens}}",
    consoleAttentionJobFailed: "Falha: {job}",
    consoleAttentionBackupKey: "A chave de backup ainda não foi guardada",
    consoleOverviewJobsFailed: "{count, plural, one {# com falha} other {# com falha}}",
    setupChecklistScanRunning:
      "Há uma análise em curso. Os itens aparecem à medida que são adicionados.",
    setupChecklistContentPending:
      "Já há itens para explorar, mas nenhuma análise recente terminou. Volte a analisar para concluir este passo.",
    consoleOverviewStatus: "Estado",
    navLayoutNavigation: "Layout e navegação",
    consoleLayoutLead: "O que o início e a navegação de cada perfil mostram, e por que ordem.",
    consoleLayoutUnavailable:
      "Este servidor ainda não permite editar o layout e a navegação. Todos os perfis usam o início e a navegação predefinidos; continua a poder escolher que bibliotecas cada perfil vê.",
    consoleLayoutOpenAccess: "Abrir acesso dos perfis",
    adminSessionMinutesLeft: "Sessão de admin: faltam {minutes, plural, one {# min} other {# min}}",
    adminSessionSecondsLeft: "Sessão de admin: faltam {seconds} s",
    adminSessionEndsAt: "A sessão de admin termina às {time}",
  },
} as const;
