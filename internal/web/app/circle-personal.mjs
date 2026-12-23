// Viewer-owned storage. The private directory is outside Vite's served root.
// Only the guest reads it. A profile document contains opaque content keys,
// never media titles, paths, credentials or owner URLs.
import { createHash, randomUUID } from "node:crypto";
import { readFileSync, renameSync, unlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const digest = (value) => createHash("sha256").update(value).digest("hex");
const validKey = /^[a-f0-9]{64}$/;
function valid(key, value) {
  switch (key) {
    case "favorite":
    case "hidden":
    case "watchlisted":
    case "watched":
      return typeof value === "boolean";
    case "rating":
      return Number.isInteger(value) && value >= 0 && value <= 10;
    case "lists":
      return (
        Array.isArray(value) &&
        value.length <= 64 &&
        value.every(
          (n) => typeof n === "string" && n.trim() === n && n.length > 0 && n.length <= 64,
        )
      );
    case "engagement":
      return (
        !!value &&
        Object.keys(value).length === 3 &&
        typeof value.completed === "boolean" &&
        Number.isSafeInteger(value.positionSeconds) &&
        Number.isSafeInteger(value.durationSeconds) &&
        value.positionSeconds >= 0 &&
        value.durationSeconds > 0 &&
        value.positionSeconds <= value.durationSeconds
      );
    default:
      return false;
  }
}
export function personalState(directory, session, input) {
  if (
    !session?.profileID ||
    typeof session.revealed !== "boolean" ||
    input.profile !== session.profileID ||
    input.revealed !== session.revealed
  )
    throw Error("Inactive profile");
  const scope = digest(JSON.stringify([session.profileID, session.revealed]));
  const path = join(directory, "personal-" + scope + ".json");
  let data = {};
  try {
    data = JSON.parse(readFileSync(path, "utf8"));
  } catch (e) {
    if (e.code !== "ENOENT") throw e;
  }
  if (!data || Array.isArray(data) || typeof data !== "object") throw Error("Invalid document");
  // Playlist names belong to this profile and reveal mode. Membership and
  // all other fields remain restricted to the requested keys.
  const result = (value) =>
    input.includeLists === true
      ? { value, lists: [...new Set(Object.values(data).flatMap((row) => row.lists ?? []))] }
      : value;
  if (Array.isArray(input.keys)) {
    if (
      input.keys.length > 256 ||
      !input.keys.every((k) => typeof k === "string" && validKey.test(k))
    )
      throw Error("Invalid keys");
    return result(input.keys.map((key) => data[key] ?? {}));
  }
  const { key, patch } = input;
  if (
    typeof key !== "string" ||
    !validKey.test(key) ||
    !patch ||
    !Object.keys(patch).length ||
    !Object.entries(patch).every(([k, v]) => valid(k, v))
  )
    throw Error("Invalid update");
  // No awaits between read and atomic replacement. Concurrent patches in the
  // preview process preserve independent fields from other tabs.
  data[key] = { ...data[key], ...patch };
  const temp = path + "." + randomUUID();
  try {
    writeFileSync(temp, JSON.stringify(data), { mode: 0o600, flag: "wx", flush: true });
    renameSync(temp, path);
  } catch (e) {
    try {
      unlinkSync(temp);
    } catch {}
    throw e;
  }
  return result(data[key]);
}

export async function servePersonal(req, res, { directory, origin, profile, session }) {
  if (
    req.method !== "POST" ||
    req.headers.host !== new URL(origin).host ||
    req.headers.origin !== origin ||
    req.headers["x-beamfall-csrf"] !== "1" ||
    !req.headers.cookie ||
    req.headers["content-type"] !== "application/json" ||
    (req.headers["sec-fetch-site"] && req.headers["sec-fetch-site"] !== "same-origin")
  )
    throw Error("Invalid origin");
  let length = 0;
  const chunks = [];
  for await (const chunk of req) {
    length += chunk.length;
    if (length > 32768) throw Error("Oversized request");
    chunks.push(chunk);
  }
  const input = JSON.parse(Buffer.concat(chunks).toString());
  const active = await session();
  if (!active || active.profileID !== profile) throw Error("Inactive profile");
  const result = personalState(directory, active, input);
  res.writeHead(200, { "Content-Type": "application/json", "Cache-Control": "private, no-store" });
  res.end(JSON.stringify(result));
}
