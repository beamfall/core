import { Plus, X } from "lucide-react";
import { useRef } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import type { LiveSourceConfigInput } from "@/lib/graphql";
import type { PluginSummary } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { cn } from "@/lib/utils";
import type { StringKey } from "@/strings";

// Where a live-source Library reads its channels (CORE-3984, ADR-0244 D6): a
// playlist address, an optional guide, optional request headers and an
// optional group filter. The server stores them as a secret and never sends
// them back, so the fields always start empty and a save replaces them whole.

export const LIVE_SOURCE_CAPABILITY = "live-source";

/** Whether a plugin's Libraries read a lineup from an address, not folders. */
export function isLiveSourcePlugin(plugin: PluginSummary | undefined): boolean {
  return plugin?.capabilities?.includes(LIVE_SOURCE_CAPABILITY) ?? false;
}

export interface LiveSourceHeaderDraft {
  key: number;
  name: string;
  value: string;
}

export interface LiveSourceDraft {
  playlistURL: string;
  guideURL: string;
  headers: LiveSourceHeaderDraft[];
  groups: string;
}

export function emptyLiveSourceDraft(): LiveSourceDraft {
  return { playlistURL: "", guideURL: "", headers: [], groups: "" };
}

export type LiveSourceField = "playlistURL" | "guideURL" | "headers";
export type LiveSourceErrors = Partial<Record<LiveSourceField, StringKey>>;

// RFC 9110 token characters.
const HEADER_NAME = /^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/;
// Headers that steer the connection rather than identify the caller; the
// server's fetcher owns them and refuses them too.
const ROUTING_HEADER =
  /^(?:connection|content-length|forwarded|host|keep-alive|te|trailer|transfer-encoding|upgrade|proxy-.*|x-forwarded-.*)$/i;
const SENSITIVE_WORD =
  /^(?:auth|authorization|credential|credentials|key|pass|password|secret|signature|token)$/;

// A query key naming a credential ("token", "api_key", "accessKey"): those
// belong in a header, which stays secret, not in an address.
function sensitiveQueryKey(key: string): boolean {
  const words = key
    .replace(/([a-z0-9])([A-Z])/g, "$1 $2")
    .toLowerCase()
    .split(/[^a-z0-9]+/)
    .filter(Boolean);
  return (
    words.some((word) => SENSITIVE_WORD.test(word)) ||
    /^(?:apikey|accesskey|authkey|xapikey)$/.test(words.join(""))
  );
}

/** An http(s) address with a host and no user name or password, as the server requires. */
export function validLiveSourceAddress(raw: string): boolean {
  let url: URL;
  try {
    url = new URL(raw);
  } catch {
    return false;
  }
  return (
    (url.protocol === "http:" || url.protocol === "https:") &&
    url.hostname !== "" &&
    url.username === "" &&
    url.password === "" &&
    !raw.includes("#") &&
    ![...url.searchParams.keys()].some(sensitiveQueryKey)
  );
}

/** Checks a draft the way the server will; returns the request or the problems. */
export function checkLiveSourceDraft(
  draft: LiveSourceDraft,
): { config: LiveSourceConfigInput; errors?: undefined } | { errors: LiveSourceErrors } {
  const errors: LiveSourceErrors = {};
  const playlistURL = draft.playlistURL.trim();
  const guideURL = draft.guideURL.trim();
  if (!playlistURL) errors.playlistURL = "liveSourcePlaylistRequired";
  else if (!validLiveSourceAddress(playlistURL)) errors.playlistURL = "liveSourceAddressInvalid";
  if (guideURL && !validLiveSourceAddress(guideURL)) errors.guideURL = "liveSourceAddressInvalid";
  const headers = draft.headers
    .map((header) => ({ name: header.name.trim(), value: header.value }))
    .filter((header) => header.name || header.value);
  const names = headers.map((header) => header.name.toLowerCase());
  if (
    headers.some(
      (header) =>
        !HEADER_NAME.test(header.name) ||
        ROUTING_HEADER.test(header.name) ||
        !header.value ||
        /[\r\n\0]/.test(header.value),
    ) ||
    new Set(names).size !== names.length
  ) {
    errors.headers = "liveSourceHeaderInvalid";
  }
  if (Object.keys(errors).length > 0) return { errors };
  const groups = [
    ...new Set(
      draft.groups
        .split(",")
        .map((group) => group.trim())
        .filter(Boolean),
    ),
  ];
  return { config: { playlistURL, guideURL, headers, groups } };
}

/** The first field with a problem, for moving focus to it. */
export function firstLiveSourceProblem(errors: LiveSourceErrors): LiveSourceField | undefined {
  return (["playlistURL", "guideURL", "headers"] as const).find((field) => errors[field]);
}

export function liveSourceFieldID(idPrefix: string, field: LiveSourceField): string {
  return field === "headers" ? `${idPrefix}-header-name-0` : `${idPrefix}-${field}`;
}

