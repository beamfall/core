import { useCallback, useEffect, useId, useRef, useState } from "react";
import { Link } from "react-router";
import { InlineAlert } from "@/components/layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { invokePluginSurfaceAction, queryPluginSurface } from "@/lib/graphql/pluginSurfaces";
import type {
  PluginSurfaceActionResponse,
  PluginSurfaceDescriptor,
  PluginSurfaceItem,
  PluginSurfaceItemAction,
  PluginSurfaceQueryResponse,
} from "@/lib/graphql/types";
import { useDisplayLocale, useI18n } from "@/lib/i18n";

function badgeClassForTone(tone?: string): string {
  switch (tone) {
    case "success":
      return "border-[var(--state-direct)] text-[var(--state-direct)]";
    case "warning":
      return "border-[var(--state-warning)] text-[var(--state-warning)]";
    case "danger":
      return "border-[var(--state-danger)] text-[var(--state-danger)]";
    case "accent":
      return "border-[var(--accent-primary)] text-[var(--accent-primary)]";
    default:
      return "border-[var(--border-hairline)] text-[var(--text-secondary)]";
  }
}

interface PluginSurfaceProps {
  surface: PluginSurfaceDescriptor;
  query?: string;
  mediaID?: string;
  entityID?: string;
  showWorkflowLink?: boolean;
  pageHeading?: string;
}
export function PluginSurfaceRenderer(props: PluginSurfaceProps) {
  const { pluginID, surfaceID } = props.surface;
  return (
    <SurfaceContent
      key={JSON.stringify([pluginID, surfaceID, props.mediaID ?? "", props.entityID ?? ""])}
      {...props}
    />
  );
}
function SurfaceContent({
  surface,
  query = "",
  mediaID,
  entityID,
  showWorkflowLink = false,
  pageHeading,
}: PluginSurfaceProps) {
  const { t } = useI18n();
  const locale = useDisplayLocale();
  const [activeFilter, setActiveFilter] = useState("");
  const [data, setData] = useState<PluginSurfaceQueryResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [loadFailed, setLoadFailed] = useState(false);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [statusMessage, setStatusMessage] = useState<string | null>(null);
  const [promptTarget, setPromptTarget] = useState<{
    itemId: string;
    action: PluginSurfaceItemAction;
    note: string;
  } | null>(null);

  const [headerPrompt, setHeaderPrompt] = useState<{
    action: PluginSurfaceItemAction;
    note: string;
  } | null>(null);

  // Row actions unmount while their inline prompt is open. Restore the exact
  // initiating control on cancellation, never the first action in another row.
  const returnTo = useRef<{ itemId: string; actionId: string } | null>(null);
  const headerTrigger = useRef<HTMLButtonElement | null>(null);
  const headerInput = useId();
  const rowInput = useId();
  const itemPrefix = useId();
  useEffect(() => {
    if (!headerPrompt && headerTrigger.current) {
      headerTrigger.current.focus();
      headerTrigger.current = null;
    }
  }, [headerPrompt]);
  const headerWarning = useId();
  const rowWarning = useId();
  // A query can remove and later remount an open prompt. Consume the focus
  // request only on its first mount following an explicit activation.
  const pendingFocus = useRef<"header" | "row" | null>(null);
  const focusHeader = useCallback((node: HTMLInputElement | HTMLButtonElement | null) => {
    if (node && pendingFocus.current === "header") {
      pendingFocus.current = null;
      node.focus();
    }
  }, []);
  const focusRow = useCallback((node: HTMLInputElement | HTMLButtonElement | null) => {
    if (node && pendingFocus.current === "row") {
      pendingFocus.current = null;
      node.focus();
    }
  }, []);
  // A filter change or late plugin response must not revive superseded actions.
  const revision = useRef(0);
  const runQuery = useCallback(async () => {
    const request = ++revision.current;
    setPromptTarget(null);
    setHeaderPrompt(null);
    pendingFocus.current = null;
    returnTo.current = null;
    headerTrigger.current = null;
    setLoading(true);
    setLoadFailed(false);
    try {
      const resp = await queryPluginSurface({
        pluginID: surface.pluginID,
        surfaceID: surface.surfaceID,
        query: query || undefined,
        filter: activeFilter || undefined,
        mediaID: mediaID || undefined,
        entityID: entityID || undefined,
        locale,
      });
      if (request === revision.current) setData(resp);
    } catch {
      if (request !== revision.current) return;
      // Keep navigation available without restoring the failed query's results or commands.
      setData((previous) => (previous?.filters ? { filters: previous.filters, items: [] } : null));
      setLoadFailed(true);
    } finally {
      if (request === revision.current) setLoading(false);
    }
  }, [surface.pluginID, surface.surfaceID, query, activeFilter, mediaID, entityID, locale]);

  const refreshCurrent = useRef<typeof runQuery | null>(null);
  const region = useRef<HTMLElement>(null);
  const restoreAction = useRef<string | null>(null);
  useEffect(() => {
    if (loading || busyKey !== null || !restoreAction.current) return;
    const key = restoreAction.current;
    restoreAction.current = null;
    // Never move focus away from a filter or another control the user chose.
    if (document.activeElement !== document.body && document.activeElement !== region.current)
      return;
    const controls = region.current?.querySelectorAll<HTMLElement>("[data-surface-command]");
    const control = Array.from(controls ?? []).find(
      (el) => el.dataset.surfaceCommand === key && !el.matches(":disabled,[aria-disabled=true]"),
    );
    (control ?? region.current)?.focus();
  }, [loading, busyKey]);

  useEffect(() => {
    refreshCurrent.current = runQuery;
    restoreAction.current = null;
    setStatusMessage(null);
    void runQuery();
    return () => {
      refreshCurrent.current = null;
      revision.current += 1;
    };
  }, [runQuery]);

  async function executeAction(
    key: string,
    actionID: string,
    payload?: Record<string, unknown>,
    note?: string,
  ) {
    const request = revision.current;
    if (region.current?.contains(document.activeElement)) restoreAction.current = key;
    setBusyKey(key);
    setStatusMessage(null);
    try {
      const resp: PluginSurfaceActionResponse = await invokePluginSurfaceAction({
        pluginID: surface.pluginID,
        surfaceID: surface.surfaceID,
        actionID,
        mediaID: mediaID || undefined,
        entityID: entityID || undefined,
        payload,
        note: note?.trim() || undefined,
        locale,
      });
      if (request !== revision.current) {
        // A newer filter may have finished loading before this write committed.
        if (resp.refresh) await refreshCurrent.current?.();
        return;
      }
      if (resp.message) {
        setStatusMessage(resp.message);
      }
      if (resp.item) {
        setData((prev) =>
          prev
            ? {
                ...prev,
                items: prev.items.map((it) => (it.id === resp.item?.id ? resp.item : it)),
              }
            : prev,
        );
      }
      setPromptTarget(null);
      headerTrigger.current = null;
      setHeaderPrompt(null);
      if (resp.refresh) {
        await runQuery();
      }
    } catch {
      if (request === revision.current) setStatusMessage(t("pluginSurfaceActionFailed"));
    } finally {
      setBusyKey(null);
    }
  }

  function onItemActionClick(item: PluginSurfaceItem, action: PluginSurfaceItemAction) {
    const key = `${item.id}:${action.id}`;
    if (action.promptLabel || action.confirmMessage) {
      pendingFocus.current = "row";
      setPromptTarget({ itemId: item.id, action, note: "" });
      return;
    }
    void executeAction(key, action.id, action.payload);
  }

  function onHeaderActionClick(action: PluginSurfaceItemAction) {
    if (action.promptLabel || action.confirmMessage) {
      pendingFocus.current = "header";
      setHeaderPrompt({ action, note: "" });
      return;
    }
    void executeAction(`hdr:${action.id}`, action.id, action.payload);
  }

  const heading = data?.title || surface.title;

  return (
    <section
      ref={region}
      tabIndex={-1}
      aria-label={heading}
      className="bf-workflow flex min-w-0 flex-col gap-4 rounded-[var(--workspace-radius)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4 sm:p-5"
    >
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0 flex-1 basis-64 space-y-1">
          {heading !== pageHeading && (
            <h3 className="text-lg font-semibold tracking-tight text-[var(--text-primary)]">
              {heading}
            </h3>
          )}
          {surface.description && (
            <p className="text-sm text-[var(--text-secondary)]">{surface.description}</p>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {showWorkflowLink && data?.workflowSurfaceID && (
            <Link
              to={`/plugin/${encodeURIComponent(surface.pluginID)}/${encodeURIComponent(data.workflowSurfaceID)}`}
              className="rounded-md border border-[var(--border-control-quiet)] bg-[color-mix(in_srgb,var(--text-primary)_4%,transparent)] px-2.5 py-1 text-xs font-medium text-[var(--text-primary)] hover:bg-[var(--bg-elevated)] contrast-more:border-[var(--border-control)]"
            >
              {t("pluginSurfaceOpenWorkflow")}
            </Link>
          )}
          {!loading &&
            data?.headerActions?.map((action) => (
              <Button
                key={action.id}
                data-surface-command={`hdr:${action.id}`}
                className={headerPrompt?.action.id === action.id ? "hidden" : undefined}
                type="button"
                size="sm"
                variant={action.tone === "primary" ? "default" : "outline"}
                disabled={action.disabled || busyKey !== null}
                onClick={(event) => {
                  if (action.promptLabel || action.confirmMessage)
                    headerTrigger.current = event.currentTarget;
                  onHeaderActionClick(action);
                }}
              >
                {action.label}
              </Button>
            ))}
        </div>
      </div>

      {headerPrompt && (
        <div
          key={headerPrompt.action.id}
          className="flex flex-col gap-2 rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-elevated)] p-3"
        >
          {headerPrompt.action.confirmMessage && (
            <p id={headerWarning} className="text-xs text-[var(--text-secondary)]">
              {headerPrompt.action.confirmMessage}
            </p>
          )}
          {headerPrompt.action.promptLabel && (
            <>
              {" "}
              <Label htmlFor={headerInput}>{headerPrompt.action.promptLabel}</Label>
              <Input
                id={headerInput}
                aria-describedby={headerPrompt.action.confirmMessage ? headerWarning : undefined}
                ref={focusHeader}
                value={headerPrompt.note}
                onChange={(e) => setHeaderPrompt({ ...headerPrompt, note: e.target.value })}
              />
            </>
          )}
          <div className="flex flex-wrap gap-2">
            <Button
              aria-describedby={headerPrompt.action.confirmMessage ? headerWarning : undefined}
              type="button"
              size="sm"
              disabled={busyKey !== null}
              onClick={() =>
                void executeAction(
                  `hdr:${headerPrompt.action.id}`,
                  headerPrompt.action.id,
                  headerPrompt.action.payload,
                  headerPrompt.note,
                )
              }
            >
              {headerPrompt.action.label}
            </Button>
            <Button
              aria-describedby={headerPrompt.action.confirmMessage ? headerWarning : undefined}
              type="button"
              size="sm"
              variant="outline"
              disabled={busyKey !== null}
              ref={headerPrompt.action.promptLabel ? undefined : focusHeader}
              onClick={() => {
                setHeaderPrompt(null);
              }}
            >
              {t("cancel")}
            </Button>
          </div>
        </div>
      )}

      {!loading && data?.headerToggles && data.headerToggles.length > 0 && (
        <div className="flex flex-wrap items-center gap-4 border-t border-[var(--border-hairline)] pt-3">
          {data.headerToggles.map((tg) => (
            <div key={tg.id} className="flex items-center gap-2.5">
              <Switch
                data-surface-command={`toggle:${tg.id}`}
                aria-label={tg.label}
                checked={tg.checked}
                disabled={busyKey !== null}
                onCheckedChange={(checked) =>
                  void executeAction(`toggle:${tg.id}`, tg.actionID, {
                    ...(tg.payload ?? {}),
                    checked,
                  })
                }
              />
              <div className="flex flex-col">
                <span className="text-xs font-medium text-[var(--text-primary)]">{tg.label}</span>
                {tg.description && (
                  <span className="text-xs text-[var(--text-secondary)]">{tg.description}</span>
                )}
              </div>
            </div>
          ))}
        </div>
      )}

      {data?.filters && data.filters.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {data.filters.map((f) => {
            const selected = (activeFilter || data.filters?.[0]?.id || "") === f.id;
            return (
              <Button
                key={f.id}
                type="button"
                size="sm"
                aria-pressed={selected}
                variant={selected ? "default" : "outline"}
                onClick={() => setActiveFilter(f.id)}
              >
                {f.label}
              </Button>
            );
          })}
        </div>
      )}

      {statusMessage && (
        <p role="status" className="text-xs text-[var(--text-secondary)]">
          {statusMessage}
        </p>
      )}
      {loading && <p className="text-xs text-[var(--text-secondary)]">{t("loading")}</p>}
      {loadFailed && (
        <InlineAlert tone="danger">
          {t("pluginSurfaceLoadFailed")}{" "}
          <Button type="button" variant="outline" size="sm" onClick={() => void runQuery()}>
            {t("tryAgain")}
          </Button>
        </InlineAlert>
      )}

      {!loading && !loadFailed && data && data.items.length === 0 && (
        <p className="text-sm text-[var(--text-secondary)]">
          {data.emptyMessage || t("pluginSurfaceEmpty")}
        </p>
      )}

      {!loading && !loadFailed && data && data.items.length > 0 && (
        <ul className="grid grid-cols-[repeat(auto-fit,minmax(min(100%,16rem),1fr))] gap-3">
          {data.items.map((item, index) => {
            const titleId = `${itemPrefix}-title-${index}`;
            const prompting = promptTarget?.itemId === item.id;
            return (
              <li
                key={item.id || item.title}
                className="flex min-w-0 flex-col justify-between [overflow-wrap:anywhere] gap-3 rounded-xl border border-[var(--border-hairline)] bg-[var(--bg-elevated)] p-3"
              >
                <div className="flex gap-3">
                  {item.imageURL && (
                    <img
                      src={item.imageURL}
                      alt=""
                      className="h-20 w-14 shrink-0 rounded object-cover"
                      loading="lazy"
                    />
                  )}
                  <div className="flex min-w-0 flex-1 flex-col gap-1">
                    <div className="flex flex-wrap items-start justify-between gap-1.5">
                      <h4
                        id={titleId}
                        className="line-clamp-2 text-sm font-semibold text-[var(--text-primary)]"
                      >
                        {item.title}
                      </h4>
                      {item.badgeLabel && (
                        <Badge variant="outline" className={badgeClassForTone(item.badgeTone)}>
                          {item.badgeLabel}
                        </Badge>
                      )}
                    </div>
                    {item.subtitle && (
                      <p className="text-xs text-[var(--text-secondary)]">{item.subtitle}</p>
                    )}
                    {item.description && (
                      <p className="line-clamp-3 text-xs text-[var(--text-secondary)]">
                        {item.description}
                      </p>
                    )}
                    {item.meta && item.meta.length > 0 && (
                      <div className="mt-1 flex flex-wrap gap-1.5">
                        {item.meta.map((m) => (
                          <span
                            key={`${m.label}:${m.value}`}
                            className="min-w-0 rounded border border-[var(--border-hairline)] px-1.5 py-0.5 text-xs text-[var(--text-secondary)]"
                          >
                            {m.label}: {m.value}
                          </span>
                        ))}
                      </div>
                    )}
                  </div>
                </div>

                {prompting && promptTarget ? (
                  <div className="flex flex-col gap-2 border-t border-[var(--border-hairline)] pt-2">
                    {promptTarget.action.confirmMessage && (
                      <p id={rowWarning} className="text-xs text-[var(--text-secondary)]">
                        {promptTarget.action.confirmMessage}
                      </p>
                    )}
                    {promptTarget.action.promptLabel && (
                      <>
                        {" "}
                        <Label htmlFor={rowInput}>{promptTarget.action.promptLabel}</Label>
                        <Input
                          id={rowInput}
                          aria-describedby={
                            promptTarget.action.confirmMessage ? rowWarning : undefined
                          }
                          ref={focusRow}
                          value={promptTarget.note}
                          onChange={(e) =>
                            setPromptTarget({ ...promptTarget, note: e.target.value })
                          }
                        />
                      </>
                    )}
                    <div className="flex flex-wrap gap-2">
                      <Button
                        aria-describedby={
                          promptTarget.action.confirmMessage ? rowWarning : undefined
                        }
                        type="button"
                        size="sm"
                        disabled={busyKey !== null}
                        onClick={() =>
                          void executeAction(
                            `${item.id}:${promptTarget.action.id}`,
                            promptTarget.action.id,
                            promptTarget.action.payload,
                            promptTarget.note,
                          )
                        }
                      >
                        {promptTarget.action.label}
                      </Button>
                      <Button
                        aria-describedby={
                          promptTarget.action.confirmMessage ? rowWarning : undefined
                        }
                        type="button"
                        size="sm"
                        variant="outline"
                        disabled={busyKey !== null}
                        ref={promptTarget.action.promptLabel ? undefined : focusRow}
                        onClick={() => {
                          returnTo.current = { itemId: item.id, actionId: promptTarget.action.id };
                          setPromptTarget(null);
                        }}
                      >
                        {t("cancel")}
                      </Button>
                    </div>
                  </div>
                ) : (
                  <div className="flex flex-wrap items-center gap-2 border-t border-[var(--border-hairline)] pt-2">
                    {item.mediaID && (
                      <Link
                        aria-describedby={titleId}
                        to={`/media/${encodeURIComponent(item.mediaID)}`}
                        className="rounded-md border border-[var(--border-control-quiet)] bg-[color-mix(in_srgb,var(--text-primary)_4%,transparent)] px-2.5 py-1 text-xs font-medium text-[var(--text-primary)] hover:bg-[var(--bg-surface)] contrast-more:border-[var(--border-control)]"
                      >
                        {t("pluginSurfaceOpenInLibrary")}
                      </Link>
                    )}
                    {item.actions?.map((action) => (
                      <Button
                        key={action.id}
                        data-surface-command={`${item.id}:${action.id}`}
                        aria-describedby={titleId}
                        type="button"
                        size="sm"
                        variant={
                          action.tone === "danger"
                            ? "destructive"
                            : action.tone === "primary"
                              ? "default"
                              : "outline"
                        }
                        disabled={action.disabled || busyKey !== null}
                        ref={(node) => {
                          if (
                            node &&
                            returnTo.current?.itemId === item.id &&
                            returnTo.current.actionId === action.id
                          ) {
                            returnTo.current = null;
                            node.focus();
                          }
                        }}
                        onClick={() => onItemActionClick(item, action)}
                      >
                        {action.label}
                      </Button>
                    ))}
                  </div>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}
