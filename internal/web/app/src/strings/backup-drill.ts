// Restore drill strings (CORE-0778 BKUP-15, ADR-0192 §5 L3 and §6), split from backup-ops.ts.
export const backupDrillStrings = {
  en: {
    backupOpsLastDrill: "Last restore drill",
    backupOpsDrillPass: "Pass",
    backupOpsDrillFail: "Fail",
    backupOpsDrillNever: "Never run",
    backupOpsDrillOverdue:
      "No restore drill has passed in the last 90 days. Run Verify my backup now.",
    backupOpsTrustedPoint: "Trusted recovery point",
    backupOpsTrustedNone: "None yet",
    backupOpsVerifyHeading: "Verify my backup now",
    backupOpsVerifyLead:
      "Restores the selected Backup Set into scratch space, opens it and checks that it reads back. Your live data is never touched.",
    backupOpsVerifyPickSet: "Select a Backup Set in the history to verify it.",
    backupOpsVerifyKeyLabel: "Backup key for the drill",
    backupOpsVerifyRun: "Verify my backup now",
    backupOpsVerifyRunning: "Verifying…",
    backupOpsVerifyPassed:
      "Restore verified: {databases} databases and {libraries} Libraries read back from {set}.",
    backupOpsVerifyFailedResult: "The restore drill for {set} failed ({reason}).",
    backupOpsDrillReasonTimeout: "timed out",
    backupOpsDrillReasonAssertions: "restored data failed verification",
    backupOpsDrillReasonUnknown: "unknown reason",
    backupOpsVerifyFailed: "The restore drill could not run.",
  },
  fr: {
    backupOpsLastDrill: "Dernier exercice de restauration",
    backupOpsDrillPass: "Réussi",
    backupOpsDrillFail: "Échoué",
    backupOpsDrillNever: "Jamais exécuté",
    backupOpsDrillOverdue:
      "Aucun exercice de restauration n’a réussi au cours des 90 derniers jours. Lancez Vérifier ma sauvegarde maintenant.",
    backupOpsTrustedPoint: "Point de récupération fiable",
    backupOpsTrustedNone: "Aucun pour l’instant",
    backupOpsVerifyHeading: "Vérifier ma sauvegarde maintenant",
    backupOpsVerifyLead:
      "Restaure le jeu de sauvegarde choisi dans un espace temporaire, l’ouvre et vérifie qu’il se relit. Vos données en service ne sont jamais modifiées.",
    backupOpsVerifyPickSet: "Choisissez un jeu de sauvegarde dans l’historique pour le vérifier.",
    backupOpsVerifyKeyLabel: "Clé de sauvegarde pour l’exercice",
    backupOpsVerifyRun: "Vérifier ma sauvegarde maintenant",
    backupOpsVerifyRunning: "Vérification…",
    backupOpsVerifyPassed:
      "Restauration vérifiée : {databases} bases de données et {libraries} bibliothèques relues depuis {set}.",
    backupOpsVerifyFailedResult: "L’exercice de restauration de {set} a échoué ({reason}).",
    backupOpsDrillReasonTimeout: "délai dépassé",
    backupOpsDrillReasonAssertions: "les données restaurées ont échoué à la vérification",
    backupOpsDrillReasonUnknown: "raison inconnue",
    backupOpsVerifyFailed: "L’exercice de restauration n’a pas pu s’exécuter.",
  },
  de: {
    backupOpsLastDrill: "Letzte Wiederherstellungsprobe",
    backupOpsDrillPass: "Bestanden",
    backupOpsDrillFail: "Fehlgeschlagen",
    backupOpsDrillNever: "Noch nie ausgeführt",
    backupOpsDrillOverdue:
      "In den letzten 90 Tagen wurde keine Wiederherstellungsprobe bestanden. Führen Sie Mein Backup jetzt prüfen aus.",
    backupOpsTrustedPoint: "Vertrauenswürdiger Wiederherstellungspunkt",
    backupOpsTrustedNone: "Noch keiner",
    backupOpsVerifyHeading: "Mein Backup jetzt prüfen",
    backupOpsVerifyLead:
      "Stellt den gewählten Backup-Satz in einem temporären Bereich wieder her, öffnet ihn und prüft, ob er sich lesen lässt. Ihre laufenden Daten werden nie verändert.",
    backupOpsVerifyPickSet: "Wählen Sie im Verlauf einen Backup-Satz zum Prüfen.",
    backupOpsVerifyKeyLabel: "Backup-Schlüssel für die Probe",
    backupOpsVerifyRun: "Mein Backup jetzt prüfen",
    backupOpsVerifyRunning: "Wird geprüft…",
    backupOpsVerifyPassed:
      "Wiederherstellung geprüft: {databases} Datenbanken und {libraries} Bibliotheken aus {set} gelesen.",
    backupOpsVerifyFailedResult:
      "Die Wiederherstellungsprobe für {set} ist fehlgeschlagen ({reason}).",
    backupOpsDrillReasonTimeout: "Zeitüberschreitung",
    backupOpsDrillReasonAssertions: "wiederhergestellte Daten haben die Prüfung nicht bestanden",
    backupOpsDrillReasonUnknown: "unbekannter Grund",
    backupOpsVerifyFailed: "Die Wiederherstellungsprobe konnte nicht ausgeführt werden.",
  },
  es: {
    backupOpsLastDrill: "Último simulacro de restauración",
    backupOpsDrillPass: "Correcto",
    backupOpsDrillFail: "Fallido",
    backupOpsDrillNever: "Nunca ejecutado",
    backupOpsDrillOverdue:
      "Ningún simulacro de restauración ha pasado en los últimos 90 días. Ejecuta Verificar mi copia ahora.",
    backupOpsTrustedPoint: "Punto de recuperación fiable",
    backupOpsTrustedNone: "Ninguno todavía",
    backupOpsVerifyHeading: "Verificar mi copia ahora",
    backupOpsVerifyLead:
      "Restaura el conjunto de copias elegido en un espacio temporal, lo abre y comprueba que se lee. Tus datos en uso nunca se modifican.",
    backupOpsVerifyPickSet: "Elige un conjunto de copias en el historial para verificarlo.",
    backupOpsVerifyKeyLabel: "Clave de copia para el simulacro",
    backupOpsVerifyRun: "Verificar mi copia ahora",
    backupOpsVerifyRunning: "Verificando…",
    backupOpsVerifyPassed:
      "Restauración verificada: {databases} bases de datos y {libraries} bibliotecas leídas de {set}.",
    backupOpsVerifyFailedResult: "El simulacro de restauración de {set} falló ({reason}).",
    backupOpsDrillReasonTimeout: "tiempo de espera agotado",
    backupOpsDrillReasonAssertions: "los datos restaurados no superaron la verificación",
    backupOpsDrillReasonUnknown: "motivo desconocido",
    backupOpsVerifyFailed: "No se pudo ejecutar el simulacro de restauración.",
  },
  pt: {
    backupOpsLastDrill: "Último teste de restauração",
    backupOpsDrillPass: "Aprovado",
    backupOpsDrillFail: "Falhou",
    backupOpsDrillNever: "Nunca executado",
    backupOpsDrillOverdue:
      "Nenhum teste de restauração foi aprovado nos últimos 90 dias. Execute Verificar meu backup agora.",
    backupOpsTrustedPoint: "Ponto de recuperação confiável",
    backupOpsTrustedNone: "Nenhum ainda",
    backupOpsVerifyHeading: "Verificar meu backup agora",
    backupOpsVerifyLead:
      "Restaura o conjunto de backup escolhido em um espaço temporário, abre-o e confere se ele é lido. Seus dados em uso nunca são alterados.",
    backupOpsVerifyPickSet: "Escolha um conjunto de backup no histórico para verificá-lo.",
    backupOpsVerifyKeyLabel: "Chave de backup para o teste",
    backupOpsVerifyRun: "Verificar meu backup agora",
    backupOpsVerifyRunning: "Verificando…",
    backupOpsVerifyPassed:
      "Restauração verificada: {databases} bancos de dados e {libraries} bibliotecas lidos de {set}.",
    backupOpsVerifyFailedResult: "O teste de restauração de {set} falhou ({reason}).",
    backupOpsDrillReasonTimeout: "tempo esgotado",
    backupOpsDrillReasonAssertions: "os dados restaurados falharam na verificação",
    backupOpsDrillReasonUnknown: "motivo desconhecido",
    backupOpsVerifyFailed: "Não foi possível executar o teste de restauração.",
  },
};