export function LiveSourceFields({
  idPrefix,
  draft,
  errors,
  disabled,
  onChange,
}: {
  idPrefix: string;
  draft: LiveSourceDraft;
  errors: LiveSourceErrors;
  disabled?: boolean;
  onChange: (draft: LiveSourceDraft, changed: LiveSourceField | "groups") => void;
}) {
  const t = useT();
  const nextKey = useRef(1);
  const id = (field: string) => `${idPrefix}-${field}`;

  function setHeader(key: number, patch: Partial<LiveSourceHeaderDraft>) {
    onChange(
      {
        ...draft,
        headers: draft.headers.map((header) =>
          header.key === key ? { ...header, ...patch } : header,
        ),
      },
      "headers",
    );
  }

  function addHeader() {
    const key = nextKey.current++;
    const index = draft.headers.length;
    onChange({ ...draft, headers: [...draft.headers, { key, name: "", value: "" }] }, "headers");
    queueMicrotask(() => document.getElementById(id(`header-name-${index}`))?.focus());
  }

  function removeHeader(key: number) {
    onChange(
      {
        ...draft,
        headers: draft.headers.filter((header) => header.key !== key),
      },
      "headers",
    );
  }

  const describe = (hint: string, field: LiveSourceField) =>
    cn(id(hint), errors[field] && id(`${field}-error`));

  return (
    <div className="space-y-4">
      <div className="space-y-1.5">
        <Label htmlFor={id("playlistURL")}>{t("liveSourcePlaylist")}</Label>
        <Input
          id={id("playlistURL")}
          type="url"
          inputMode="url"
          autoComplete="off"
          spellCheck={false}
          required
          value={draft.playlistURL}
          disabled={disabled}
          placeholder="https://"
          aria-invalid={errors.playlistURL ? true : undefined}
          aria-describedby={describe("playlist-hint", "playlistURL")}
          onChange={(e) => onChange({ ...draft, playlistURL: e.target.value }, "playlistURL")}
          className="font-mono"
        />
        <p id={id("playlist-hint")} className="m-0 text-xs text-muted-foreground">
          {t("liveSourcePlaylistHint")}
        </p>
        {errors.playlistURL && (
          <p id={id("playlistURL-error")} className="m-0 text-xs text-destructive">
            {t(errors.playlistURL)}
          </p>
        )}
      </div>

      <div className="space-y-1.5">
        <Label htmlFor={id("guideURL")}>{t("liveSourceGuide")}</Label>
        <Input
          id={id("guideURL")}
          type="url"
          inputMode="url"
          autoComplete="off"
          spellCheck={false}
          value={draft.guideURL}
          disabled={disabled}
          placeholder="https://"
          aria-invalid={errors.guideURL ? true : undefined}
          aria-describedby={describe("guide-hint", "guideURL")}
          onChange={(e) => onChange({ ...draft, guideURL: e.target.value }, "guideURL")}
          className="font-mono"
        />
        <p id={id("guide-hint")} className="m-0 text-xs text-muted-foreground">
          {t("liveSourceGuideHint")}
        </p>
        {errors.guideURL && (
          <p id={id("guideURL-error")} className="m-0 text-xs text-destructive">
            {t(errors.guideURL)}
          </p>
        )}
      </div>

      <fieldset
        className="m-0 min-w-0 space-y-2 border-0 p-0"
        aria-describedby={describe("headers-hint", "headers")}
        disabled={disabled}
      >
        <legend className="mb-1 p-0 text-sm font-medium">{t("liveSourceHeaders")}</legend>
        {draft.headers.map((header, index) => (
          <div key={header.key} className="flex flex-wrap items-center gap-2">
            <Input
              id={id(`header-name-${index}`)}
              aria-label={t("liveSourceHeaderName", { number: index + 1 })}
              autoComplete="off"
              spellCheck={false}
              placeholder="Authorization"
              value={header.name}
              aria-invalid={errors.headers ? true : undefined}
              onChange={(e) => setHeader(header.key, { name: e.target.value })}
              className="min-w-0 flex-1 basis-40 font-mono"
            />
            <Input
              id={id(`header-value-${index}`)}
              type="password"
              aria-label={t("liveSourceHeaderValue", { number: index + 1 })}
              autoComplete="new-password"
              spellCheck={false}
              value={header.value}
              aria-invalid={errors.headers ? true : undefined}
              onChange={(e) => setHeader(header.key, { value: e.target.value })}
              className="min-w-0 flex-[2] basis-48 font-mono"
            />
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={() => removeHeader(header.key)}
              aria-label={t("removeLiveSourceHeader", { number: index + 1 })}
              title={t("removeLiveSourceHeader", { number: index + 1 })}
            >
              <X aria-hidden className="size-4" />
            </Button>
          </div>
        ))}
        <p id={id("headers-hint")} className="m-0 text-xs text-muted-foreground">
          {t("liveSourceHeadersHint")}
        </p>
        {errors.headers && (
          <p id={id("headers-error")} className="m-0 text-xs text-destructive">
            {t(errors.headers)}
          </p>
        )}
        <Button type="button" variant="ghost" size="sm" onClick={addHeader}>
          <Plus className="console-nav-icon" aria-hidden />
          {t("addLiveSourceHeader")}
        </Button>
      </fieldset>

      <div className="space-y-1.5">
        <Label htmlFor={id("groups")}>{t("liveSourceGroups")}</Label>
        <Input
          id={id("groups")}
          autoComplete="off"
          value={draft.groups}
          disabled={disabled}
          aria-describedby={id("groups-hint")}
          onChange={(e) => onChange({ ...draft, groups: e.target.value }, "groups")}
        />
        <p id={id("groups-hint")} className="m-0 text-xs text-muted-foreground">
          {t("liveSourceGroupsHint")}
        </p>
      </div>
    </div>
  );
}
