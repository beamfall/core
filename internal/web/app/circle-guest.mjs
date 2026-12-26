// Shared bridge adapter. Only the guest holds the client key. Never forward
// its browser's session or arbitrary headers to the owner.

import { randomUUID } from "node:crypto";
import { readFileSync } from "node:fs";
import { request } from "node:https";
import { join } from "node:path";
import { servePersonal } from "./circle-personal.mjs";

// Preview launcher only. Register circleGuest once per peer in the Vite
// createServer plugins array. Provide a private directory with guest.crt,
// guest.key and production.crt, the HTTPS owner bridge origin, local Core
// origin, exact browser origin, guest profile ID and a unique URL prefix.
// Expose only serverID, name, prefix, console and direct via VITE_CIRCLE_PEERS.
// Set VITE_CIRCLE_CONSOLE for development. Never expose the key directory.
// Only pair trusted test devices. Core direct URLs already issued to a
// browser remain usable until their signed playback grant expires.
export function circleGuest(config) {
  const serve = guestHandler(config);
  return {
    name: "circle-guest",
    configureServer(server) {
      server.middlewares.use(serve);
    },
  };
}

export function guestHandler({ directory, core, owner, origin, profile, prefix = "/circles" }) {
  const cert = (name) => readFileSync(join(directory, name));
  const tls = {
    cert: cert("guest.crt"),
    key: cert("guest.key"),
    ca: cert("production.crt"),
    minVersion: "TLSv1.3",
  };
  const host = new URL(origin).host;
  const allowed =
    /^\/circles\/(pair|catalog|specs\/[\w-]+|access\/[\w-]+|art\/[\w-]+|(?:play|stop|progress)\/[\w-]+|stream\/[\w-]+\/[a-f0-9]{64}\/[\w-]+(?:[./][\w-]+)*)$/;
  const peer = {
    "X-Circle-Profile": profile,
    "X-Circle-Revision": "2",
    "Content-Type": "application/json",
  };
  let session;
  // Late failures from an older request must not invalidate a new session.
  function invalidate(current) {
    if (session === current) session = undefined;
  }
  // A media refusal may only affect one library. A fresh session-scoped
  // lease distinguishes that from a restarted owner and still lets the
  // player release its original handle after a permission change.
  async function checkSession(current, id) {
    if (session !== current) return;
    current.leases.delete(id);
    current.leases.delete("");
    try {
      await authorize(current, "");
    } catch {
      invalidate(current);
    }
  }
  async function frame(operation, circleSessionId, payload) {
    const requestId = randomUUID();
    const data = await new Promise((resolve, reject) => {
      const req = request(
        owner + "/circles/frame",
        { ...tls, headers: peer, method: "POST", timeout: 15000 },
        (r) => {
          let body = "";
          r.on("data", (b) => {
            body += b;
          });
          r.on("error", reject);
          r.on("end", () => (r.statusCode === 200 ? resolve(body) : reject(Error("refused"))));
        },
      );
      req.on("timeout", () => req.destroy(Error("timeout")));
      req.on("error", reject);
      req.end(
        JSON.stringify({
          revision: 2,
          kind: "request",
          operation,
          requestId,
          circleSessionId,
          payload,
        }),
      );
    });
    const reply = JSON.parse(data);
    if (
      reply.kind !== "response" ||
      reply.requestId !== requestId ||
      reply.revision !== 2 ||
      reply.operation !== operation ||
      !reply.circleSessionId ||
      (operation !== "circle-hello" && reply.circleSessionId !== circleSessionId)
    )
      throw Error("invalid frame");
    return reply;
  }
  function connection() {
    session ??= {
      hello: frame("circle-hello", randomUUID(), {
        circleWireRevision: 2,
        supported: [2, 1],
      }).then((r) => r.circleSessionId),
      leases: new Map(),
    };
    return session;
  }
  async function authorize({ hello, leases }, id) {
    const sid = await hello;
    if (!leases.has(id) || leases.get(id).until <= Date.now()) {
      const p = { circleId: "preview", remoteProfileId: profile };
      if (id) p.mediaId = id;
      const token = frame(id ? "playback-authorize" : "catalog-read", sid, p).then((r) => {
        if (!r.payload.lease) throw Error("missing lease");
        return r.payload.lease;
      });
      for (const [key, v] of leases) if (v.until <= Date.now()) leases.delete(key);
      leases.set(id, { until: Date.now() + 55000, token });
    }
    try {
      return { ...peer, "X-Circle-Session": sid, "X-Circle-Lease": await leases.get(id).token };
    } catch (e) {
      leases.delete(id);
      throw e;
    }
  }
  return async function serve(req, res, next, retry = true) {
    if (!req.url?.startsWith(prefix + "/")) return next();
    res.setHeader("Cache-Control", "private, no-store");
    function fail(status = 403) {
      if (res.headersSent) {
        res.destroy();
        return;
      }
      res.statusCode = status;
      res.end("Circle unavailable");
    }
    // This route terminates here, before the peer proxy and lease path.
    if (req.url === prefix + "/personal") {
      try {
        await servePersonal(req, res, { directory, origin, profile, session: localSession });
      } catch {
        fail();
      }
      return;
    }
    const path = new URL("/circles" + req.url.slice(prefix.length), origin);
    if (
      req.headers.host !== host ||
      (req.headers.origin && req.headers.origin !== origin) ||
      (req.headers["sec-fetch-site"] && req.headers["sec-fetch-site"] !== "same-origin") ||
      !allowed.test(path.pathname) ||
      req.url.split("?")[0] !== prefix + path.pathname.slice("/circles".length) ||
      !req.headers.cookie ||
      req.method !==
        (path.pathname === "/circles/pair" ||
        path.pathname.startsWith("/circles/play/") ||
        path.pathname.startsWith("/circles/progress/") ||
        path.pathname.startsWith("/circles/stop/")
          ? "POST"
          : "GET")
    )
      return fail();
    async function localSession() {
      const response = await fetch(core + "/api/graphql", {
        method: "POST",
        redirect: "error",
        signal: AbortSignal.timeout(5000),
        headers: {
          "Content-Type": "application/json",
          "X-Beamfall-Csrf": "1",
          Cookie: req.headers.cookie,
        },
        body: JSON.stringify({
          query: "query CurrentSession { currentSession { deviceRole profileID revealed } }",
          variables: {},
        }),
      });
      const data = await response.json();
      return response.ok && !data.errors ? data.data?.currentSession : undefined;
    }
    async function active() {
      const viewer = await localSession();
      return viewer?.profileID === profile;
    }
    try {
      if (!(await active())) return fail();
      if (res.destroyed) return;
      const [, , op, id] = path.pathname.split("/");
      // A restarted owner forgets the guest session. Only replay a catalog
      // read that reused an old session, and recheck the local profile first.
      const reconnect = retry && op === "catalog" && session !== undefined;
      const current = op === "pair" ? undefined : connection();
      if (op === "access") {
        current.leases.delete(id);
        try {
          await authorize(current, id);
        } catch {
          await checkSession(current, id);
          return fail();
        }
        res.writeHead(204);
        res.end();
        return;
      }
      let headers;
      try {
        headers =
          op === "pair"
            ? { ...peer }
            : await authorize(
                current,
                op === "stream" || op === "play" || op === "progress" ? id : "",
              );
      } catch {
        if (op === "play" || op === "stream") await checkSession(current, id);
        else invalidate(current);
        if (reconnect && !res.destroyed) return serve(req, res, next, false);
        return fail(503);
      }
      if (res.destroyed) return;
      if (req.headers.range) headers.Range = req.headers.range;
      let discarded = false;
      const upstream = request(
        owner + path.pathname + path.search,
        { ...tls, method: req.method, headers, timeout: 25000 },
        async (reply) => {
          reply.on("error", () => {
            if (!discarded) res.destroy();
          });
          if (reply.statusCode === 403) {
            if (op === "play") await checkSession(current, id);
            else if (op === "catalog") {
              invalidate(current);
              if (reconnect && !res.destroyed) {
                discarded = true;
                clearInterval(timer);
                reply.resume();
                return serve(req, res, next, false);
              }
            }
          }
          res.statusCode = reply.statusCode;
          for (const h of [
            "content-type",
            "accept-ranges",
            "content-length",
            "content-range",
            "x-content-type-options",
          ])
            if (reply.headers[h]) res.setHeader(h, reply.headers[h]);
          reply.pipe(res);
        },
      );
      const timer = setInterval(
        () =>
          active()
            .then((ok) => {
              if (!ok) res.destroy();
            })
            .catch(() => res.destroy()),
        55000,
      );
      res.on("close", () => {
        clearInterval(timer);
        upstream.destroy();
      });
      upstream.on("timeout", () => upstream.destroy(new Error("timeout")));
      upstream.on("error", () => {
        if (!discarded) fail(502);
      });
      if (retry) req.pipe(upstream);
      else upstream.end();
    } catch {
      fail(503);
    }
  };
}
