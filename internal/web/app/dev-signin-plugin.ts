import { readFileSync } from "node:fs";
import type { IncomingMessage, ServerResponse } from "node:http";
import { request } from "node:http";
import { isIP } from "node:net";
import { fileURLToPath } from "node:url";
import type { Plugin, ProxyOptions } from "vite";

// beamfall-dev-signin (CORE-4965): opens a local `vite` dev server signed in,
// so a developer never lands on /web/enroll.
//
// It holds no credential of its own and adds nothing to Core. On a top-level
// page load that carries no device cookie, it calls the proxied Core's
// ordinary POST /api/web/admin-signin with an admin password the developer
// already holds, and relays Core's own HttpOnly, SameSite=Strict cookies to the
// browser. Core then applies its usual throttle, Strict-mode refusal, activity
// record and plain-HTTP rules, and the browser gets its own revocable Manager
// Device on the owner Profile, exactly as if the admin password were typed.
//
// Trust boundary: only this machine. `apply: "serve"` keeps it out of every
// production bundle. It refuses to run unless the dev server listens on
// loopback and the /api proxy target is a loopback Core, so the password never
// leaves the machine. Each request must come from a loopback socket, name a
// loopback Host (so a DNS-rebound public page cannot collect the cookie), carry
// no forwarding headers and be a same-origin or direct navigation.
//
// The password comes from BEAMFALL_DEV_ADMIN_PASSWORD_FILE, then
// BEAMFALL_DEV_ADMIN_PASSWORD, then `make dev-run`'s default, read
// from the Makefile so there is one copy. BEAMFALL_DEV_SIGNIN=0 turns it off.

/** Core's Makefile, whose dev-run recipe sets the default admin password. */
const MAKEFILE = fileURLToPath(new URL("../../../Makefile", import.meta.url));
const DEVICE_COOKIE = "beamfall_device";
const SESSION_COOKIE = "beamfall_session";
const DEVICE_NAME = "Local dev server";
const TIMEOUT_MS = 10_000;

type Env = Record<string, string | undefined>;

export type SignInResult = { status: number; cookies: string[] };

/** Calls to the proxied Core; replaced in tests. */
export type CoreCalls = {
  /** Reads GET /api/setup: true while the Core has no owner to sign in as. */
  setupRequired: (target: URL) => Promise<boolean>;
  /** POST /api/web/admin-signin with the admin password. */
  signIn: (target: URL, host: string, password: string, language?: string) => Promise<SignInResult>;
  /** POST /api/web/session/renew with the browser's own cookies. */
  renew: (target: URL, host: string, cookie: string) => Promise<SignInResult>;
  /** Reads the browser's current session; resolves with the HTTP status. */
  checkSession: (target: URL, host: string, cookie: string) => Promise<number>;
};

export type DevSignInOptions = {
  env?: Env;
  readFile?: (path: string) => string;
  core?: Partial<CoreCalls>;
  log?: (message: string) => void;
};

