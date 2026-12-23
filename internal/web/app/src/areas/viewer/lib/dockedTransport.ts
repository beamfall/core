import { useSyncExternalStore } from "react";
import { useActivePlayingMediaID } from "./watchQueue";

const listeners = new Set<() => void>();

// The mini-player owns transport, including gapless audio. A list must
// never restart the stream or rebuild the queue to pause the current row.
interface DockedTransport {
  mediaID: string;
  paused: boolean;
  toggle: () => void;
}

let dockedTransport: DockedTransport | null = null;

export function registerDockedTransport(transport: DockedTransport) {
  dockedTransport = transport;
  for (const listener of listeners) listener();
  return () => {
    if (dockedTransport !== transport) return;
    dockedTransport = null;
    for (const listener of listeners) listener();
  };
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

function snapshot() {
  return dockedTransport;
}

export function useDockedTransport(peerID?: string) {
  const id = useActivePlayingMediaID();
  const transport = useSyncExternalStore(subscribe, snapshot, snapshot);
  return transport?.mediaID === (peerID ?? id) ? transport : null;
}
