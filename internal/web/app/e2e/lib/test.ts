import { join, resolve } from "node:path";
import { type BrowserContext, test as base, type PlaywrightTestOptions } from "@playwright/test";
import { enrollRole, storageStateFor, switchEnrolledProfile } from "./harness";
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
// self-booted server.
export type HarnessDevice = "viewer" | "managed-viewer" | "managed-manager" | "non-owner-viewer";
const HARNESS_DEVICES: readonly HarnessDevice[] = [
  "viewer",
  "managed-viewer",
  "managed-manager",
  "non-owner-viewer",
];

export function sharedDeviceStatePath(device: HarnessDevice): string {
  return join(harnessAuthDir(), `${device}.json`);
}

function sharedDeviceOf(storageState: unknown): HarnessDevice | undefined {
  if (typeof storageState !== "string") return undefined;
  const path = resolve(storageState);
  return HARNESS_DEVICES.find((device) => path === sharedDeviceStatePath(device));
}

// Enroll a new browser the way global-setup enrolls the shared one.
async function enrollDevice(device: HarnessDevice): Promise<StorageState> {
  const { baseURL, nonOwnerProfile } = harnessState();
  const role = device === "managed-manager" ? "manager" : "viewer";
  const cookies = await enrollRole(baseURL, role);
  if (device === "managed-viewer" || device === "managed-manager") {
    await switchEnrolledProfile(baseURL, cookies, "profile-managed");
  } else if (device === "non-owner-viewer") {
    if (!nonOwnerProfile) throw new Error("the harness seeded no non-owner Profile");
    await switchEnrolledProfile(baseURL, cookies, nonOwnerProfile.id, nonOwnerProfile.pin);
  }
  return storageStateFor(baseURL, cookies);
}

export const test = base.extend<
  { profilePicked: boolean },
  { workerDeviceState: (device?: HarnessDevice) => Promise<StorageState> }
>({
  profilePicked: [true, { option: true }],
  workerDeviceState: [
    async ({}, use) => {
      const states = new Map<HarnessDevice, Promise<StorageState>>();
      await use((device = "viewer") => {
        let state = states.get(device);
        if (!state) {
          state = enrollDevice(device);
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
