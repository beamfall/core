// Viewer session-gate strings: the access-ended screen for managed Profiles (CORE-3797) and the
// bootstrap recovery states (CORE-0060), split from viewer-account.ts
// to keep each source under the 20 KB budget.
export const viewerAccessEndedStrings = {
  en: {
    accessEndedTitle: "Your viewing time has ended",
    accessEndedLead: "Ask an adult in your household for more time.",
    accessEndedRequest: "Request more time",
    accessEndedPending: "Request sent. Waiting for an answer.",
    accessEndedDenied: "Your request was declined.",
    accessEndedExpired: "No one answered in time. You can ask again.",
    accessEndedError: "Could not send the request. Try again.",
    accessEndedCheck: "Check again",
    // CORE-0060 bootstrap recovery states.
    viewerLoadingProfile: "Loading your profile…",
    viewerSessionTimedOut: "Beamfall is taking too long to load your profile.",
    viewerSetupProbeTimedOut: "Beamfall could not check this server's setup in time.",
    viewerClientOutdated: "This page is out of date. Reload to get the latest Beamfall.",
    viewerServerIncompatible:
      "This server cannot talk to this version of Beamfall. Ask the server's owner to update it.",
  },
  fr: {
    accessEndedTitle: "Votre temps de visionnage est terminé",
    accessEndedLead: "Demandez plus de temps à un adulte de votre foyer.",
    accessEndedRequest: "Demander plus de temps",
    accessEndedPending: "Demande envoyée. En attente d’une réponse.",
    accessEndedDenied: "Votre demande a été refusée.",
    accessEndedExpired: "Personne n’a répondu à temps. Vous pouvez redemander.",
    accessEndedError: "Impossible d’envoyer la demande. Réessayez.",
    accessEndedCheck: "Vérifier à nouveau",
    // CORE-0060 bootstrap recovery states.
    viewerLoadingProfile: "Chargement de votre profil…",
    viewerSessionTimedOut: "Beamfall met trop de temps à charger votre profil.",
    viewerSetupProbeTimedOut:
      "Beamfall n'a pas pu vérifier la configuration de ce serveur à temps.",
    viewerClientOutdated:
      "Cette page n'est plus à jour. Rechargez-la pour obtenir la dernière version de Beamfall.",
    viewerServerIncompatible:
      "Ce serveur ne peut pas communiquer avec cette version de Beamfall. Demandez à son propriétaire de le mettre à jour.",
  },
  de: {
    accessEndedTitle: "Deine Sehzeit ist abgelaufen",
    accessEndedLead: "Bitte einen Erwachsenen in deinem Haushalt um mehr Zeit.",
    accessEndedRequest: "Mehr Zeit anfragen",
    accessEndedPending: "Anfrage gesendet. Warte auf eine Antwort.",
    accessEndedDenied: "Deine Anfrage wurde abgelehnt.",
    accessEndedExpired: "Niemand hat rechtzeitig geantwortet. Du kannst erneut fragen.",
    accessEndedError: "Die Anfrage konnte nicht gesendet werden. Versuche es erneut.",
    accessEndedCheck: "Erneut prüfen",
    // CORE-0060 bootstrap recovery states.
    viewerLoadingProfile: "Dein Profil wird geladen…",
    viewerSessionTimedOut: "Beamfall braucht zu lange, um dein Profil zu laden.",
    viewerSetupProbeTimedOut:
      "Beamfall konnte die Einrichtung dieses Servers nicht rechtzeitig prüfen.",
    viewerClientOutdated:
      "Diese Seite ist veraltet. Lade sie neu, um die aktuelle Beamfall-Version zu erhalten.",
    viewerServerIncompatible:
      "Dieser Server kann nicht mit dieser Beamfall-Version kommunizieren. Bitte den Serverbesitzer, ihn zu aktualisieren.",
  },
  es: {
    accessEndedTitle: "Tu tiempo de visualización ha terminado",
    accessEndedLead: "Pide más tiempo a un adulto de tu hogar.",
    accessEndedRequest: "Pedir más tiempo",
    accessEndedPending: "Solicitud enviada. Esperando una respuesta.",
    accessEndedDenied: "Tu solicitud fue rechazada.",
    accessEndedExpired: "Nadie respondió a tiempo. Puedes volver a pedirlo.",
    accessEndedError: "No se pudo enviar la solicitud. Inténtalo de nuevo.",
    accessEndedCheck: "Comprobar de nuevo",
    // CORE-0060 bootstrap recovery states.
    viewerLoadingProfile: "Cargando tu perfil…",
    viewerSessionTimedOut: "Beamfall está tardando demasiado en cargar tu perfil.",
    viewerSetupProbeTimedOut:
      "Beamfall no pudo comprobar la configuración de este servidor a tiempo.",
    viewerClientOutdated:
      "Esta página está desactualizada. Vuelve a cargarla para obtener la última versión de Beamfall.",
    viewerServerIncompatible:
      "Este servidor no puede comunicarse con esta versión de Beamfall. Pide a su propietario que lo actualice.",
  },
  pt: {
    accessEndedTitle: "Seu tempo de exibição terminou",
    accessEndedLead: "Peça mais tempo a um adulto da sua casa.",
    accessEndedRequest: "Pedir mais tempo",
    accessEndedPending: "Pedido enviado. Aguardando uma resposta.",
    accessEndedDenied: "Seu pedido foi recusado.",
    accessEndedExpired: "Ninguém respondeu a tempo. Você pode pedir de novo.",
    accessEndedError: "Não foi possível enviar o pedido. Tente novamente.",
    accessEndedCheck: "Verificar de novo",
    // CORE-0060 bootstrap recovery states.
    viewerLoadingProfile: "Carregando seu perfil…",
    viewerSessionTimedOut: "O Beamfall está demorando demais para carregar seu perfil.",
    viewerSetupProbeTimedOut:
      "O Beamfall não conseguiu verificar a configuração deste servidor a tempo.",
    viewerClientOutdated:
      "Esta página está desatualizada. Recarregue para obter a versão mais recente do Beamfall.",
    viewerServerIncompatible:
      "Este servidor não consegue se comunicar com esta versão do Beamfall. Peça ao proprietário para atualizá-lo.",
  },
} as const;
