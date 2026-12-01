// Full-screen recovery states for a failed Viewer session read (CORE-0060).
// Split from shared-states.ts, which sits near the 20 KB per-file budget.
export const recoveryStateStrings = {
  en: {
    recoveryOfflineTitle: "You're offline.",
    recoveryOfflineLead: "Beamfall will reconnect as soon as your network is back.",
    recoveryUnreachableTitle: "Can't reach the server.",
    recoveryUnreachableLead:
      "Beamfall keeps trying. Check that the server is running, then try again.",
    recoveryOutdatedTitle: "This page is out of date.",
    recoveryOutdatedLead: "The server was updated. Reload to get the current version of Beamfall.",
  },
  fr: {
    recoveryOfflineTitle: "Vous êtes hors ligne.",
    recoveryOfflineLead: "Beamfall se reconnectera dès que votre réseau sera rétabli.",
    recoveryUnreachableTitle: "Impossible de joindre le serveur.",
    recoveryUnreachableLead:
      "Beamfall continue d'essayer. Vérifiez que le serveur fonctionne, puis réessayez.",
    recoveryOutdatedTitle: "Cette page n'est plus à jour.",
    recoveryOutdatedLead:
      "Le serveur a été mis à jour. Rechargez pour obtenir la version actuelle de Beamfall.",
  },
  de: {
    recoveryOfflineTitle: "Du bist offline.",
    recoveryOfflineLead: "Beamfall verbindet sich wieder, sobald dein Netzwerk zurück ist.",
    recoveryUnreachableTitle: "Der Server ist nicht erreichbar.",
    recoveryUnreachableLead:
      "Beamfall versucht es weiter. Prüfe, ob der Server läuft, und versuche es dann erneut.",
    recoveryOutdatedTitle: "Diese Seite ist veraltet.",
    recoveryOutdatedLead:
      "Der Server wurde aktualisiert. Lade neu, um die aktuelle Version von Beamfall zu erhalten.",
  },
  es: {
    recoveryOfflineTitle: "No tienes conexión.",
    recoveryOfflineLead: "Beamfall se volverá a conectar en cuanto vuelva tu red.",
    recoveryUnreachableTitle: "No se puede conectar con el servidor.",
    recoveryUnreachableLead:
      "Beamfall sigue intentándolo. Comprueba que el servidor esté en marcha y vuelve a intentarlo.",
    recoveryOutdatedTitle: "Esta página está desactualizada.",
    recoveryOutdatedLead:
      "El servidor se actualizó. Recarga para obtener la versión actual de Beamfall.",
  },
  pt: {
    recoveryOfflineTitle: "Você está offline.",
    recoveryOfflineLead: "O Beamfall vai se reconectar assim que sua rede voltar.",
    recoveryUnreachableTitle: "Não foi possível acessar o servidor.",
    recoveryUnreachableLead:
      "O Beamfall continua tentando. Verifique se o servidor está em execução e tente novamente.",
    recoveryOutdatedTitle: "Esta página está desatualizada.",
    recoveryOutdatedLead:
      "O servidor foi atualizado. Recarregue para obter a versão atual do Beamfall.",
  },
} as const;
