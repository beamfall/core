// CORE-1134 — a Library's scan timer in Console → Libraries: the per-Library
// scan Schedule (ADR-0032) turned on or off, and how often it runs.
export const libraryScanTimerStrings = {
  en: {
    scanTimerLabel: "Scan on a timer",
    scanTimerHelp:
      "Rescans this library's folders on a timer. Keep it on for network shares that do not report new files.",
    scanTimerInterval: "How often",
    scanTimerEvery: "{count, plural, one {Every hour} other {Every # hours}}",
    scanTimerCustom: "Custom schedule",
    scanTimerNotSaved: "The scan timer was not saved. Try again.",
    autoScanTimer: "{count, plural, one {Rescans every hour} other {Rescans every # hours}}",
    autoScanTimerCustom: "Rescans on a schedule",
  },
  fr: {
    scanTimerLabel: "Analyse programmée",
    scanTimerHelp:
      "Réanalyse les dossiers de cette bibliothèque à intervalle régulier. Laissez-la activée pour les partages réseau qui ne signalent pas les nouveaux fichiers.",
    scanTimerInterval: "Fréquence",
    scanTimerEvery: "{count, plural, one {Toutes les heures} other {Toutes les # heures}}",
    scanTimerCustom: "Planification personnalisée",
    scanTimerNotSaved: "L'analyse programmée n'a pas été enregistrée. Réessayez.",
    autoScanTimer:
      "{count, plural, one {Réanalyse toutes les heures} other {Réanalyse toutes les # heures}}",
    autoScanTimerCustom: "Réanalyse selon une planification",
  },
  de: {
    scanTimerLabel: "Zeitgesteuert scannen",
    scanTimerHelp:
      "Scannt die Ordner dieser Bibliothek regelmäßig neu. Für Netzwerkfreigaben, die neue Dateien nicht melden, eingeschaltet lassen.",
    scanTimerInterval: "Wie oft",
    scanTimerEvery: "{count, plural, one {Jede Stunde} other {Alle # Stunden}}",
    scanTimerCustom: "Eigener Zeitplan",
    scanTimerNotSaved: "Der Scan-Zeitplan wurde nicht gespeichert. Versuche es erneut.",
    autoScanTimer:
      "{count, plural, one {Scannt jede Stunde neu} other {Scannt alle # Stunden neu}}",
    autoScanTimerCustom: "Scannt nach Zeitplan neu",
  },
  es: {
    scanTimerLabel: "Analizar periódicamente",
    scanTimerHelp:
      "Vuelve a analizar las carpetas de esta biblioteca cada cierto tiempo. Déjalo activado para recursos de red que no avisan de archivos nuevos.",
    scanTimerInterval: "Con qué frecuencia",
    scanTimerEvery: "{count, plural, one {Cada hora} other {Cada # horas}}",
    scanTimerCustom: "Programación personalizada",
    scanTimerNotSaved: "No se guardó el análisis periódico. Inténtalo de nuevo.",
    autoScanTimer:
      "{count, plural, one {Vuelve a analizar cada hora} other {Vuelve a analizar cada # horas}}",
    autoScanTimerCustom: "Vuelve a analizar según una programación",
  },
  pt: {
    scanTimerLabel: "Verificar periodicamente",
    scanTimerHelp:
      "Verifica as pastas desta biblioteca de tempos em tempos. Mantenha ativado para compartilhamentos de rede que não avisam sobre arquivos novos.",
    scanTimerInterval: "Com que frequência",
    scanTimerEvery: "{count, plural, one {A cada hora} other {A cada # horas}}",
    scanTimerCustom: "Agendamento personalizado",
    scanTimerNotSaved: "A verificação periódica não foi salva. Tente novamente.",
    autoScanTimer: "{count, plural, one {Verifica a cada hora} other {Verifica a cada # horas}}",
    autoScanTimerCustom: "Verifica conforme um agendamento",
  },
} as const;
