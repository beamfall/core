import { useCallback, useState } from "react";

/**
 * A choice remembered per Library in this browser. It is keyed by Library, so
 * moving to another Library reads its own. `read` and `write` must be stable.
 */
export function useLibraryChoice<T>(
  libraryID: string,
  read: (libraryID: string) => T,
  write: (libraryID: string, value: T) => void,
): [T, (value: T) => void] {
  const [chosen, setChosen] = useState(() => ({ libraryID, value: read(libraryID) }));
  const value = chosen.libraryID === libraryID ? chosen.value : read(libraryID);
  const choose = useCallback(
    (next: T) => {
      setChosen({ libraryID, value: next });
      write(libraryID, next);
    },
    [libraryID, write],
  );
  return [value, choose];
}
