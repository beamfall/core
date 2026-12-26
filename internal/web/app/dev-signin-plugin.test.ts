// @vitest-environment node
import { readFileSync } from "node:fs";
import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import type { AddressInfo } from "node:net";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  adminPassword,
  coreAdminSignIn,
  coreCheckSession,
  coreRenewSession,
  coreSetupRequired,
  type DevSignInOptions,
  devSignIn,
  isLocalPageLoad,
  isLoopbackBind,
  isLoopbackHost,
  type SignInResult,
} from "./dev-signin-plugin";
import viteConfig from "./vite.config";

type Middleware = (req: IncomingMessage, res: ServerResponse, next: () => void) => void;

const CORE = "http://127.0.0.1:18801";
const SIGNED_IN: SignInResult = {
  status: 201,
  cookies: [
    "beamfall_session=s; Path=/; HttpOnly; SameSite=Strict",
    "beamfall_device=d; Path=/; HttpOnly",
  ],
};

function browserRequest(
  overrides: Partial<{ url: string; method: string; remote: string }> = {},
  headers = {},
) {
  return {
    method: overrides.method ?? "GET",
    url: overrides.url ?? "/web/",
    socket: { remoteAddress: overrides.remote ?? "127.0.0.1" },
    headers: {
      host: "beamfall.localhost:5193",
      accept: "text/html,application/xhtml+xml",
      "sec-fetch-dest": "document",
      "sec-fetch-site": "none",
      ...headers,
    },
  } as unknown as IncomingMessage;
}

function fakeResponse() {
  const headers = new Map<string, unknown>();
  return {
    headers,
    res: {
      getHeader: (name: string) => headers.get(name),
      setHeader: (name: string, value: unknown) => headers.set(name, value),
    } as unknown as ServerResponse,
  };
}

/** Runs the plugin's configureServer against a stub Vite server. */
function install(
  options: DevSignInOptions,
  server: {
    host?: string | boolean;
    proxy?: Record<string, unknown>;
    base?: string;
    middlewareMode?: boolean;
  } = {},
) {
  const middlewares: Middleware[] = [];
  const log = vi.fn();
  const core = { setupRequired: async () => false, ...options.core };
  const plugin = devSignIn({ log, ...options, core });
  const hook = plugin.configureServer as (server: unknown) => void;
  hook({
    config: {
      base: server.base ?? "/web/",
      server: {
        host: server.host,
        middlewareMode: server.middlewareMode,
        proxy: server.proxy ?? { "/api": { target: CORE } },
      },
      logger: { warn: log },
    },
    middlewares: { use: (fn: Middleware) => middlewares.push(fn) },
  });
  return { middleware: middlewares[0], log };
}

async function run(middleware: Middleware, req: IncomingMessage) {
  const { res, headers } = fakeResponse();
  await new Promise<void>((resolve) => middleware(req, res, resolve));
  return headers;
}

describe("devSignIn plugin scope", () => {
  it("applies only to the dev server, never to a production build", () => {
    expect(devSignIn().apply).toBe("serve");
  });

  it("stays off when the dev server listens beyond loopback", () => {
    for (const host of [true, "0.0.0.0", "::", "192.168.1.20", "example.com"]) {
      const signIn = vi.fn();
      const { middleware, log } = install({ env: {}, core: { signIn } }, { host });
      expect(middleware).toBeUndefined();
      expect(log).toHaveBeenCalledWith(expect.stringContaining("beyond loopback"));
    }
  });

  it("stays off in middleware mode, where Vite does not own the listener (Storybook)", () => {
    expect(install({ env: {} }, { middlewareMode: true }).middleware).toBeUndefined();
  });

  it("stays off when the /api proxy target is not a loopback Core", () => {
    for (const target of [
      "http://192.168.4.3:8801",
      "https://beamfall.example.com",
      "https://127.0.0.1:8443",
      "http://beamfall.localhost:8801",
      "not a url",
    ]) {
      const { middleware } = install({ env: {} }, { proxy: { "/api": target } });
      expect(middleware, target).toBeUndefined();
    }
    expect(install({ env: {} }, { proxy: {} }).middleware).toBeUndefined();
    expect(
      install({ env: {} }, { proxy: { "/api": "http://localhost:8090" } }).middleware,
    ).toBeDefined();
  });

  it("stays off when BEAMFALL_DEV_SIGNIN=0", () => {
    expect(install({ env: { BEAMFALL_DEV_SIGNIN: "0" } }).middleware).toBeUndefined();
  });

  it("accepts Vite's default and explicit loopback binds", () => {
    for (const host of [undefined, false, "localhost", "127.0.0.1", "::1"]) {
      expect(isLoopbackBind(host)).toBe(true);
    }
    // *.localhost binds go through the OS resolver: not trusted for the bind.
    expect(isLoopbackBind("beamfall.localhost")).toBe(false);
    expect(isLoopbackHost("beamfall.localhost")).toBe(true);
    expect(isLoopbackHost("[::1]")).toBe(true);
    expect(isLoopbackHost("127.0.0.1.nip.io")).toBe(false);
    expect(isLoopbackHost("localhost.example.com")).toBe(false);
  });
});

