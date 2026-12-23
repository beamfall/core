export type SubjectKind = "media" | "entity";

export interface ItemPanelProps {
  // Empty while no item is chosen: the panel then shows its own prompt.
  mediaID: string;
  // Tells the editor that the panel holds edits nobody has saved, so choosing
  // another item can ask first. Clean again on save, reset and unmount.
  onDirtyChange?: (dirty: boolean) => void;
  // Tells the editor that the panel changed the item on the server, so other
  // open tabs reload before they are shown again.
  onWritten?: () => void;
  // Goes up when another tab changed the item while this panel held unsaved
  // edits: read the saved state again and keep the edits.
  refresh?: number;
}
