import { join, resolve } from "node:path";
import { type BrowserContext, test as base, type PlaywrightTestOptions } from "@playwright/test";
import { enrollRole, storageStateFor } from "./harness";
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
  return join(harnessAuthDir(), "viewer.json");
}

// Every spec's default context has answered the picker, so specs about other
// pages land where they navigate. A spec about the picker itself opts out
// with test.use({ profilePicked: false }).
//
// A project whose storageState is the shared viewer browser gets a viewer
// device of its own per worker instead (CORE-4643). Every context is a
// separate cookie jar, and a device holds one session: a context that renews
// the device's session (each fresh context does once the stored session is
// gone) deletes the session every other context of that device holds. Workers
// running at once on one device therefore end each other's sessions, and the
// victim's event stream reconnect is refused, its session reloads, and the new
// identity epoch aborts whatever request was in flight. Tests in one worker run
// one after another, so they can share the worker's device.
export const test = base.extend<
  { profilePicked: boolean },
  { workerViewerState: () => Promise<StorageState> }
>({
  profilePicked: [true, { option: true }],
  workerViewerState: [
    async ({}, use) => {
      let state: Promise<StorageState> | undefined;
      await use(() => {
        state ??= (async () => {
          const { baseURL } = harnessState();
          return storageStateFor(baseURL, await enrollRole(baseURL, "viewer"));
        })();
        return state;
      });
    },
    { scope: "worker" },
  ],
  // A project's use.storageState is the option this fixture receives as its
  // storageState argument, so the viewer projects' viewer.json path is swapped
  // here (viewer-device.spec fails without it). A value given to test.use
  // instead replaces this fixture: such a spec asks for workerViewerState itself.
  storageState: async ({ storageState, workerViewerState }, use) => {
    const shared =
      typeof storageState === "string" && resolve(storageState) === sharedViewerStatePath();
    await use(shared ? await workerViewerState() : storageState);
  },
  context: async ({ context, profilePicked }, use) => {
    if (profilePicked) await markProfilePicked(context);
    await use(context);
  },
});
