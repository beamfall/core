import { closeSync, mkdirSync, openSync, rmSync, statSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { type BrowserContext, test as base, type PlaywrightTestOptions } from "@playwright/test";
import { enrollRole, openAdminSession, storageStateFor, switchEnrolledProfile } from "./harness";
import { harnessAuthDir, harnessState } from "./spec";

export * from "@playwright/test";

// The tab flag the viewer sets once someone answers "Who's watching?"
// (src/components/beamfall/profile/entry.ts, CORE-1196). The harness server
// has more than one Profile, so without it every viewer visit opens on the
// picker. Session storage is per tab and Playwright's storageState does not
// carry it, so each context gets it from an init script instead.
const PROFILE_PICKED_KEY = "beamfall.profile-picked";

// Mark a context's tabs as having answered the picker. For contexts a spec
// builds itself with browser.newContext(); the fixture below covers the rest.
export async function markProfilePicked(context: BrowserContext): Promise<void> {
  await context.addInitScript((key) => {
    try {
      window.sessionStorage.setItem(key, "1");
    } catch {
      // Storage blocked: the viewer already lets the visit through.
    }
  }, PROFILE_PICKED_KEY);
}

export type StorageState = Exclude<PlaywrightTestOptions["storageState"], undefined>;

// The storageState global-setup writes for the enrolled viewer browser.
export function sharedViewerStatePath(): string {
  return sharedDeviceStatePath("viewer");
}

// The browsers global-setup enrolls that every worker would otherwise share,
// named by their storageState files. The Profile ones exist only on a
// self-booted server; console is a manager with an Admin Session open.
const HARNESS_DEVICES = [
  "viewer",
  "manager",
  "console",
  "managed-viewer",
  "managed-manager",
  "non-owner-viewer",
] as const;
export type HarnessDevice = (typeof HARNESS_DEVICES)[number];

export function sharedDeviceStatePath(device: HarnessDevice): string {
  return join(harnessAuthDir(), `${device}.json`);
}

// Where each worker records the device it enrolled per kind, as
// `<kind>-<workerIndex>` holding the device ID; global-setup clears it per run.
// viewer-device.spec reads it to prove workers hold different devices.
export function workerDeviceRecordDir(): string {
  return join(harnessAuthDir(), "worker-devices");
}

export function deviceIDOf(state: { cookies: { name: string; value: string }[] }) {
  return state.cookies.find((cookie) => cookie.name === "beamfall_device")?.value;
}

function sharedDeviceOf(storageState: unknown): HarnessDevice | undefined {
  if (typeof storageState !== "string") return undefined;
  const path = resolve(storageState);
  return HARNESS_DEVICES.find((device) => path === sharedDeviceStatePath(device));
}

// Run fn while holding a lock shared by every worker. The server throttles
// enrollment per source address after five attempts it has reserved but not yet
// redeemed (internal/pairing enrollBackoff), so six workers enrolling at once
// from localhost would see a 429; one at a time, each redeem resets the count.
async function withEnrollLock<T>(fn: () => Promise<T>): Promise<T> {
  const lock = join(harnessAuthDir(), "enroll.lock");
  const deadline = Date.now() + 120_000;
  for (;;) {
    try {
      closeSync(openSync(lock, "wx"));
      break;
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== "EEXIST") throw error;
      // A worker killed mid-enrollment leaves its lock behind.
      try {
        if (Date.now() - statSync(lock).mtimeMs > 60_000) rmSync(lock, { force: true });
      } catch {
        // Released between the open and the stat.
      }
      if (Date.now() > deadline) throw new Error(`timed out waiting for ${lock}`);
      await new Promise((settle) => setTimeout(settle, 50));
    }
  }
  try {
    return await fn();
  } finally {
    rmSync(lock, { force: true });
  }
}

// Enroll a new browser the way global-setup enrolls the shared one.
function enrollDevice(device: HarnessDevice, workerIndex: number): Promise<StorageState> {
  return withEnrollLock(() => enrollDeviceUnlocked(device, workerIndex));
}

async function enrollDeviceUnlocked(
  device: HarnessDevice,
  workerIndex: number,
): Promise<StorageState> {
  const { baseURL, adminAvailable, nonOwnerProfile } = harnessState();
  const role = device.endsWith("viewer") ? "viewer" : "manager";
  const cookies = await enrollRole(baseURL, role);
  if (device === "console") {
    // Like global-setup's Console browser: unlocked only where the server has
    // an admin password (console.spec skips its unlocked checks otherwise).
    if (adminAvailable && !(await openAdminSession(baseURL, cookies))) {
      throw new Error("could not open an Admin Session for this worker's Console browser");
    }
  } else if (device === "managed-viewer" || device === "managed-manager") {
    await switchEnrolledProfile(baseURL, cookies, "profile-managed");
  } else if (device === "non-owner-viewer") {
    if (!nonOwnerProfile) throw new Error("the harness seeded no non-owner Profile");
    await switchEnrolledProfile(baseURL, cookies, nonOwnerProfile.id, nonOwnerProfile.pin);
  }
  const state = storageStateFor(baseURL, cookies);
  mkdirSync(workerDeviceRecordDir(), { recursive: true });
  writeFileSync(join(workerDeviceRecordDir(), `${device}-${workerIndex}`), deviceIDOf(state) ?? "");
  return state;
}

export const test = base.extend<
  { profilePicked: boolean },
  { workerDeviceState: (device?: HarnessDevice) => Promise<StorageState> }
>({
  profilePicked: [true, { option: true }],
  workerDeviceState: [
    async ({}, use, workerInfo) => {
      const states = new Map<HarnessDevice, Promise<StorageState>>();
      await use((device = "viewer") => {
        let state = states.get(device);
        if (!state) {
          state = enrollDevice(device, workerInfo.workerIndex);
          states.set(device, state);
        }
        return state;
      });
    },
    { scope: "worker" },
  ],
  // A project's use.storageState is the option this fixture receives as its
  // storageState argument, so the viewer projects' viewer.json path is swapped
  // here (viewer-device.spec fails without it). A value given to test.use, or
  // a context a spec builds with browser.newContext, skips this fixture: such
  // a spec asks for workerDeviceState itself.
  storageState: async ({ storageState, workerDeviceState }, use) => {
    const device = sharedDeviceOf(storageState);
    await use(device ? await workerDeviceState(device) : storageState);
  },
  context: async ({ context, profilePicked }, use) => {
    if (profilePicked) await markProfilePicked(context);
    await use(context);
  },
});