describe("devSignIn requests", () => {
  it("signs a direct page load in and relays Core's cookies", async () => {
    const signIn = vi.fn(async () => SIGNED_IN);
    const renew = vi.fn();
    const { middleware } = install({
      env: { BEAMFALL_DEV_ADMIN_PASSWORD: "pw" },
      core: { signIn, renew },
    });
    const headers = await run(middleware, browserRequest());
    expect(signIn).toHaveBeenCalledWith(new URL(CORE), "beamfall.localhost:5193", "pw", undefined);
    expect(renew).not.toHaveBeenCalled();
    expect(headers.get("set-cookie")).toEqual(SIGNED_IN.cookies);
  });

  it("renews a device this Core knows instead of signing in again", async () => {
    const renewed = { status: 200, cookies: ["beamfall_session=r; Path=/; HttpOnly"] };
    const signIn = vi.fn();
    const renew = vi.fn(async () => renewed);
    const { middleware } = install({ env: {}, core: { signIn, renew } });
    const cookie = "beamfall_device=d; beamfall_device_secret=s";
    const headers = await run(middleware, browserRequest({}, { cookie }));
    expect(renew).toHaveBeenCalledWith(new URL(CORE), "beamfall.localhost:5193", cookie);
    expect(signIn).not.toHaveBeenCalled();
    expect(headers.get("set-cookie")).toEqual(renewed.cookies);
  });

  it("replaces a device cookie this Core refuses (another Core on the same host)", async () => {
    const signIn = vi.fn(async () => SIGNED_IN);
    const renew = vi.fn(async () => ({ status: 401, cookies: [] }));
    const { middleware } = install({ env: {}, core: { signIn, renew } });
    const headers = await run(middleware, browserRequest({}, { cookie: "beamfall_device=other" }));
    expect(signIn).toHaveBeenCalledTimes(1);
    expect(headers.get("set-cookie")).toEqual(SIGNED_IN.cookies);
  });

  it("leaves a throttled or failed renewal to the app", async () => {
    for (const renew of [
      vi.fn(async () => ({ status: 429, cookies: [] })),
      vi.fn(async () => ({ status: 500, cookies: [] })),
      vi.fn(async () => Promise.reject(new Error("ECONNREFUSED"))),
    ]) {
      const signIn = vi.fn();
      const { middleware } = install({ env: {}, core: { signIn, renew } });
      const headers = await run(middleware, browserRequest({}, { cookie: "beamfall_device=d" }));
      expect(signIn).not.toHaveBeenCalled();
      expect(headers.get("set-cookie")).toBeUndefined();
    }
  });

  it("keeps a session this Core still accepts, so Reveal and Admin Session survive a reload", async () => {
    const signIn = vi.fn();
    const renew = vi.fn();
    const checkSession = vi.fn(async () => 200);
    const { middleware } = install({ env: {}, core: { signIn, renew, checkSession } });
    const cookie = "beamfall_session=s; beamfall_device=d; beamfall_device_secret=x";
    const headers = await run(middleware, browserRequest({}, { cookie }));
    expect(checkSession).toHaveBeenCalledWith(new URL(CORE), "beamfall.localhost:5193", cookie);
    expect(renew).not.toHaveBeenCalled();
    expect(signIn).not.toHaveBeenCalled();
    expect(headers.get("set-cookie")).toBeUndefined();
  });

  it("renews only after Core refuses the current session", async () => {
    const renewed = { status: 200, cookies: ["beamfall_session=r; Path=/; HttpOnly"] };
    const renew = vi.fn(async () => renewed);
    const checkSession = vi.fn(async () => 401);
    const { middleware } = install({ env: {}, core: { signIn: vi.fn(), renew, checkSession } });
    const cookie = "beamfall_session=old; beamfall_device=d";
    const headers = await run(middleware, browserRequest({}, { cookie }));
    expect(renew).toHaveBeenCalledTimes(1);
    expect(headers.get("set-cookie")).toEqual(renewed.cookies);
  });

  it("leaves the request alone when the session check fails for another reason", async () => {
    for (const checkSession of [
      vi.fn(async () => 500),
      vi.fn(async () => 403),
      vi.fn(async () => Promise.reject(new Error("ECONNREFUSED"))),
    ]) {
      const signIn = vi.fn();
      const renew = vi.fn();
      const { middleware } = install({ env: {}, core: { signIn, renew, checkSession } });
      const cookie = "beamfall_session=s; beamfall_device=d";
      const headers = await run(middleware, browserRequest({}, { cookie }));
      expect(renew).not.toHaveBeenCalled();
      expect(signIn).not.toHaveBeenCalled();
      expect(headers.get("set-cookie")).toBeUndefined();
    }
  });

  it("shares one sign-in between page loads that arrive together", async () => {
    let release: (result: SignInResult) => void = () => {};
    const signIn = vi.fn(
      () =>
        new Promise<SignInResult>((resolve) => {
          release = resolve;
        }),
    );
    const { middleware } = install({ env: {}, core: { signIn } });
    const loads = [run(middleware, browserRequest()), run(middleware, browserRequest())];
    await vi.waitFor(() => expect(signIn).toHaveBeenCalled());
    release(SIGNED_IN);
    const [first, second] = await Promise.all(loads);
    expect(signIn).toHaveBeenCalledTimes(1);
    expect(first.get("set-cookie")).toEqual(SIGNED_IN.cookies);
    expect(second.get("set-cookie")).toEqual(SIGNED_IN.cookies);
  });

  it("makes no sign-in call for anything but a local browser page load without a device", () => {
    const refused: [string, IncomingMessage][] = [
      ["LAN socket", browserRequest({ remote: "192.168.1.20" })],
      ["public socket", browserRequest({ remote: "203.0.113.9" })],
      ["public IPv6 socket", browserRequest({ remote: "2001:db8::1" })],
      ["rebound Host", browserRequest({}, { host: "attacker.example:5193" })],
      ["IP-mapped public Host", browserRequest({}, { host: "127.0.0.1.nip.io:5193" })],
      ["forwarded", browserRequest({}, { "x-forwarded-for": "203.0.113.9" })],
      ["Forwarded", browserRequest({}, { forwarded: "for=203.0.113.9" })],
      ["via proxy", browserRequest({}, { via: "1.1 proxy" })],
      ["X-Forwarded-Proto alone", browserRequest({}, { "x-forwarded-proto": "https" })],
      ["X-Forwarded-Port alone", browserRequest({}, { "x-forwarded-port": "443" })],
      ["X-Forwarded-Host alone", browserRequest({}, { "x-forwarded-host": "dev.example.com" })],
      ["another X-Forwarded-* header", browserRequest({}, { "x-forwarded-server": "edge" })],
      ["X-Real-IP alone", browserRequest({}, { "x-real-ip": "203.0.113.9" })],
      ["cross-site navigation", browserRequest({}, { "sec-fetch-site": "cross-site" })],
      ["same-site navigation", browserRequest({}, { "sec-fetch-site": "same-site" })],
      ["foreign Origin", browserRequest({}, { origin: "http://attacker.example" })],
      ["subresource", browserRequest({}, { "sec-fetch-dest": "script" })],
      ["API call", browserRequest({ url: "/api/graphql" })],
      ["outside base", browserRequest({ url: "/health" })],
      ["base without its slash", browserRequest({ url: "/web" })],
      ["POST", browserRequest({ method: "POST" })],
    ];
    for (const [why, req] of refused) {
      expect(isLocalPageLoad(req, "/web/"), why).toBe(false);
    }
    expect(isLocalPageLoad(browserRequest({ remote: "::ffff:127.0.0.1" }), "/web/")).toBe(true);
    expect(
      isLocalPageLoad(browserRequest({}, { origin: "http://beamfall.localhost:5193" }), "/web/"),
    ).toBe(true);
    const noFetchMetadata = browserRequest({ url: "/web/library" });
    delete noFetchMetadata.headers["sec-fetch-dest"];
    delete noFetchMetadata.headers["sec-fetch-site"];
    expect(isLocalPageLoad(noFetchMetadata, "/web/")).toBe(true);
    noFetchMetadata.headers.accept = "*/*";
    expect(isLocalPageLoad(noFetchMetadata, "/web/")).toBe(false);
  });

  it("stops after one refusal so it never feeds Core's throttle", async () => {
    const signIn = vi.fn(async () => ({ status: 401, cookies: [] }));
    const { middleware, log } = install({ env: {}, core: { signIn } });
    expect((await run(middleware, browserRequest())).get("set-cookie")).toBeUndefined();
    await run(middleware, browserRequest());
    expect(signIn).toHaveBeenCalledTimes(1);
    expect(log).toHaveBeenCalledWith(expect.stringContaining("HTTP 401"));
  });

  it("sends no password while Core needs setup, then signs in without a restart", async () => {
    const setupRequired = vi
      .fn<() => Promise<boolean>>()
      .mockResolvedValueOnce(true)
      .mockResolvedValueOnce(false);
    const signIn = vi.fn(async () => SIGNED_IN);
    const readFile = vi.fn(() => "written-during-setup\n");
    const { middleware } = install({
      env: { BEAMFALL_DEV_ADMIN_PASSWORD_FILE: "/created-later" },
      readFile,
      core: { setupRequired, signIn },
    });
    expect((await run(middleware, browserRequest())).get("set-cookie")).toBeUndefined();
    expect(readFile).not.toHaveBeenCalled();
    expect(signIn).not.toHaveBeenCalled();
    expect((await run(middleware, browserRequest())).get("set-cookie")).toEqual(SIGNED_IN.cookies);
  });

  it("signs in when Core's setup state cannot be read", async () => {
    const setupRequired = vi.fn(async () => Promise.reject(new Error("HTTP 500")));
    const signIn = vi.fn(async () => SIGNED_IN);
    const { middleware } = install({ env: {}, core: { setupRequired, signIn } });
    expect((await run(middleware, browserRequest())).get("set-cookie")).toEqual(SIGNED_IN.cookies);
  });

  it("keeps trying when Core is down or failing, since that costs no sign-in attempt", async () => {
    const signIn = vi
      .fn<() => Promise<SignInResult>>()
      .mockRejectedValueOnce(new Error("ECONNREFUSED"))
      .mockResolvedValueOnce({ status: 503, cookies: [] })
      .mockResolvedValueOnce(SIGNED_IN);
    const { middleware } = install({ env: {}, core: { signIn } });
    await run(middleware, browserRequest());
    await run(middleware, browserRequest());
    expect((await run(middleware, browserRequest())).get("set-cookie")).toEqual(SIGNED_IN.cookies);
  });

  it("stops when the password file cannot be read", async () => {
    const signIn = vi.fn();
    const { middleware, log } = install({
      env: { BEAMFALL_DEV_ADMIN_PASSWORD_FILE: "/missing" },
      readFile: () => {
        throw new Error("ENOENT");
      },
      core: { signIn },
    });
    await run(middleware, browserRequest());
    await run(middleware, browserRequest());
    expect(signIn).not.toHaveBeenCalled();
    expect(log).toHaveBeenCalledTimes(1);
  });

  it("reads the password file before the variables and falls back to make dev-run's default", () => {
    const readFile = vi.fn(() => "from-file\n");
    expect(
      adminPassword(
        { BEAMFALL_DEV_ADMIN_PASSWORD_FILE: "/p", BEAMFALL_DEV_ADMIN_PASSWORD: "x" },
        readFile,
      ),
    ).toBe("from-file");
    expect(adminPassword({ BEAMFALL_DEV_ADMIN_PASSWORD: "x" }, readFile)).toBe("x");
    readFile.mockReturnValue("{BEAMFALL_ADMIN_PASSWORD:=dev-default}");
    expect(adminPassword({}, readFile)).toBe("dev-default");
  });

  it("finds the default in Core's own Makefile, matching .env.example", () => {
    const read = (path: string | URL) => readFileSync(path, "utf8");
    const example = read(new URL("../../../.env.example", import.meta.url));
    expect(example.split("\n")).toContain(`BEAMFALL_ADMIN_PASSWORD=${adminPassword({}, read)}`);
  });

  it("stops when the Makefile sets no default", async () => {
    const signIn = vi.fn();
    const { middleware, log } = install({ env: {}, readFile: () => "dev-run:", core: { signIn } });
    await run(middleware, browserRequest());
    await run(middleware, browserRequest());
    expect(signIn).not.toHaveBeenCalled();
    expect(log).toHaveBeenCalledTimes(1);
  });
});

