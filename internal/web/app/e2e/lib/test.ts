import { mkdirSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { type BrowserContext, test as base, type PlaywrightTestOptions } from "@playwright/test";
import {
  enrollRole,
  openAdminSessionRetrying,
  storageStateFor,
  switchEnrolledProfile,
} from "./harness";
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

// The record file for one worker's device. Both parts are checked at run time
// (the device against HARNESS_DEVICES, the index as a non-negative integer) and
// the path must stay directly inside workerDeviceRecordDir(), so a bad value
// cannot write elsewhere.
export function workerDeviceRecordPath(device: HarnessDevice, workerIndex: number): string {
  if (!(HARNESS_DEVICES as readonly string[]).includes(device)) {
    throw new Error(`unknown harness device ${JSON.stringify(device)}`);
  }
  if (!Number.isSafeInteger(workerIndex) || workerIndex < 0) {
    throw new Error(`worker index ${workerIndex} is not a non-negative integer`);
  }
  const dir = resolve(workerDeviceRecordDir());
  const path = resolve(dir, `${device}-${workerIndex}`);
  if (dirname(path) !== dir) throw new Error(`device record ${path} is outside ${dir}`);
  return path;
}

export function deviceIDOf(state: { cookies: { name: string; value: string }[] }) {
  return state.cookies.find((cookie) => cookie.name === "beamfall_device")?.value;
}

function sharedDeviceOf(storageState: unknown): HarnessDevice | undefined {
  if (typeof storageState !== "string") return undefined;
  const path = resolve(storageState);
  return HARNESS_DEVICES.find((device) => path === sharedDeviceStatePath(device));
}

// Enroll a new browser the way global-setup enrolls the shared one.
async function enrollDevice(device: HarnessDevice, workerIndex: number): Promise<StorageState> {
  const { baseURL, adminAvailable, nonOwnerProfile } = harnessState();
  const role = device.endsWith("viewer") ? "viewer" : "manager";
  const cookies = await enrollRole(baseURL, role);
  if (device === "console") {
    // Like global-setup's Console browser: unlocked only where the server has
    // an admin password (console.spec skips its unlocked checks otherwise).
    if (adminAvailable && !(await openAdminSessionRetrying(baseURL, cookies))) {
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
  writeFileSync(workerDeviceRecordPath(device, workerIndex), deviceIDOf(state) ?? "");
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
  // A project's use.storageState does not replace this fixture: Playwright
  // applies config overrides to the base fixture that declares the option,
  // and this redefinition (which inherits option: true) wraps that, so the
  // project's viewer.json, manager.json or console.json path arrives here as
  // the storageState argument and is swapped for this worker's own device.
  // viewer-device.spec checks the default viewer, manager and Console
  // contexts and fails when they keep the shared device. A value given to
  // test.use, or a context a spec builds with browser.newContext, skips this
  // fixture: such a spec asks for workerDeviceState itself.
  storageState: async ({ storageState, workerDeviceState }, use) => {
    const device = sharedDeviceOf(storageState);
    await use(device ? await workerDeviceState(device) : storageState);
  },
  context: async ({ context, profilePicked }, use) => {
    if (profilePicked) await markProfilePicked(context);
    await use(context);
  },
});
