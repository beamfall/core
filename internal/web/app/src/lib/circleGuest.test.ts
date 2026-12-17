// @vitest-environment node
import { once } from "node:events";
import { PassThrough, Readable } from "node:stream";
import { afterEach, expect, it, vi } from "vitest";
// @ts-expect-error The standalone Vite adapter has no TypeScript declarations.
import { circleGuest } from "../../circle-guest.mjs";

const request = vi.hoisted(() => vi.fn());
vi.mock("node:https", () => ({ request }));
vi.mock("node:fs", () => ({ readFileSync: () => Buffer.from("fixture") }));

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  request.mockReset();
});

const catalog = "/circles/catalog?q=test";

async function connected() {
  const clock = vi.spyOn(Date, "now").mockReturnValue(1000);
  const profile = vi.fn(async () =>
    Response.json({ data: { currentSession: { profileID: "local" } } }),
  );
  vi.stubGlobal("fetch", profile);
  let session = 0;
  const calls: string[] = [];
  const refusals: string[] = [];
  request.mockImplementation(
    (
      url: string,
      options: { headers: Record<string, string> },
      respond: (reply: Readable) => void,
    ) => {
      const req = new PassThrough();
      let body = "";
      req.on("data", (chunk) => {
        body += chunk;
      });
      req.on("end", () => {
        const path = url.slice("https://owner".length);
        const frame = path === "/circles/frame" ? JSON.parse(body) : undefined;
        const operation = frame?.operation ?? path;
        calls.push(operation);
        if (operation === "circle-hello") session++;
        else
          expect(frame?.circleSessionId ?? options.headers["X-Circle-Session"]).toBe(
            String(session),
          );
        const refused = operation === refusals[0];
        if (refused) refusals.shift();
        const result = frame
          ? {
              ...frame,
              kind: "response",
              circleSessionId: String(session),
              payload: { lease: "lease" },
            }
          : { items: [] };
        respond(
          Object.assign(Readable.from([JSON.stringify(result)]), {
            statusCode: refused ? 403 : 200,
            headers: {},
          }),
        );
      });
      return req;
    },
  );
  let serve!: (req: Readable, res: PassThrough) => Promise<void>;
  circleGuest({
    directory: ".",
    core: "https://core",
    owner: "https://owner",
    origin: "https://guest",
    profile: "local",
  }).configureServer({
    middlewares: {
      use(handler: typeof serve) {
        serve = handler;
      },
    },
  });
  async function send(url: string) {
    const post = url !== catalog;
    const req = Object.assign(Readable.from(post ? ["{}"] : []), {
      url,
      method: post ? "POST" : "GET",
      headers: { host: "guest", cookie: "fixture" },
    });
    const res = Object.assign(new PassThrough(), { setHeader: vi.fn(), statusCode: 200 });
    res.resume();
    const closed = once(res, "close");
    await serve(req, res);
    await closed;
    return res.statusCode;
  }
  expect(await send(catalog)).toBe(200);
  expect(calls.splice(0)).toEqual(["circle-hello", "catalog-read", catalog]);
  profile.mockClear();
  return { send, calls, refusals, profile, expire: () => clock.mockReturnValue(61000) };
}

for (const failure of ["catalog-read", catalog]) {
  it.each(["success", "refused", "profile changed"])(
    "handles stale %s after " + failure,
    async (result) => {
      const { send, calls, refusals, profile, expire } = await connected();
      if (failure === "catalog-read") expire();
      refusals.push(failure);
      if (result === "refused") refusals.push(failure);
      if (result === "profile changed")
        profile
          .mockResolvedValueOnce(
            Response.json({ data: { currentSession: { profileID: "local" } } }),
          )
          .mockResolvedValueOnce(
            Response.json({ data: { currentSession: { profileID: "other" } } }),
          );
      const status = await send(catalog);
      expect(refusals).toEqual([]);
      expect(profile).toHaveBeenCalledTimes(2);
      if (result === "profile changed") {
        expect(status).toBe(403);
        expect(calls).toEqual([failure]);
        return;
      }
      const leaseFailed = result === "refused" && failure === "catalog-read";
      expect(status).toBe(result === "success" ? 200 : leaseFailed ? 503 : 403);
      expect(calls).toEqual([
        failure,
        "circle-hello",
        "catalog-read",
        ...(leaseFailed ? [] : [catalog]),
      ]);
    },
  );
}

it.each(["play", "stop"])("never replays a refused %s", async (op) => {
  const { send, calls, refusals, profile } = await connected();
  const path = "/circles/" + op + "/item";
  refusals.push(path);
  expect(await send(path)).toBe(403);
  expect(refusals).toEqual([]);
  expect(calls.filter((call) => call === path)).toHaveLength(1);
  expect(calls).not.toContain("circle-hello");
  expect(profile).toHaveBeenCalledTimes(1);
});

it.each(["play", "stop"])(
  "does not reconnect or send %s after failed authorization",
  async (op) => {
    const { send, calls, refusals, profile, expire } = await connected();
    expire();
    const failure = op === "play" ? "playback-authorize" : "catalog-read";
    refusals.push(failure);
    expect(await send("/circles/" + op + "/item")).toBe(503);
    expect(refusals).toEqual([]);
    // A play refusal also probes catalog access to distinguish a lost session.
    expect(calls).toEqual(op === "play" ? [failure, "catalog-read"] : [failure]);
    expect(profile).toHaveBeenCalledTimes(1);
  },
);
