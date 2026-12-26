import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { once } from "node:events";
import { chmodSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createServer, request } from "node:http";
import { createServer as tlsServer } from "node:https";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { bridge } from "./circle-bridge.mjs";

const origin = "https://viewer.example";
test("invalid configuration never starts a bridge", () => {
  for (const config of [
    {},
    { origin, core: "http://public.example" },
    { origin, core: origin, profile: "p", peers: [] },
    { origin, core: origin, profile: "p", peers: [{ prefix: "/api", owner: origin }] },
  ])
    assert.throws(() => bridge(config));
});

test("loopback bridge checks guest identity and relays a scoped catalog over mutual TLS", async (t) => {
  const directory = mkdtempSync(join(tmpdir(), "bf-bridge-"));
  t.after(() => rmSync(directory, { recursive: true, force: true }));
  const read = (file) => readFileSync(join(directory, file));
  for (const name of ["production", "guest"]) {
    writeFileSync(
      join(directory, "tls.cnf"),
      "[req]\ndistinguished_name=dn\nprompt=no\nx509_extensions=ext\n[dn]\nCN=" +
        name +
        "\n[ext]\nsubjectAltName=IP:127.0.0.1\nbasicConstraints=critical,CA:TRUE\n",
    );
    execFileSync(
      "openssl",
      [
        "req",
        "-new",
        "-x509",
        "-nodes",
        "-days",
        "1",
        "-newkey",
        "rsa:2048",
        "-config",
        "tls.cnf",
        "-keyout",
        name + ".key",
        "-out",
        name + ".crt",
      ],
      { cwd: directory, stdio: "ignore" },
    );
  }
  chmodSync(join(directory, "guest.key"), 0o600);
  async function listen(server) {
    server.listen(0, "127.0.0.1");
    await once(server, "listening");
    t.after(() => {
      server.closeAllConnections();
      server.close();
    });
    return server.address().port;
  }
  const core = await listen(
    createServer((req, res) => {
      req.resume();
      res.end(
        JSON.stringify({
          data: {
            currentSession: {
              profileID: req.headers.cookie === "session=fixture" ? "p" : "wrong",
              deviceRole: "viewer",
              revealed: false,
            },
          },
        }),
      );
    }),
  );
  const calls = [];
  const owner = await listen(
    tlsServer(
      {
        cert: read("production.crt"),
        key: read("production.key"),
        ca: read("guest.crt"),
        requestCert: true,
        rejectUnauthorized: true,
        minVersion: "TLSv1.3",
      },
      async (req, res) => {
        assert(req.socket.authorized);
        assert.equal(req.headers.cookie, undefined);
        let body = "";
        for await (const chunk of req) body += chunk;
        if (req.url === "/circles/frame") {
          const frame = JSON.parse(body);
          calls.push(frame.operation);
          res.end(
            JSON.stringify({
              ...frame,
              kind: "response",
              circleSessionId: "fixture",
              payload: { lease: "test" },
            }),
          );
        } else {
          calls.push(req.url);
          assert.equal(req.headers["x-circle-lease"], "test");
          res.setHeader("Set-Cookie", "owner=private");
          res.end('{"items":[]}');
        }
      },
    ),
  );
  const config = {
    origin,
    profile: "p",
    core: "http://127.0.0.1:" + core,
    peers: [{ directory, prefix: "/circles-studio", owner: "https://127.0.0.1:" + owner }],
  };
  const port = await listen(bridge(config));
  function send(path, headers = {}, method = "GET") {
    return new Promise((resolve, reject) => {
      const r = request(
        {
          host: "127.0.0.1",
          port,
          path,
          method,
          headers: { host: "viewer.example", cookie: "session=fixture", ...headers },
        },
        (res) => {
          let body = "";
          res.on("data", (b) => (body += b));
          res.on("end", () =>
            resolve({ status: res.statusCode, body, cookies: res.headers["set-cookie"] }),
          );
        },
      );
      r.on("error", reject);
      r.end();
    });
  }
  const path = "/circles-studio/catalog?library=test";
  for (const headers of [
    { host: "elsewhere" },
    { origin: "https://elsewhere" },
    { cookie: "session=wrong" },
  ])
    assert.equal((await send(path, headers)).status, 403);
  assert.equal((await send("/circles-studio/pair", {}, "POST")).status, 403);
  assert.equal((await send("/api/graphql")).status, 403);
  assert.deepEqual(calls, []);
  assert.deepEqual(await send(path), { status: 200, body: '{"items":[]}', cookies: undefined });
  assert.deepEqual(calls, ["circle-hello", "catalog-read", "/circles/catalog?library=test"]);
});
