// Launch explicitly behind a same-origin HTTPS reverse proxy. No Vite dependency.
import { readFileSync, statSync } from "node:fs";
import { createServer } from "node:http";
import { isAbsolute, join } from "node:path";
import { createSecureContext } from "node:tls";
import { pathToFileURL } from "node:url";
import { guestHandler } from "./circle-guest.mjs";

function checkOrigin(raw, local = false) {
  const url = new URL(raw);
  if (
    url.origin !== raw ||
    !(
      url.protocol === "https:" ||
      (local && url.protocol === "http:" && ["127.0.0.1", "[::1]"].includes(url.hostname))
    )
  )
    throw Error("Expected an HTTPS origin or a loopback Core");
}

export function bridge({ origin, core, profile, peers }) {
  checkOrigin(origin);
  checkOrigin(core, true);
  if (
    typeof profile !== "string" ||
    !profile.trim() ||
    !Array.isArray(peers) ||
    !peers.length ||
    peers.length > 32
  )
    throw Error("Missing guest profile or peers");
  const routes = new Map();
  for (const { prefix, directory, owner } of peers) {
    checkOrigin(owner);
    if (
      typeof prefix !== "string" ||
      !/^\/circles(?:-[a-z0-9-]+)?$/.test(prefix) ||
      routes.has(prefix)
    )
      throw Error("Invalid or repeated guest prefix");
    if (
      !isAbsolute(directory) ||
      statSync(directory).mode & 0o077 ||
      statSync(join(directory, "guest.key")).mode & 0o077
    )
      throw Error("Use a private absolute guest directory and key");
    const read = (name) => readFileSync(join(directory, name));
    createSecureContext({
      cert: read("guest.crt"),
      key: read("guest.key"),
      ca: read("production.crt"),
      minVersion: "TLSv1.3",
    });
    routes.set(prefix, guestHandler({ origin, core, profile, prefix, directory, owner }));
  }
  return createServer({ requestTimeout: 30000, headersTimeout: 10000 }, (req, res) => {
    const deny = () => {
      if (res.headersSent) res.destroy();
      else res.writeHead(403, { "Cache-Control": "no-store" }).end();
    };
    const serve = routes.get(req.url.slice(0, req.url.indexOf("/", 1)));
    if (!serve || (req.method === "POST" && req.headers.origin !== origin)) return deny();
    serve(req, res, deny).catch(deny);
  });
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const config = JSON.parse(readFileSync(process.argv[2], "utf8"));
  if (!Number.isInteger(config.port) || config.port < 1 || config.port > 65535)
    throw Error("Invalid loopback port");
  bridge(config).listen(config.port, "127.0.0.1");
}
