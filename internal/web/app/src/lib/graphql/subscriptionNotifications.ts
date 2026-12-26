import { getExpectedProfile, graphql } from "@/lib/api";
import type { FollowInfo, NotificationInfo } from "./types";

export interface SubscriptionNotificationSettings {
  enabled: boolean;
  quietStart: string;
  quietEnd: string;
  timeZone: string;
  webPushKey: string;
}

const SETTINGS_FIELDS = "enabled quietStart quietEnd timeZone webPushKey";

export async function fetchSubscriptionNotificationSettings() {
  const data = await graphql<{
    subscriptionNotificationSettings: SubscriptionNotificationSettings;
  }>(
    `query SubscriptionNotificationSettings { subscriptionNotificationSettings { ${SETTINGS_FIELDS} } }`,
  );
  return data.subscriptionNotificationSettings;
}

export async function saveSubscriptionNotificationSettings({
  enabled,
  quietStart,
  quietEnd,
  timeZone,
}: SubscriptionNotificationSettings) {
  const data = await graphql<{
    setSubscriptionNotificationSettings: SubscriptionNotificationSettings;
  }>(
    `mutation SetSubscriptionNotificationSettings($enabled: Boolean!, $quietStart: String, $quietEnd: String, $timeZone: String, $expectedProfileID: String) {
      setSubscriptionNotificationSettings(enabled: $enabled, quietStart: $quietStart, quietEnd: $quietEnd, timeZone: $timeZone, expectedProfileID: $expectedProfileID) { ${SETTINGS_FIELDS} }
    }`,
    { enabled, quietStart, quietEnd, timeZone, expectedProfileID: getExpectedProfile() },
  );
  return data.setSubscriptionNotificationSettings;
}

/** One cell of the current Profile's notification preference matrix. */
export interface NotificationPreference {
  kind: string;
  inbox: boolean;
  push: boolean;
}

export async function fetchNotificationPreferences() {
  const data = await graphql<{ notificationPreferences: NotificationPreference[] }>(
    "query NotificationPreferences { notificationPreferences { kind inbox push } }",
  );
  return data.notificationPreferences;
}

export async function saveNotificationPreference({ kind, inbox, push }: NotificationPreference) {
  const data = await graphql<{ setNotificationPreference: NotificationPreference[] }>(
    `mutation SetNotificationPreference($kind: String!, $inbox: Boolean!, $push: Boolean!, $expectedProfileID: String) {
      setNotificationPreference(kind: $kind, inbox: $inbox, push: $push, expectedProfileID: $expectedProfileID) { kind inbox push }
    }`,
    { kind, inbox, push, expectedProfileID: getExpectedProfile() },
  );
  return data.setNotificationPreference;
}

export async function setFollowNotifications(subscriptionID: string, on: boolean) {
  const data = await graphql<{ setFollowNotifications: FollowInfo }>(
    `mutation SetFollowNotifications($subscriptionID: String!, $on: Boolean!, $expectedProfileID: String) {
      setFollowNotifications(subscriptionID: $subscriptionID, on: $on, expectedProfileID: $expectedProfileID) { id title followed newEntryRoute newEntryNotifications }
    }`,
    { subscriptionID, on, expectedProfileID: getExpectedProfile() },
  );
  return data.setFollowNotifications;
}

export async function fetchNotification(id: string) {
  const data = await graphql<{ notification: NotificationInfo | null }>(
    "query Notification($id: String!) { notification(id: $id) { id kind title body ref createdAt read mediaCount } }",
    { id },
  );
  return data.notification;
}

export async function registerBrowserPush(publicKey: string) {
  const expectedProfileID = getExpectedProfile();
  if ((await Notification.requestPermission()) !== "granted") return false;
  const registration = await navigator.serviceWorker.getRegistration();
  if (!registration?.active) return false;
  const subscription = await registration.pushManager.subscribe({
    applicationServerKey: publicKey,
    userVisibleOnly: true,
  });
  const { endpoint, keys } = subscription.toJSON();
  const data = await graphql<{ registerDevicePushToken: { registered: boolean } }>(
    `mutation RegisterBrowserPush($token: String!, $expectedProfileID: String) {
      registerDevicePushToken(platform: "webpush", token: $token, expectedProfileID: $expectedProfileID) { registered }
    }`,
    {
      token: JSON.stringify({ endpoint, p256dh: keys?.p256dh, auth: keys?.auth }),
      expectedProfileID,
    },
  );
  return data.registerDevicePushToken.registered;
}
