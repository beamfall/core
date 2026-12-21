import { graphql } from "@/lib/api";

type Endpoint = { kind: string; url: string };

// Only operator-configured HTTPS endpoints. Never copy a LAN, overlay, carrier
// or request Host address from the sender into a share.
export function publicOrigin(address: string): string | null {
  try {
    const url = new URL(address);
    if (
      url.protocol !== "https:" ||
      url.username ||
      url.password ||
      url.pathname !== "/" ||
      url.search ||
      url.hash
    )
      return null;
    const name = url.hostname;
    if (
      !name.includes(".") ||
      !/^[a-z0-9.-]+$/.test(name) ||
      /(?:^|\.)(?:local|internal|localhost|lan|home|arpa|localdomain|[0-9]+)$/.test(name) ||
      name.split(".").some((part) => !part || part.startsWith("-") || part.endsWith("-"))
    )
      return null;
    return url.origin;
  } catch {
    return null;
  }
}

export async function shareOrigin(signal: AbortSignal): Promise<string | null> {
  const { connectionEndpoints } = await graphql<{ connectionEndpoints: { endpoints: Endpoint[] } }>(
    "query ShareEndpoints { connectionEndpoints { version endpoints { kind url } } }",
    {},
    signal,
    { adminUnlock: false },
  );
  for (const kind of ["self-hosted-relay", "hosted", "direct"]) {
    for (const endpoint of connectionEndpoints.endpoints) {
      if (endpoint.kind !== kind) continue;
      const origin = publicOrigin(endpoint.url);
      if (origin) return origin;
    }
  }
  return null;
}

// A share has one opaque path segment. Validate the decoded value too, so
// redirects cannot carry dot segments, URL delimiters or nested escapes.
export function shareDestination(path: string): boolean {
  const match = /^\/(?:watch\/([^/?#]+)(?:\?t=[0-9]{1,10})?|n\/([^/?#]+))$/.exec(path);
  if (!match) return false;
  try {
    const id = decodeURIComponent(match[1] ?? match[2] ?? "");
    return id !== "." && id !== ".." && /^[a-zA-Z0-9_.:-]{1,256}$/.test(id);
  } catch {
    return false;
  }
}

export function appHandoff(origin: string, path: string): string | null {
  const server = publicOrigin(origin);
  if (!server || !path.startsWith("/watch/") || !shareDestination(path)) return null;
  return "beamfall://watch?url=" + encodeURIComponent(server + "/web" + path);
}