describe("dev proxy", () => {
  // Core allows a request with an Origin only when it matches Host. Vite's string
  // shorthand rewrites Host, so every API write from the signed-in app would fail.
  it.each(["/api", "/health"])("keeps the browser's Host on %s", (path) => {
    expect(viteConfig.server?.proxy?.[path]).toMatchObject({ changeOrigin: false });
  });
});

describe("Core calls", () => {
  let core: ReturnType<typeof createServer> | undefined;
  afterEach(() => core?.close());

  it("reads Core's public setup state and rejects an error answer", async () => {
    const answers = [
      { status: 200, body: '{"required":true}' },
      { status: 200, body: '{"required":false}' },
      { status: 500, body: "{}" },
    ];
    const seen: string[] = [];
    core = createServer((req, res) => {
      seen.push(`${req.method} ${req.url}`);
      const answer = answers.shift();
      res.writeHead(answer?.status ?? 500);
      res.end(answer?.body);
    });
    await new Promise<void>((resolve) => core?.listen(0, "127.0.0.1", resolve));
    const target = new URL(`http://127.0.0.1:${(core.address() as AddressInfo).port}`);
    expect(await coreSetupRequired(target)).toBe(true);
    expect(await coreSetupRequired(target)).toBe(false);
    await expect(coreSetupRequired(target)).rejects.toThrow("HTTP 500");
    expect(seen).toEqual(Array(3).fill("GET /api/setup"));
  });

  it("posts Core's web admin sign-in with the browser Host and CSRF header", async () => {
    const seen: {
      method?: string;
      url?: string;
      headers?: IncomingMessage["headers"];
      body?: string;
    } = {};
    core = createServer((req, res) => {
      let body = "";
      req.on("data", (chunk) => {
        body += chunk;
      });
      req.on("end", () => {
        Object.assign(seen, { method: req.method, url: req.url, headers: req.headers, body });
        res.writeHead(201, { "Set-Cookie": SIGNED_IN.cookies });
        res.end("{}");
      });
    });
    await new Promise<void>((resolve) => core?.listen(0, "127.0.0.1", resolve));
    const { port } = core.address() as AddressInfo;
    const result = await coreAdminSignIn(
      new URL(`http://127.0.0.1:${port}`),
      "beamfall.localhost:5193",
      "pw",
      "fr-CA",
    );
    expect(result).toEqual(SIGNED_IN);
    expect(seen.method).toBe("POST");
    expect(seen.url).toBe("/api/web/admin-signin");
    expect(seen.headers?.host).toBe("beamfall.localhost:5193");
    expect(seen.headers?.["x-beamfall-csrf"]).toBe("1");
    expect(seen.headers?.["accept-language"]).toBe("fr-CA");
    expect(seen.headers?.["x-forwarded-for"]).toBeUndefined();
    expect(JSON.parse(seen.body ?? "")).toEqual({ password: "pw", deviceName: "Local dev server" });
  });

  it("posts Core's session renewal with the browser's cookies, Host and CSRF header", async () => {
    const seen: { url?: string; headers?: IncomingMessage["headers"] } = {};
    core = createServer((req, res) => {
      Object.assign(seen, { url: req.url, headers: req.headers });
      req.resume();
      req.on("end", () => {
        res.writeHead(401);
        res.end();
      });
    });
    await new Promise<void>((resolve) => core?.listen(0, "127.0.0.1", resolve));
    const { port } = core.address() as AddressInfo;
    const cookie = "beamfall_device=d; beamfall_device_secret=s";
    const result = await coreRenewSession(
      new URL(`http://127.0.0.1:${port}`),
      "localhost:5193",
      cookie,
    );
    expect(result).toEqual({ status: 401, cookies: [] });
    expect(seen.url).toBe("/api/web/session/renew");
    expect(seen.headers?.cookie).toBe(cookie);
    expect(seen.headers?.host).toBe("localhost:5193");
    expect(seen.headers?.["x-beamfall-csrf"]).toBe("1");
  });

  it("reads Core's current session with the browser's cookies, Host and CSRF header", async () => {
    const seen: { url?: string; headers?: IncomingMessage["headers"]; body?: string } = {};
    core = createServer((req, res) => {
      let body = "";
      req.on("data", (chunk) => {
        body += chunk;
      });
      req.on("end", () => {
        Object.assign(seen, { url: req.url, headers: req.headers, body });
        res.writeHead(401);
        res.end();
      });
    });
    await new Promise<void>((resolve) => core?.listen(0, "127.0.0.1", resolve));
    const { port } = core.address() as AddressInfo;
    const cookie = "beamfall_session=s; beamfall_device=d";
    const status = await coreCheckSession(
      new URL(`http://127.0.0.1:${port}`),
      "localhost:5193",
      cookie,
    );
    expect(status).toBe(401);
    expect(seen.url).toBe("/api/graphql");
    expect(seen.headers?.cookie).toBe(cookie);
    expect(seen.headers?.host).toBe("localhost:5193");
    expect(seen.headers?.["x-beamfall-csrf"]).toBe("1");
    expect(JSON.parse(seen.body ?? "")).toEqual({ query: "{ currentSession { id } }" });
  });
});
