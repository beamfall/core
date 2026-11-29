import { afterEach, expect, it, vi } from "vitest";
import { graphql } from "@/lib/api";
import { registerBrowserPush } from "./subscriptionNotifications";

vi.mock("@/lib/api", () => ({
  getExpectedProfile: () => "profile-a",
  graphql: vi.fn(),
}));

afterEach(() => vi.unstubAllGlobals());

it("registers the VAPID-bound subscription for the current Profile", async () => {
  vi.stubGlobal("Notification", { requestPermission: vi.fn().mockResolvedValue("granted") });
  const subscription = {
    endpoint: "https://push.example.test/subscription",
    keys: { p256dh: "public", auth: "private" },
  };
  const subscribe = vi.fn().mockResolvedValue({ toJSON: () => subscription });
  vi.stubGlobal("navigator", {
    serviceWorker: {
      getRegistration: vi.fn().mockResolvedValue({ active: {}, pushManager: { subscribe } }),
    },
  });
  vi.mocked(graphql).mockResolvedValue({ registerDevicePushToken: { registered: true } });

  await expect(registerBrowserPush("vapid")).resolves.toBe(true);
  expect(subscribe).toHaveBeenCalledExactlyOnceWith({
    applicationServerKey: "vapid",
    userVisibleOnly: true,
  });
  expect(graphql).toHaveBeenCalledExactlyOnceWith(expect.any(String), {
    token: JSON.stringify({ endpoint: subscription.endpoint, ...subscription.keys }),
    expectedProfileID: "profile-a",
  });
});
