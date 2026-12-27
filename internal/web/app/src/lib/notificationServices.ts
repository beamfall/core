import { getJSON, postJSON } from "./api";

export interface NotificationService {
  id: string;
  name: string;
  profileID: string;
  deviceID: string;
  eventType: string;
  status: "pending" | "approved" | "denied" | "revoked" | "expired";
  expiresAt: string;
}

export type ServiceDecision = "approve" | "deny" | "revoke";

const path = "/api/console/notification-services";

export async function fetchNotificationServices(signal: AbortSignal) {
  const result = await getJSON<{ services: NotificationService[] }>(path, signal);
  return result.services;
}

export function decideNotificationService(id: string, action: ServiceDecision) {
  return postJSON<{ id: string }>(path, { id, action });
}
