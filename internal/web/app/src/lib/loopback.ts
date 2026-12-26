/** True when `hostname` (as `location.hostname` gives it) names this machine. */
export function isLoopbackHost(hostname: string): boolean {
  // A trailing dot names the same host ("localhost."), and the URL parser
  // writes an IPv4-mapped address in hex ("[::ffff:7f00:1]").
  const host = hostname
    .toLowerCase()
    .replace(/^\[|\]$/g, "")
    .replace(/\.$/, "");
  const mapped = /^::ffff:(?:0:)?(.+)$/.exec(host)?.[1];
  if (mapped !== undefined)
    return isLoopbackIPv4(mapped) || /^7f[0-9a-f]{2}:[0-9a-f]{1,4}$/.test(mapped);
  return (
    host === "localhost" ||
    host.endsWith(".localhost") ||
    host === "::1" ||
    host === "0:0:0:0:0:0:0:1" ||
    host === "0.0.0.0" ||
    host === "::" ||
    isLoopbackIPv4(host)
  );
}

function isLoopbackIPv4(host: string): boolean {
  return /^127\.\d+\.\d+\.\d+$/.test(host);
}
