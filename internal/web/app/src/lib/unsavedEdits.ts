import { useEffect, useMemo, useRef } from "react";

type Report = (dirty: boolean) => void;

/** Tells the owner whether this form holds unsaved edits; a form that goes away holds none. */
export function useReportUnsaved(dirty: boolean, onDirtyChange?: Report) {
  useEffect(() => {
    onDirtyChange?.(dirty);
    return () => onDirtyChange?.(false);
  }, [dirty, onDirtyChange]);
}

/**
 * Merges several forms' unsaved state into one report, with a stable callback
 * for each form. `forms` must be a module constant.
 */
export function useUnsavedGroup<Form extends string>(
  forms: readonly Form[],
  onDirtyChange?: Report,
): Record<Form, Report> {
  const dirty = useRef(new Set<Form>());
  return useMemo(() => {
    const entries = forms.map((form): [Form, Report] => [
      form,
      (now) => {
        if (now) dirty.current.add(form);
        else dirty.current.delete(form);
        onDirtyChange?.(dirty.current.size > 0);
      },
    ]);
    return Object.fromEntries(entries) as Record<Form, Report>;
  }, [forms, onDirtyChange]);
}
