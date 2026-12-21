import assert from "node:assert/strict";
import { mkdtempSync, readdirSync, readFileSync, rmSync, statSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { Readable } from "node:stream";
import test from "node:test";
import { personalState, servePersonal } from "./circle-personal.mjs";

const viewer = { profileID: "p", revealed: false };
const key = "a".repeat(64);
const identity = { profile: "p", revealed: false };
function folder(t) {
  const dir = mkdtempSync(join(tmpdir(), "beamfall-viewer-"));
  t.after(() => rmSync(dir, { recursive: true }));
  return dir;
}
test("persists scoped fields across reopen, never widening a read", async (t) => {
  const directory = folder(t);
  const put = (patch) => personalState(directory, viewer, { ...identity, key, patch });
  put({ favorite: true, rating: 8, hidden: true, lists: ["Books"] });
  const engagement = { positionSeconds: 32, durationSeconds: 87, completed: false };
  put({ engagement });
  const reopened = await import("./circle-personal.mjs?reopen");
  const read = (session) =>
    reopened.personalState(directory, session, {
      profile: session.profileID,
      revealed: session.revealed,
      keys: [key],
    });
  assert.deepEqual(read(viewer), [
    { favorite: true, rating: 8, hidden: true, lists: ["Books"], engagement },
  ]);
  assert.deepEqual(read({ ...viewer, revealed: true }), [{}]);
  assert.deepEqual(read({ ...viewer, profileID: "other" }), [{}]);
  const file = join(directory, readdirSync(directory)[0]);
  assert.equal(statSync(file).mode & 0o777, 0o600);
  const before = readFileSync(file);
  for (const patch of [
    { rating: 11 },
    { title: "unexpected" },
    { lists: [12] },
    { engagement: { ...engagement, positionSeconds: 100 } },
  ])
    assert.throws(() => put(patch));
  assert.deepEqual(readFileSync(file), before);
});
test("enforces profile, reveal, same-origin and request guards before writing", async (t) => {
  const directory = folder(t);
  const origin = "http://beamfall.localhost:8801";
  const options = { directory, origin, profile: "p", session: async () => viewer };
  const headers = {
    host: new URL(origin).host,
    origin,
    cookie: "fixture",
    "x-beamfall-csrf": "1",
    "content-type": "application/json",
  };
  const send = (h = {}, patch = {}, session = viewer) => {
    const req = Readable.from([
      Buffer.from(JSON.stringify({ ...identity, key, patch: { favorite: true }, ...patch })),
    ]);
    req.headers = { ...headers, ...h };
    req.method = "POST";
    return servePersonal(
      req,
      { writeHead: (code) => assert.equal(code, 200), end: () => {} },
      { ...options, session: async () => session },
    );
  };
  await send();
  for (const h of [
    { cookie: "" },
    { origin: "https://other.invalid" },
    { "x-beamfall-csrf": "" },
    { "sec-fetch-site": "cross-site" },
  ])
    await assert.rejects(send(h));
  await assert.rejects(send({}, { profile: "b" }));
  await assert.rejects(send({}, { revealed: true }));
  await assert.rejects(send({}, {}, { ...viewer, profileID: "other" }));
  await assert.rejects(send({}, { key: "x".repeat(32769) }));
});

test("the guest terminates profile requests without connecting to the owner", async (t) => {
  const { circleGuest } = await import("./circle-guest.mjs");
  const { writeFileSync } = await import("node:fs");
  const directory = folder(t);
  for (const name of ["guest.crt", "guest.key", "production.crt"])
    writeFileSync(join(directory, name), "fixture");
  const origin = "http://beamfall.localhost:8801";
  const core = "http://core.invalid";
  const calls = [];
  t.mock.method(globalThis, "fetch", async (url, init) => {
    calls.push(url);
    assert.equal(init.headers.Cookie, "fixture");
    assert.match(JSON.parse(init.body).query, /currentSession.*profileID revealed/);
    return Response.json({ data: { currentSession: viewer } });
  });
  let serve;
  circleGuest({
    directory,
    core,
    origin,
    owner: "https://owner.invalid",
    profile: "p",
  }).configureServer({
    middlewares: {
      use: (fn) => {
        serve = fn;
      },
    },
  });
  async function send(payload) {
    const req = Readable.from([Buffer.from(JSON.stringify({ ...identity, ...payload }))]);
    req.method = "POST";
    req.url = "/circles/personal";
    req.headers = {
      host: new URL(origin).host,
      origin,
      cookie: "fixture",
      "x-beamfall-csrf": "1",
      "content-type": "application/json",
    };
    let status, body;
    await serve(
      req,
      {
        setHeader() {},
        writeHead(code) {
          status = code;
        },
        end(value) {
          body = value;
        },
      },
      () => assert.fail("fell through"),
    );
    assert.equal(status, 200);
    return JSON.parse(body);
  }
  assert.deepEqual(await send({ key, patch: { favorite: true } }), { favorite: true });
  assert.deepEqual(await send({ keys: [key] }), [{ favorite: true }]);
  assert.deepEqual(calls, [core + "/api/graphql", core + "/api/graphql"]);
});

test("discovers off-page names without exposing membership or crossing profiles", (t) => {
  const directory = folder(t);
  const names = (session) =>
    personalState(directory, session, {
      profile: session.profileID,
      revealed: session.revealed,
      keys: ["b".repeat(64)],
      includeLists: true,
    });
  personalState(directory, viewer, {
    ...identity,
    key,
    patch: { favorite: true, lists: ["Deep"] },
  });
  assert.deepEqual(names(viewer), { value: [{}], lists: ["Deep"] });
  assert.deepEqual(names({ ...viewer, revealed: true }), { value: [{}], lists: [] });
  assert.deepEqual(names({ ...viewer, profileID: "other" }), { value: [{}], lists: [] });
  assert.deepEqual(
    personalState(directory, viewer, { ...identity, key, patch: { lists: [] }, includeLists: true })
      .lists,
    [],
  );
});
