// Viewer recovery states (CORE-0060): the cause in plain words and what to do next.
export const recoveryStateStrings = {
  en: {
    couldNotReachServerDetail: "Check your connection and try again.",
    viewerOfflineTitle: "You're offline.",
    viewerOfflineDetail: "Beamfall will reconnect when your connection is back.",
    viewerTimeoutTitle: "The server is taking too long to respond.",
    viewerTimeoutDetail: "Check that the server is running, then try again.",
    viewerClientOutdatedTitle: "This page is out of date.",
    viewerClientOutdatedDetail: "Reload to get the version this server needs.",
    viewerServerNeedsAttentionTitle: "This server needs attention before Beamfall can connect.",
    viewerServerNeedsAttentionDetail: "Ask the person who runs the server to update or restart it.",
    setupProbeFailedTitle: "Could not check whether this server is set up.",
    continueToSignIn: "Continue to sign in",
  },
  fr: {
    couldNotReachServerDetail: "Vérifiez votre connexion, puis réessayez.",
    viewerOfflineTitle: "Vous êtes hors ligne.",
    viewerOfflineDetail: "Beamfall se reconnectera dès que votre connexion sera rétablie.",
    viewerTimeoutTitle: "Le serveur met trop de temps à répondre.",
    viewerTimeoutDetail: "Vérifiez que le serveur fonctionne, puis réessayez.",
    viewerClientOutdatedTitle: "Cette page n’est plus à jour.",
    viewerClientOutdatedDetail: "Rechargez-la pour obtenir la version requise par ce serveur.",
    viewerServerNeedsAttentionTitle:
      "Ce serveur nécessite une intervention avant que Beamfall puisse s’y connecter.",
    viewerServerNeedsAttentionDetail:
      "Demandez à la personne qui gère le serveur de le mettre à jour ou de le redémarrer.",
    setupProbeFailedTitle: "Impossible de vérifier si ce serveur est configuré.",
    continueToSignIn: "Continuer vers la connexion",
  },
  de: {
    couldNotReachServerDetail: "Prüfe deine Verbindung und versuche es erneut.",
    viewerOfflineTitle: "Du bist offline.",
    viewerOfflineDetail: "Beamfall verbindet sich wieder, sobald deine Verbindung zurück ist.",
    viewerTimeoutTitle: "Der Server braucht zu lange für eine Antwort.",
    viewerTimeoutDetail: "Prüfe, ob der Server läuft, und versuche es dann erneut.",
    viewerClientOutdatedTitle: "Diese Seite ist veraltet.",
    viewerClientOutdatedDetail:
      "Lade sie neu, um die Version zu erhalten, die dieser Server benötigt.",
    viewerServerNeedsAttentionTitle:
      "Dieser Server muss geprüft werden, bevor Beamfall sich verbinden kann.",
    viewerServerNeedsAttentionDetail:
      "Bitte die Person, die den Server betreibt, ihn zu aktualisieren oder neu zu starten.",
    setupProbeFailedTitle: "Es konnte nicht geprüft werden, ob dieser Server eingerichtet ist.",
    continueToSignIn: "Weiter zur Anmeldung",
  },
  es: {
    couldNotReachServerDetail: "Comprueba tu conexión e inténtalo de nuevo.",
    viewerOfflineTitle: "Estás sin conexión.",
    viewerOfflineDetail: "Beamfall se volverá a conectar cuando recuperes la conexión.",
    viewerTimeoutTitle: "El servidor tarda demasiado en responder.",
    viewerTimeoutDetail: "Comprueba que el servidor esté en marcha e inténtalo de nuevo.",
    viewerClientOutdatedTitle: "Esta página está desactualizada.",
    viewerClientOutdatedDetail: "Recárgala para obtener la versión que necesita este servidor.",
    viewerServerNeedsAttentionTitle:
      "Este servidor necesita atención antes de que Beamfall pueda conectarse.",
    viewerServerNeedsAttentionDetail:
      "Pide a la persona que administra el servidor que lo actualice o lo reinicie.",
    setupProbeFailedTitle: "No se pudo comprobar si este servidor está configurado.",
    continueToSignIn: "Continuar para iniciar sesión",
  },
  pt: {
    couldNotReachServerDetail: "Verifique sua conexão e tente novamente.",
    viewerOfflineTitle: "Você está offline.",
    viewerOfflineDetail: "O Beamfall vai se reconectar quando sua conexão voltar.",
    viewerTimeoutTitle: "O servidor está demorando demais para responder.",
    viewerTimeoutDetail: "Verifique se o servidor está em execução e tente novamente.",
    viewerClientOutdatedTitle: "Esta página está desatualizada.",
    viewerClientOutdatedDetail: "Recarregue para obter a versão de que este servidor precisa.",
    viewerServerNeedsAttentionTitle:
      "Este servidor precisa de atenção antes que o Beamfall possa se conectar.",
    viewerServerNeedsAttentionDetail:
      "Peça a quem administra o servidor para atualizá-lo ou reiniciá-lo.",
    setupProbeFailedTitle: "Não foi possível verificar se este servidor está configurado.",
    continueToSignIn: "Continuar para entrar",
  },
} as const;
