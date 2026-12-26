import { useEffect, useRef, useState } from "react";
import { FormField, InlineAlert } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import { getJSON, postJSON } from "@/lib/api";
import { useT } from "@/lib/i18n";

type Device = { id: string; name: string };

export function NotificationComposer({
  onCancel,
  onSent,
}: {
  onCancel: () => void;
  onSent: () => void;
}) {
  const t = useT();
  const [devices, setDevices] = useState<Device[]>();
  const [destination, setDestination] = useState("");
  const [title, setTitle] = useState("");
  const [body, setBody] = useState("");
  const [eventType, setEventType] = useState("");
  const [sending, setSending] = useState(false);
  const [failed, setFailed] = useState(false);
  const [loadFailed, setLoadFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const lastRequest = useRef<{ draft: string; key: string } | null>(null);

  useEffect(() => {
    const controller = new AbortController();
    setLoadFailed(false);
    void getJSON<{ devices: Device[] }>("/api/notifications/targets", controller.signal).then(
      (result) => {
        if (!controller.signal.aborted) setDevices(result.devices ?? []);
      },
      () => {
        if (!controller.signal.aborted) setLoadFailed(true);
      },
    );
    return () => controller.abort();
  }, [attempt]);

  const encoder = new TextEncoder();
  const tooLong =
    encoder.encode(title.trim()).length > 160 || encoder.encode(body.trim()).length > 2048;
  const invalidType = eventType !== "" && !/^[a-z][a-z0-9_.-]{0,63}$/.test(eventType);
  const ready = devices && destination && title.trim() && !tooLong && !invalidType && !sending;

  async function send() {
    if (!ready) return;
    const payload = {
      deviceId: destination === "profile" ? undefined : destination.slice("device:".length),
      title: title.trim(),
      body: body.trim() || undefined,
      eventType: eventType || undefined,
    };
    const draft = JSON.stringify(payload);
    // A lost response can follow a successful write. Only a new draft gets a new key.
    if (lastRequest.current?.draft !== draft) {
      const key = Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) =>
        byte.toString(16).padStart(2, "0"),
      ).join("");
      lastRequest.current = { draft, key };
    }
    setSending(true);
    setFailed(false);
    try {
      await postJSON("/api/notifications/send", {
        ...payload,
        idempotencyKey: lastRequest.current.key,
      });
      onSent();
    } catch {
      setFailed(true);
      setSending(false);
    }
  }

  return (
    <form
      className="settings-group p-4"
      onSubmit={(event) => {
        event.preventDefault();
        void send();
      }}
    >
      <fieldset className="grid min-w-0 gap-4 sm:grid-cols-2" disabled={sending}>
        <FormField label={t("notificationTo")}>
          <NativeSelect
            size="default"
            className="w-full min-w-0"
            value={destination}
            required
            disabled={!devices}
            onChange={(event) => setDestination(event.target.value)}
          >
            <option value="" disabled>
              {devices || loadFailed ? t("notificationChoose") : t("loading")}
            </option>
            <option value="profile">{t("notificationAllDevices")}</option>
            {devices?.map(({ id, name }) => (
              <option key={id} value={`device:${id}`}>
                {name || id}
              </option>
            ))}
          </NativeSelect>
        </FormField>
        <FormField label={t("title")}>
          <Input required value={title} onChange={(event) => setTitle(event.target.value)} />
        </FormField>
        <FormField label={t("notificationKindMessage")} className="sm:col-span-2">
          <Textarea rows={3} value={body} onChange={(event) => setBody(event.target.value)} />
        </FormField>
        <FormField
          label={t("notificationEventField")}
          error={invalidType ? t("notificationEventInvalid") : undefined}
        >
          <Input
            value={eventType}
            onChange={(event) => setEventType(event.target.value)}
            autoCapitalize="none"
            spellCheck={false}
          />
        </FormField>
        <div className="flex flex-wrap items-end justify-end gap-2">
          <Button variant="outline" type="button" onClick={onCancel}>
            {t("cancel")}
          </Button>
          <Button type="submit" disabled={!ready}>
            {t("notificationSend")}
          </Button>
        </div>
        {loadFailed && (
          <InlineAlert tone="danger" className="sm:col-span-2">
            {t("notificationTargetsError")}{" "}
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => setAttempt(attempt + 1)}
            >
              {t("refresh")}
            </Button>
          </InlineAlert>
        )}
        {tooLong && (
          <InlineAlert tone="warning" className="sm:col-span-2">
            {t("notificationTooLong")}
          </InlineAlert>
        )}
        {failed && (
          <InlineAlert tone="danger" className="sm:col-span-2">
            {t("notificationSendError")}
          </InlineAlert>
        )}
      </fieldset>
    </form>
  );
}
