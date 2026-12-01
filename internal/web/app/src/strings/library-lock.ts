// CORE-3837 — Encrypted-library lock card in Console → Libraries: unlock with
// the passphrase or a PIN, lock now, and set, change or remove the PIN.
export const libraryLockStrings = {
  en: {
    libraryLockTitle: "Encryption",
    libraryLockLocked: "Locked",
    libraryLockUnlocked: "Unlocked",
    libraryLockLockedBody: "Files in this library stay encrypted until you unlock it.",
    libraryLockUnlockedBody:
      "Files are readable until you lock the library or the server restarts.",
    libraryLockPinLabel: "PIN",
    libraryLockPassphraseLabel: "Passphrase",
    libraryLockUnlock: "Unlock",
    libraryLockUsePassphrase: "Use passphrase instead",
    libraryLockUsePin: "Use PIN instead",
    libraryLockLockNow: "Lock now",
    libraryLockPinNeedsPassphrase:
      "The server restarted, so unlock with the passphrase once. Your PIN works again after that.",
    libraryLockSetPin: "Set a PIN",
    libraryLockChangePin: "Change PIN",
    libraryLockRemovePin: "Remove PIN",
    confirmRemoveLibraryPin: "Remove the PIN? Unlocking will need the passphrase.",
    libraryLockPinHelp: "6 to 12 digits. After 5 wrong tries the PIN is removed.",
    libraryLockCurrentPassphraseLabel: "Current passphrase",
    libraryLockPinNeedsPassphraseMode: "A PIN needs a library unlocked by passphrase.",
    libraryLockPinConfirmLabel: "Confirm PIN",
    libraryLockSavePin: "Save PIN",
    libraryLockPinMismatch: "The PINs don’t match.",
    libraryLockPinInvalid: "Use 6 to 12 digits.",
    libraryLockPinSaved: "PIN saved.",
    libraryLockPinWrong:
      "{count, plural, one {Wrong PIN. # try left.} other {Wrong PIN. # tries left.}}",
    libraryLockPinRemoved: "Too many wrong PINs. The PIN was removed; unlock with the passphrase.",
    libraryLockPinThrottled: "Wait a moment before trying again.",
    libraryLockWrongPassphrase: "Wrong passphrase.",
  },
  fr: {
    libraryLockTitle: "Chiffrement",
    libraryLockLocked: "Verrouillée",
    libraryLockUnlocked: "Déverrouillée",
    libraryLockLockedBody:
      "Les fichiers de cette bibliothèque restent chiffrés jusqu’à son déverrouillage.",
    libraryLockUnlockedBody:
      "Les fichiers sont lisibles jusqu’à ce que vous verrouilliez la bibliothèque ou que le serveur redémarre.",
    libraryLockPinLabel: "Code PIN",
    libraryLockPassphraseLabel: "Phrase secrète",
    libraryLockUnlock: "Déverrouiller",
    libraryLockUsePassphrase: "Utiliser la phrase secrète",
    libraryLockUsePin: "Utiliser le code PIN",
    libraryLockLockNow: "Verrouiller maintenant",
    libraryLockPinNeedsPassphrase:
      "Le serveur a redémarré : déverrouillez une fois avec la phrase secrète. Votre code PIN fonctionnera ensuite.",
    libraryLockSetPin: "Définir un code PIN",
    libraryLockChangePin: "Changer le code PIN",
    libraryLockRemovePin: "Supprimer le code PIN",
    confirmRemoveLibraryPin:
      "Supprimer le code PIN ? Le déverrouillage demandera la phrase secrète.",
    libraryLockPinHelp: "6 à 12 chiffres. Après 5 erreurs, le code PIN est supprimé.",
    libraryLockCurrentPassphraseLabel: "Phrase secrète actuelle",
    libraryLockPinNeedsPassphraseMode:
      "Un code PIN exige une bibliothèque déverrouillée par phrase secrète.",
    libraryLockPinConfirmLabel: "Confirmer le code PIN",
    libraryLockSavePin: "Enregistrer le code PIN",
    libraryLockPinMismatch: "Les codes PIN ne correspondent pas.",
    libraryLockPinInvalid: "Utilisez 6 à 12 chiffres.",
    libraryLockPinSaved: "Code PIN enregistré.",
    libraryLockPinWrong:
      "{count, plural, one {Code PIN incorrect. # essai restant.} other {Code PIN incorrect. # essais restants.}}",
    libraryLockPinRemoved:
      "Trop de codes PIN incorrects. Le code PIN a été supprimé ; déverrouillez avec la phrase secrète.",
    libraryLockPinThrottled: "Patientez un instant avant de réessayer.",
    libraryLockWrongPassphrase: "Phrase secrète incorrecte.",
  },
  de: {
    libraryLockTitle: "Verschlüsselung",
    libraryLockLocked: "Gesperrt",
    libraryLockUnlocked: "Entsperrt",
    libraryLockLockedBody:
      "Die Dateien dieser Mediathek bleiben verschlüsselt, bis du sie entsperrst.",
    libraryLockUnlockedBody:
      "Die Dateien sind lesbar, bis du die Mediathek sperrst oder der Server neu startet.",
    libraryLockPinLabel: "PIN",
    libraryLockPassphraseLabel: "Passphrase",
    libraryLockUnlock: "Entsperren",
    libraryLockUsePassphrase: "Stattdessen Passphrase verwenden",
    libraryLockUsePin: "Stattdessen PIN verwenden",
    libraryLockLockNow: "Jetzt sperren",
    libraryLockPinNeedsPassphrase:
      "Der Server wurde neu gestartet. Entsperre einmal mit der Passphrase, danach funktioniert deine PIN wieder.",
    libraryLockSetPin: "PIN festlegen",
    libraryLockChangePin: "PIN ändern",
    libraryLockRemovePin: "PIN entfernen",
    confirmRemoveLibraryPin: "PIN entfernen? Zum Entsperren wird dann die Passphrase benötigt.",
    libraryLockPinHelp: "6 bis 12 Ziffern. Nach 5 Fehlversuchen wird die PIN entfernt.",
    libraryLockCurrentPassphraseLabel: "Aktuelle Passphrase",
    libraryLockPinNeedsPassphraseMode:
      "Eine PIN setzt eine per Passphrase entsperrte Bibliothek voraus.",
    libraryLockPinConfirmLabel: "PIN bestätigen",
    libraryLockSavePin: "PIN speichern",
    libraryLockPinMismatch: "Die PINs stimmen nicht überein.",
    libraryLockPinInvalid: "Verwende 6 bis 12 Ziffern.",
    libraryLockPinSaved: "PIN gespeichert.",
    libraryLockPinWrong:
      "{count, plural, one {Falsche PIN. Noch # Versuch.} other {Falsche PIN. Noch # Versuche.}}",
    libraryLockPinRemoved:
      "Zu viele falsche PINs. Die PIN wurde entfernt; entsperre mit der Passphrase.",
    libraryLockPinThrottled: "Warte einen Moment, bevor du es erneut versuchst.",
    libraryLockWrongPassphrase: "Falsche Passphrase.",
  },
  es: {
    libraryLockTitle: "Cifrado",
    libraryLockLocked: "Bloqueada",
    libraryLockUnlocked: "Desbloqueada",
    libraryLockLockedBody:
      "Los archivos de esta biblioteca siguen cifrados hasta que la desbloquees.",
    libraryLockUnlockedBody:
      "Los archivos se pueden leer hasta que bloquees la biblioteca o el servidor se reinicie.",
    libraryLockPinLabel: "PIN",
    libraryLockPassphraseLabel: "Frase de contraseña",
    libraryLockUnlock: "Desbloquear",
    libraryLockUsePassphrase: "Usar la frase de contraseña",
    libraryLockUsePin: "Usar el PIN",
    libraryLockLockNow: "Bloquear ahora",
    libraryLockPinNeedsPassphrase:
      "El servidor se reinició: desbloquea una vez con la frase de contraseña. Después tu PIN volverá a funcionar.",
    libraryLockSetPin: "Definir un PIN",
    libraryLockChangePin: "Cambiar el PIN",
    libraryLockRemovePin: "Quitar el PIN",
    confirmRemoveLibraryPin: "¿Quitar el PIN? Para desbloquear hará falta la frase de contraseña.",
    libraryLockPinHelp: "De 6 a 12 dígitos. Tras 5 intentos fallidos se quita el PIN.",
    libraryLockCurrentPassphraseLabel: "Frase de contraseña actual",
    libraryLockPinNeedsPassphraseMode:
      "Un PIN requiere una biblioteca que se desbloquee con frase de contraseña.",
    libraryLockPinConfirmLabel: "Confirmar PIN",
    libraryLockSavePin: "Guardar PIN",
    libraryLockPinMismatch: "Los PIN no coinciden.",
    libraryLockPinInvalid: "Usa de 6 a 12 dígitos.",
    libraryLockPinSaved: "PIN guardado.",
    libraryLockPinWrong:
      "{count, plural, one {PIN incorrecto. Queda # intento.} other {PIN incorrecto. Quedan # intentos.}}",
    libraryLockPinRemoved:
      "Demasiados PIN incorrectos. Se quitó el PIN; desbloquea con la frase de contraseña.",
    libraryLockPinThrottled: "Espera un momento antes de volver a intentarlo.",
    libraryLockWrongPassphrase: "Frase de contraseña incorrecta.",
  },
  pt: {
    libraryLockTitle: "Criptografia",
    libraryLockLocked: "Bloqueada",
    libraryLockUnlocked: "Desbloqueada",
    libraryLockLockedBody:
      "Os arquivos desta biblioteca continuam criptografados até você desbloqueá-la.",
    libraryLockUnlockedBody:
      "Os arquivos ficam legíveis até você bloquear a biblioteca ou o servidor reiniciar.",
    libraryLockPinLabel: "PIN",
    libraryLockPassphraseLabel: "Frase secreta",
    libraryLockUnlock: "Desbloquear",
    libraryLockUsePassphrase: "Usar a frase secreta",
    libraryLockUsePin: "Usar o PIN",
    libraryLockLockNow: "Bloquear agora",
    libraryLockPinNeedsPassphrase:
      "O servidor reiniciou: desbloqueie uma vez com a frase secreta. Depois disso o seu PIN volta a funcionar.",
    libraryLockSetPin: "Definir um PIN",
    libraryLockChangePin: "Alterar PIN",
    libraryLockRemovePin: "Remover PIN",
    confirmRemoveLibraryPin: "Remover o PIN? Para desbloquear será preciso a frase secreta.",
    libraryLockPinHelp: "De 6 a 12 dígitos. Após 5 tentativas erradas o PIN é removido.",
    libraryLockCurrentPassphraseLabel: "Frase secreta atual",
    libraryLockPinNeedsPassphraseMode:
      "Um PIN exige uma biblioteca desbloqueada por frase secreta.",
    libraryLockPinConfirmLabel: "Confirmar PIN",
    libraryLockSavePin: "Salvar PIN",
    libraryLockPinMismatch: "Os PINs não coincidem.",
    libraryLockPinInvalid: "Use de 6 a 12 dígitos.",
    libraryLockPinSaved: "PIN salvo.",
    libraryLockPinWrong:
      "{count, plural, one {PIN incorreto. Resta # tentativa.} other {PIN incorreto. Restam # tentativas.}}",
    libraryLockPinRemoved:
      "PINs incorretos demais. O PIN foi removido; desbloqueie com a frase secreta.",
    libraryLockPinThrottled: "Aguarde um momento antes de tentar de novo.",
    libraryLockWrongPassphrase: "Frase secreta incorreta.",
  },
} as const;
