export type UnmatchedListAction = "next" | "prev" | "toggle" | "match";

export function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  if (target.isContentEditable) return true;
  const tag = target.tagName;
  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT";
}

export function unmatchedListAction(
  key: string,
  modifiers: { ctrlKey: boolean; metaKey: boolean; altKey: boolean; shiftKey: boolean },
): UnmatchedListAction | null {
  if (modifiers.ctrlKey || modifiers.metaKey || modifiers.altKey || modifiers.shiftKey) return null;
  switch (key) {
    case "j":
    case "ArrowDown":
      return "next";
    case "k":
    case "ArrowUp":
      return "prev";
    case "x":
    case "X":
      return "toggle";
    case "Enter":
      return "match";
    default:
      return null;
  }
}

export function stepGroupIndex(
  currentIndex: number,
  direction: "next" | "prev",
  length: number,
): number {
  if (length <= 0) return -1;
  const base = currentIndex < 0 ? 0 : currentIndex;
  return direction === "next" ? Math.min(length - 1, base + 1) : Math.max(0, base - 1);
}