export function devSignIn(options: DevSignInOptions = {}): Plugin {
  const env = options.env ?? process.env;
  const readFile = options.readFile ?? ((path: string) => readFileSync(path, "utf8"));
  const setupRequired = options.core?.setupRequired ?? coreSetupRequired;
  const signIn = options.core?.signIn ?? coreAdminSignIn;
  const renew = options.core?.renew ?? coreRenewSession;
  const checkSession = options.core?.checkSession ?? coreCheckSession;
  return {
    name: "beamfall-dev-signin",
    apply: "serve",
    configureServer(server) {
      const log = options.log ?? ((message: string) => server.config.logger.warn(message));
      if (env.BEAMFALL_DEV_SIGNIN === "0") return;
      const target = proxyTarget(server.config.server.proxy?.["/api"]);
      if (!target || target.protocol !== "http:" || !isLoopbackLiteral(target.hostname)) {
        log("[dev-signin] off: the /api proxy target is not a plain-HTTP loopback Core.");
        return;
      }
      // In middleware mode (Storybook, custom servers) Vite does not own the
      // listener, so its host setting says nothing about who can connect.
      if (server.config.server.middlewareMode || !isLoopbackBind(server.config.server.host)) {
        log("[dev-signin] off: the dev server may listen beyond loopback.");
        return;
      }
      const base = server.config.base || "/";
      let stopped = false;
      // Page loads that arrive together (restored tabs) share one sign-in, so
      // a refusal costs Core's throttle one attempt and success one Device.
      let pending: Promise<SignInResult | undefined> | undefined;

      // Resolves with undefined when there is no sign-in to make. While Core
      // still needs first-run setup it would answer 401, which is not a refusal
      // of this password, so the password is not even read and the plugin stays on.
      const adminSignIn = (host: string, language?: string): Promise<SignInResult | undefined> => {
        if (pending) return pending;
        pending = setupRequired(target)
          .catch(() => false)
          .then((required) => {
            if (required) return undefined;
            let password: string;
            try {
              password = adminPassword(env, readFile);
            } catch (error) {
              stopped = true;
              log(`[dev-signin] off: no admin password (${(error as Error).message}).`);
              return undefined;
            }
            return signIn(target, host, password, language);
          })
          .finally(() => {
            pending = undefined;
          });
        return pending;
      };

      server.middlewares.use((req, res, next) => {
        if (stopped || !isLocalPageLoad(req, base)) return next();
        const host = req.headers.host as string;
        const cookie = header(req, "cookie") ?? "";
        const signInFresh = () => {
          // A refusal may have landed while this load was renewing.
          if (stopped) return next();
          adminSignIn(host, header(req, "accept-language")).then(
            (result) => {
              if (!result) return next();
              if (result.status === 201 && result.cookies.length > 0) {
                appendCookies(res, result.cookies);
              } else if (result.status >= 400 && result.status < 500) {
                // One refusal is enough: retrying would only feed Core's
                // sign-in throttle and lockout.
                stopped = true;
                log(
                  `[dev-signin] off: Core refused the admin sign-in (HTTP ${result.status}). ` +
                    "Set BEAMFALL_DEV_ADMIN_PASSWORD_FILE to the Core's admin password, or sign in by hand.",
                );
              } else {
                log(`[dev-signin] Core admin sign-in answered HTTP ${result.status}; will retry.`);
              }
              next();
            },
            (error: Error) => {
              log(`[dev-signin] Core sign-in failed: ${error.message}`);
              next();
            },
          );
        };
        if (!hasCookie(cookie, DEVICE_COOKIE)) return signInFresh();
        // Browsers share cookies across ports, so a device cookie may belong to
        // another Core on this host. Ask this Core: a device it knows is renewed
        // as the app itself would; one it refuses is replaced with a fresh
        // sign-in. Anything else (throttle, Core down) is left to the app.
        const renewOrReplace = () =>
          renew(target, host, cookie).then(
            (result) => {
              if (result.status === 200 && result.cookies.length > 0) {
                appendCookies(res, result.cookies);
                return next();
              }
              if (result.status === 401) return signInFresh();
              next();
            },
            (error: Error) => {
              log(`[dev-signin] Core session renewal failed: ${error.message}`);
              next();
            },
          );
        if (!hasCookie(cookie, SESSION_COOKIE)) return renewOrReplace();
        // A renewal replaces the session with a locked one, so a session this
        // Core still accepts is kept, with its Reveal and Admin Session state.
        checkSession(target, host, cookie).then(
          (status) => (status === 401 ? renewOrReplace() : next()),
          (error: Error) => {
            log(`[dev-signin] Core session check failed: ${error.message}`);
            next();
          },
        );
      });
    },
  };
}

/** Reports whether this request is a direct local browser page load of the app. */
export function isLocalPageLoad(req: IncomingMessage, base: string): boolean {
  if (req.method !== "GET" || !req.url) return false;
  if (!req.url.split("?")[0].startsWith(base)) return false;
  if (!isLoopbackAddress(req.socket.remoteAddress)) return false;
  if (Object.keys(req.headers).some(isForwardingHeader)) return false;
  const host = req.headers.host;
  if (!host || !isLoopbackHost(hostnameOf(host))) return false;
  const origin = header(req, "origin");
  if (origin !== undefined && origin !== `http://${host}`) return false;
  const site = header(req, "sec-fetch-site");
  if (site !== undefined && site !== "none" && site !== "same-origin") return false;
  const dest = header(req, "sec-fetch-dest");
  return dest !== undefined
    ? dest === "document"
    : (header(req, "accept") ?? "").includes("text/html");
}

/** Any trace of a proxy, whichever subset of headers it sends (Node lowercases names). */
function isForwardingHeader(name: string): boolean {
  return (
    name.startsWith("x-forwarded-") ||
    name === "forwarded" ||
    name === "x-real-ip" ||
    name === "via"
  );
}

export function adminPassword(env: Env, readFile: (path: string) => string): string {
  const file = env.BEAMFALL_DEV_ADMIN_PASSWORD_FILE?.trim();
  if (file) return readFile(file).trim();
  return env.BEAMFALL_DEV_ADMIN_PASSWORD || devRunDefault(readFile(MAKEFILE));
}

/** The BEAMFALL_ADMIN_PASSWORD default (`:=`) in the dev-run recipe. */
function devRunDefault(makefile: string): string {
  const value = /\{BEAMFALL_ADMIN_PASSWORD:=([^}\s]+)\}/.exec(makefile)?.[1];
  if (!value) throw new Error("the Makefile's dev-run recipe sets no default");
  return value;
}

export function proxyTarget(entry: string | ProxyOptions | undefined): URL | undefined {
  const raw = typeof entry === "string" ? entry : entry?.target;
  if (typeof raw !== "string") return undefined;
  try {
    const url = new URL(raw);
    return url.protocol === "http:" || url.protocol === "https:" ? url : undefined;
  } catch {
    return undefined;
  }
}

