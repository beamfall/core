// What a file plan trashes, and what an undo could not put back.
export const filePlanStrings = {
  en: {
    filePlanGoesToTrash: "Goes to the trash: {path}",
    undoNotRestored: "Undone, but these files could not be put back:",
  },
  fr: {
    filePlanGoesToTrash: "Ira dans la corbeille : {path}",
    undoNotRestored: "Annulé, mais ces fichiers n’ont pas pu être remis en place :",
  },
  de: {
    filePlanGoesToTrash: "Kommt in den Papierkorb: {path}",
    undoNotRestored: "Rückgängig gemacht, aber diese Dateien konnten nicht zurückgelegt werden:",
  },
  es: {
    filePlanGoesToTrash: "Irá a la papelera: {path}",
    undoNotRestored: "Se deshizo, pero estos archivos no se pudieron devolver a su lugar:",
  },
  pt: {
    filePlanGoesToTrash: "Irá para a lixeira: {path}",
    undoNotRestored: "Desfeito, mas estes arquivos não puderam voltar ao lugar:",
  },
} as const;
