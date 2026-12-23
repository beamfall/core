// CORE-4040 — Console job queue: a job waiting on the background CPU budget,
// with why, since when and its place in line. The scan summary detail lives here
// too: the ops catalog is at its size limit.
export const consoleOperationsJobWaitStrings = {
  en: {
    jobStatusWaiting: "Waiting",
    jobWaitReasonTranscode: "Waiting while playback transcodes",
    jobWaitReasonScan: "Waiting for a library scan to finish",
    jobWaitReasonBudget: "Waiting for a background CPU slot",
    jobWaitReasonTurn: "Waiting for its turn after other jobs",
    jobWaitingStarted: "began waiting {when}",
    jobWaitingPosition: "number {position} in line",
    jobScanSummaryDetail: "+{added} / ~{changed} / -{missing} ({unchanged} unchanged)",
    jobScanSummaryExtra: "{modified} modified in place, {unmatched} unmatched, {dropped} dropped",
  },
  fr: {
    jobStatusWaiting: "En attente",
    jobWaitReasonTranscode: "En attente pendant le transcodage d’une lecture",
    jobWaitReasonScan: "En attente de la fin d’une analyse de bibliothèque",
    jobWaitReasonBudget: "En attente d’une place processeur en arrière-plan",
    jobWaitReasonTurn: "En attente de son tour après d’autres tâches",
    jobWaitingStarted: "attente commencée {when}",
    jobWaitingPosition: "rang {position} dans la file",
    jobScanSummaryDetail: "+{added} / ~{changed} / -{missing} ({unchanged} inchangés)",
    jobScanSummaryExtra:
      "{modified} modifiés sur place, {unmatched} non identifiés, {dropped} écartés",
  },
  de: {
    jobStatusWaiting: "Wartet",
    jobWaitReasonTranscode: "Wartet, während die Wiedergabe transkodiert",
    jobWaitReasonScan: "Wartet auf das Ende eines Bibliotheksscans",
    jobWaitReasonBudget: "Wartet auf einen freien Hintergrund-CPU-Platz",
    jobWaitReasonTurn: "Wartet nach anderen Aufträgen, bis es an der Reihe ist",
    jobWaitingStarted: "wartet seit {when}",
    jobWaitingPosition: "Platz {position} in der Warteschlange",
    jobScanSummaryDetail: "+{added} / ~{changed} / -{missing} ({unchanged} unverändert)",
    jobScanSummaryExtra:
      "{modified} direkt geändert, {unmatched} nicht zugeordnet, {dropped} ausgelassen",
  },
  es: {
    jobStatusWaiting: "En espera",
    jobWaitReasonTranscode: "En espera mientras la reproducción transcodifica",
    jobWaitReasonScan: "En espera de que termine un análisis de biblioteca",
    jobWaitReasonBudget: "En espera de un hueco de CPU en segundo plano",
    jobWaitReasonTurn: "En espera de su turno tras otras tareas",
    jobWaitingStarted: "empezó a esperar {when}",
    jobWaitingPosition: "puesto {position} en la cola",
    jobScanSummaryDetail: "+{added} / ~{changed} / -{missing} ({unchanged} sin cambios)",
    jobScanSummaryExtra:
      "{modified} modificados en el sitio, {unmatched} sin identificar, {dropped} descartados",
  },
  pt: {
    jobStatusWaiting: "Aguardando",
    jobWaitReasonTranscode: "Aguardando enquanto a reprodução transcodifica",
    jobWaitReasonScan: "Aguardando o fim de uma verificação da biblioteca",
    jobWaitReasonBudget: "Aguardando uma vaga de CPU em segundo plano",
    jobWaitReasonTurn: "Aguardando a sua vez depois de outras tarefas",
    jobWaitingStarted: "começou a aguardar {when}",
    jobWaitingPosition: "posição {position} na fila",
    jobScanSummaryDetail: "+{added} / ~{changed} / -{missing} ({unchanged} sem alterações)",
    jobScanSummaryExtra:
      "{modified} modificados no local, {unmatched} não identificados, {dropped} descartados",
  },
} as const;