/** Vite's default host (undefined) is "localhost"; true means every interface. */
export function isLoopbackBind(host: string | boolean | undefined): boolean {
  if (host === undefined || host === false) return true;
  if (host === true) return false;
  return isLoopbackLiteral(host);
}

/**
 * For addresses this machine resolves itself (the bind and the Core target):
 * plain "localhost" or a loopback IP. Other *.localhost names go through the
 * OS resolver, which does not always map them to loopback.
 */
export function isLoopbackLiteral(hostname: string): boolean {
  const host = hostname.toLowerCase().replace(/^\[|\]$/g, "");
  return host === "localhost" || (isIP(host) !== 0 && isLoopbackAddress(host));
}

/** For a browser's Host header: the browser maps *.localhost to loopback itself. */
export function isLoopbackHost(hostname: string): boolean {
  const host = hostname
    .toLowerCase()
    .replace(/^\[|\]$/g, "")
    .replace(/\.$/, "");
  if (host === "localhost" || host.endsWith(".localhost")) return true;
  return isIP(host) !== 0 && isLoopbackAddress(host);
}

export function isLoopbackAddress(address: string | undefined): boolean {
  if (!address) return false;
  const ip = address.replace(/^::ffff:/i, "");
  return ip === "::1" || (isIP(ip) === 4 && ip.startsWith("127."));
}

function hostnameOf(host: string): string {
  if (host.startsWith("[")) return host.slice(0, host.indexOf("]") + 1);
  const colon = host.lastIndexOf(":");
  return colon >= 0 ? host.slice(0, colon) : host;
}

function header(req: IncomingMessage, name: string): string | undefined {
  const value = req.headers[name];
  return Array.isArray(value) ? value.join(", ") : value;
}

function hasCookie(cookieHeader: string | undefined, name: string): boolean {
  return (cookieHeader ?? "").split(";").some((part) => part.trim().startsWith(`${name}=`));
}

function appendCookies(res: ServerResponse, cookies: string[]) {
  const existing = res.getHeader("set-cookie");
  const prior =
    existing === undefined ? [] : Array.isArray(existing) ? existing : [String(existing)];
  res.setHeader("set-cookie", [...prior, ...cookies]);
}

/** Reads Core's public first-run setup state. */
export async function coreSetupRequired(target: URL): Promise<boolean> {
  const url = `${target.origin}${target.pathname.replace(/\/$/, "")}/api/setup`;
  const response = await fetch(url, {
    redirect: "error",
    signal: AbortSignal.timeout(TIMEOUT_MS),
  });
  if (!response.ok) throw new Error(`HTTP ${response.status}`);
  return ((await response.json()) as { required?: unknown }).required === true;
}

/**
 * POSTs the admin sign-in to Core with the browser's Host, as the dev proxy
 * does (changeOrigin: false), so Core sees the same origin the cookies serve.
 */
export function coreAdminSignIn(
  target: URL,
  host: string,
  password: string,
  language?: string,
): Promise<SignInResult> {
  return corePost(target, "/api/web/admin-signin", host, {
    body: JSON.stringify({ password, deviceName: DEVICE_NAME }),
    headers: language ? { "Accept-Language": language } : {},
  });
}

/** POSTs Core's device-credential session renewal with the browser's cookies. */
export function coreRenewSession(target: URL, host: string, cookie: string): Promise<SignInResult> {
  return corePost(target, "/api/web/session/renew", host, {
    body: "{}",
    headers: { Cookie: cookie },
  });
}

/** Reads Core's current session with the browser's cookies; resolves with the HTTP status. */
export async function coreCheckSession(target: URL, host: string, cookie: string): Promise<number> {
  const result = await corePost(target, "/api/graphql", host, {
    body: JSON.stringify({ query: "{ currentSession { id } }" }),
    headers: { Cookie: cookie },
  });
  return result.status;
}

function corePost(
  target: URL,
  path: string,
  host: string,
  { body, headers }: { body: string; headers: Record<string, string> },
): Promise<SignInResult> {
  if (target.protocol !== "http:") {
    return Promise.reject(new Error("only a plain-HTTP loopback Core is supported"));
  }
  return new Promise((resolve, reject) => {
    const req = request(
      {
        hostname: target.hostname.replace(/^\[|\]$/g, ""),
        port: target.port || 80,
        path: `${target.pathname.replace(/\/$/, "")}${path}`,
        method: "POST",
        timeout: TIMEOUT_MS,
        headers: {
          Host: host,
          "Content-Type": "application/json",
          "Content-Length": Buffer.byteLength(body),
          "X-Beamfall-Csrf": "1",
          ...headers,
        },
      },
      (response) => {
        response.resume();
        response.on("end", () =>
          resolve({
            status: response.statusCode ?? 0,
            cookies: response.headers["set-cookie"] ?? [],
          }),
        );
        response.on("error", reject);
      },
    );
    req.on("timeout", () => req.destroy(new Error("timed out")));
    req.on("error", reject);
    req.end(body);
  });
}
