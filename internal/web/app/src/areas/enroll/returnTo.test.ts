import { expect, it } from "vitest";
import { afterEnrollURL, enrollLinkAt, enrollPathFor, enrollReturnPath } from "./returnTo";

// The QR route survives enrollment; nothing else, and never another origin.

it("carries only the QR route", () => {
  expect(enrollReturnPath("/play-on", "?display=h1")).toBe("/play-on?display=h1");
  expect(enrollReturnPath("/mydata", "")).toBeNull();
});

it("lands on the QR route after enrolling and refuses anything else", () => {
  const base = import.meta.env.BASE_URL;
  const root = base.replace(/\/$/, "");
  expect(afterEnrollURL("?next=%2Fplay-on%3Fdisplay%3Dh1")).toBe(`${root}/play-on?display=h1`);
  expect(afterEnrollURL("")).toBe(base);
  expect(afterEnrollURL("?next=%2F%2Fevil.example%2Fplay-on")).toBe(base);
  expect(afterEnrollURL("?next=https%3A%2F%2Fevil.example")).toBe(base);
  expect(afterEnrollURL("?next=%2Fsettings")).toBe(base);
});

// CORE-3710: a TV's sign-in QR opens /console/access?code=<code>. A phone that
// has not signed in yet comes back to that approval, and only with a bare code.
it("carries the TV sign-in QR route and nothing near it", () => {
  expect(enrollReturnPath("/console/access", "?code=ABCD2345")).toBe(
    "/console/access?code=ABCD2345",
  );
  expect(enrollPathFor("/console/access", "?code=ABCD2345")).toBe(
    "/enroll?next=%2Fconsole%2Faccess%3Fcode%3DABCD2345",
  );
  expect(enrollReturnPath("/console/access", "")).toBeNull();
  expect(enrollReturnPath("/console/access", "?code=ABCD2345&role=manager")).toBeNull();
  expect(enrollReturnPath("/console/access", "?code=%2F%2Fevil.example")).toBeNull();
  expect(enrollReturnPath("/console/devices", "?code=ABCD2345")).toBeNull();
  expect(enrollPathFor("/mydata", "")).toBe("/enroll");

  const root = import.meta.env.BASE_URL.replace(/\/$/, "");
  expect(afterEnrollURL("?next=%2Fconsole%2Faccess%3Fcode%3DABCD2345")).toBe(
    `${root}/console/access?code=ABCD2345`,
  );
  expect(afterEnrollURL("?next=%2Fconsole%2Fapi-keys")).toBe(import.meta.env.BASE_URL);
  expect(afterEnrollURL("?next=%2Fconsole%2Faccess%3Fcode%3DABCD2345%23x")).toBe(
    import.meta.env.BASE_URL,
  );
});

it("carries a validated next onto the LAN address's /enroll, and nothing else (CORE-3404)", () => {
  const lan = "http://192.168.1.10:8800/web/";
  const next = encodeURIComponent("/play-on?display=h1");
  expect(enrollLinkAt(lan, `?next=${next}`)).toBe(`${lan}enroll?next=${next}`);
  expect(enrollLinkAt(lan, "")).toBe(lan);
  expect(enrollLinkAt(lan, `?next=${encodeURIComponent("https://evil.example/")}`)).toBe(lan);
});

it.each([
  "/watch/media-sha256-0123456789abcdef0?t=83",
  "/watch/media-alpha?t=0",
  "/n/library-local",
])("returns to %s after pairing", (path) => {
  const [route, query] = path.split("?");
  const gate = enrollPathFor(route ?? "", query ? "?" + query : "");
  expect(afterEnrollURL(gate.slice(gate.indexOf("?")))).toBe(
    import.meta.env.BASE_URL + path.slice(1),
  );
});
it.each([
  "/watch/..",
  "/watch/%2e%2e",
  "/watch/%252f",
  "/watch/token?t=-1",
  "/watch/id?t=1&secret=x",
  "/n/x?foo=1",
  "/watch/a/b",
  "/watch/a#x",
  "/watch/%5c",
  "/watch/%0a",
])("refuses %s as a return path", (path) => {
  expect(afterEnrollURL("?next=" + encodeURIComponent(path))).toBe(import.meta.env.BASE_URL);
});
