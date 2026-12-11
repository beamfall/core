export const backupOpsGateStrings = {
  en: {
    updateBackupGateHeading: "Backup before update",
    updateBackupGateStepBoundary: "Migration boundary not verified",
    updateBackupGateStepStateDone: "Done",
    updateBackupGateStepStatePending: "Pending",
    updateBackupGateStepStateBlocked: "Blocked",
    updateBackupGateStepStateUnknown: "Unknown",
    updateBackupGateStepBackup: "Create encrypted Backup Set",
    updateBackupGateStepVerify: "Verify manifest and backup key",
    updateBackupGateStepInstall: "Install update",
    updateBackupGateSoft: "Gate policy: warn, then permit (soft).",
    updateBackupGateHard: "Gate policy: require a backup and integrity pass (hard block).",
    updateBackupGateBlocked:
      "Don't install this update until a valid Backup Set exists and passes its integrity check. Beamfall can't stop an install made outside it.",
    updateBackupGateWarn:
      "No verified Backup Set is on record. Take and verify a backup before installing.",
    updateBackupGateClear: "A verified Backup Set from {time} is on record.",
    updateBackupGateUnavailable:
      "Backup health could not be loaded. Retry before installing an update.",
    // History "Key" column: the wrap key each set was sealed to (BKUP-14).
    backupColKey: "Key",
    backupKeyCurrent: "Key {fingerprint}",
    backupKeyArchived: "Archived key {fingerprint}",
    backupKeyNone: "Not encrypted",
  },
  fr: {
    updateBackupGateHeading: "Sauvegarde avant la mise à jour",
    updateBackupGateStepBoundary: "Limite de migration non vérifiée",
    updateBackupGateStepStateDone: "Terminé",
    updateBackupGateStepStatePending: "En attente",
    updateBackupGateStepStateBlocked: "Bloqué",
    updateBackupGateStepStateUnknown: "Inconnu",
    updateBackupGateStepBackup: "Créer un jeu de sauvegarde chiffré",
    updateBackupGateStepVerify: "Vérifier le manifeste et la clé de sauvegarde",
    updateBackupGateStepInstall: "Installer la mise à jour",
    updateBackupGateSoft: "Politique : avertir, puis autoriser (souple).",
    updateBackupGateHard:
      "Politique : exiger une sauvegarde et une vérification d’intégrité réussie (blocage strict).",
    updateBackupGateBlocked:
      "N’installez pas cette mise à jour avant qu’un jeu de sauvegarde valide existe et réussisse sa vérification d’intégrité. Beamfall ne peut pas empêcher une installation faite en dehors de lui.",
    updateBackupGateWarn:
      "Aucun jeu de sauvegarde vérifié n’est enregistré. Faites et vérifiez une sauvegarde avant d’installer.",
    updateBackupGateClear: "Un jeu de sauvegarde vérifié du {time} est enregistré.",
    updateBackupGateUnavailable:
      "L’état des sauvegardes n’a pas pu être chargé. Réessayez avant d’installer une mise à jour.",
    backupColKey: "Clé",
    backupKeyCurrent: "Clé {fingerprint}",
    backupKeyArchived: "Clé archivée {fingerprint}",
    backupKeyNone: "Non chiffré",
  },
  de: {
    updateBackupGateHeading: "Backup vor dem Update",
    updateBackupGateStepBoundary: "Migrationsgrenze nicht geprüft",
    updateBackupGateStepStateDone: "Erledigt",
    updateBackupGateStepStatePending: "Ausstehend",
    updateBackupGateStepStateBlocked: "Blockiert",
    updateBackupGateStepStateUnknown: "Unbekannt",
    updateBackupGateStepBackup: "Verschlüsselten Backup-Satz erstellen",
    updateBackupGateStepVerify: "Manifest und Backup-Schlüssel prüfen",
    updateBackupGateStepInstall: "Update installieren",
    updateBackupGateSoft: "Richtlinie: warnen, dann erlauben (weich).",
    updateBackupGateHard:
      "Richtlinie: Backup und bestandene Integritätsprüfung verlangen (harte Sperre).",
    updateBackupGateBlocked:
      "Installieren Sie dieses Update erst, wenn ein gültiger Backup-Satz existiert und seine Integritätsprüfung besteht. Beamfall kann eine Installation außerhalb von Beamfall nicht verhindern.",
    updateBackupGateWarn:
      "Es ist kein geprüfter Backup-Satz verzeichnet. Erstellen und prüfen Sie vor der Installation ein Backup.",
    updateBackupGateClear: "Ein geprüfter Backup-Satz vom {time} ist verzeichnet.",
    updateBackupGateUnavailable:
      "Der Backup-Zustand konnte nicht geladen werden. Versuchen Sie es erneut, bevor Sie ein Update installieren.",
    backupColKey: "Schlüssel",
    backupKeyCurrent: "Schlüssel {fingerprint}",
    backupKeyArchived: "Archivierter Schlüssel {fingerprint}",
    backupKeyNone: "Nicht verschlüsselt",
  },
  es: {
    updateBackupGateHeading: "Copia antes de actualizar",
    updateBackupGateStepBoundary: "Límite de migración sin verificar",
    updateBackupGateStepStateDone: "Hecho",
    updateBackupGateStepStatePending: "Pendiente",
    updateBackupGateStepStateBlocked: "Bloqueado",
    updateBackupGateStepStateUnknown: "Desconocido",
    updateBackupGateStepBackup: "Crear un conjunto de copias cifrado",
    updateBackupGateStepVerify: "Verificar el manifiesto y la clave de copia",
    updateBackupGateStepInstall: "Instalar la actualización",
    updateBackupGateSoft: "Política: avisar y luego permitir (suave).",
    updateBackupGateHard:
      "Política: exigir una copia y una comprobación de integridad superada (bloqueo estricto).",
    updateBackupGateBlocked:
      "No instales esta actualización hasta que exista un conjunto de copias válido que supere su comprobación de integridad. Beamfall no puede impedir una instalación hecha fuera de él.",
    updateBackupGateWarn:
      "No hay ningún conjunto de copias verificado registrado. Haz y verifica una copia antes de instalar.",
    updateBackupGateClear: "Hay registrado un conjunto de copias verificado del {time}.",
    updateBackupGateUnavailable:
      "No se pudo cargar el estado de las copias de seguridad. Reintenta antes de instalar una actualización.",
    backupColKey: "Clave",
    backupKeyCurrent: "Clave {fingerprint}",
    backupKeyArchived: "Clave archivada {fingerprint}",
    backupKeyNone: "Sin cifrar",
  },
  pt: {
    updateBackupGateHeading: "Backup antes de atualizar",
    updateBackupGateStepBoundary: "Limite de migração não verificado",
    updateBackupGateStepStateDone: "Concluído",
    updateBackupGateStepStatePending: "Pendente",
    updateBackupGateStepStateBlocked: "Bloqueado",
    updateBackupGateStepStateUnknown: "Desconhecido",
    updateBackupGateStepBackup: "Criar um conjunto de backup criptografado",
    updateBackupGateStepVerify: "Verificar o manifesto e a chave de backup",
    updateBackupGateStepInstall: "Instalar a atualização",
    updateBackupGateSoft: "Política: avisar e depois permitir (flexível).",
    updateBackupGateHard:
      "Política: exigir um backup e uma verificação de integridade aprovada (bloqueio rígido).",
    updateBackupGateBlocked:
      "Não instale esta atualização até que exista um conjunto de backup válido que passe na verificação de integridade. O Beamfall não pode impedir uma instalação feita fora dele.",
    updateBackupGateWarn:
      "Nenhum conjunto de backup verificado está registrado. Faça e verifique um backup antes de instalar.",
    updateBackupGateClear: "Há um conjunto de backup verificado de {time} registrado.",
    updateBackupGateUnavailable:
      "Não foi possível carregar a saúde dos backups. Tente novamente antes de instalar uma atualização.",
    backupColKey: "Chave",
    backupKeyCurrent: "Chave {fingerprint}",
    backupKeyArchived: "Chave arquivada {fingerprint}",
    backupKeyNone: "Não encriptado",
  },
};
