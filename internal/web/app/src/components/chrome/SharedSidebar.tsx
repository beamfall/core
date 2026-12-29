import { Layers, Merge, Server, Settings2 } from "lucide-react";
import { type CSSProperties, type ReactNode, useState } from "react";
import { Link, useLocation, useNavigate } from "react-router";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import {
  type Binding,
  compatible,
  local,
  type Member,
  memberKey,
  memberPath,
  mergedLibraries,
  peers,
  resolveBinding,
  useDirectory,
} from "@/lib/circleDirectory";
import { useT } from "@/lib/i18n";
import { libraryIcon } from "@/lib/libraryIcons";
import { useSession } from "@/lib/session";
import {
  classifyLibraryModality,
  type ExperienceMode,
  withExperienceModeParam,
} from "./experienceLens";
import { ServerSection } from "./ServerSection";

function EditBindings({ close }: { close: () => void }) {
  const t = useT();
  const { members, bindings, save, saving, bindingState } = useDirectory();
  const location = useLocation();
  const navigate = useNavigate();
  const groups = mergedLibraries(members, bindings);
  const active = groups.find(
    (g) => location.pathname.split("/").slice(0, 3).join("/") === "/merged/" + g.id,
  );
  const [original, setOriginal] = useState<Binding | undefined>(active);
  const id = original?.id ?? "";
  const automatic = id.startsWith("auto.");
  const [name, setName] = useState(active?.name ?? "");
  const [keys, setKeys] = useState<string[]>(active?.keys ?? []);
  const [error, setError] = useState("");
  const restored =
    original && !automatic
      ? mergedLibraries(
          members,
          bindings.filter((b) => b.id !== id),
        ).find(
          (g) =>
            g.id.startsWith("auto.") &&
            g.plugin === original.plugin &&
            g.keys.some((k) => original.keys.includes(k)),
        )
      : undefined;
  const selected = members.filter((m) => keys.includes(memberKey(m)));
  function edit(b?: Binding) {
    setOriginal(b);
    setError("");
    setName(b?.name ?? "");
    setKeys(b?.keys ?? []);
  }
  async function commit(next?: Binding) {
    try {
      await save(automatic ? undefined : original, next);
      if (id && active?.id === id && next?.id !== id) {
        const destination = next ?? restored;
        navigate(destination ? "/merged/" + destination.id : "/", { replace: true });
      }
      close();
    } catch (e) {
      if (e instanceof Error && e.message.includes("circle_bindings_changed")) {
        setError(t("circleBindingsChanged"));
      } else if (e instanceof Error && e.message.includes("preference key must be namespaced")) {
        setError(t("circleBindingUpdate"));
      } else if (
        e instanceof RangeError ||
        (e instanceof Error && e.message === "That library name is already in use.")
      ) {
        setError(t(e instanceof RangeError ? "circleBindingTooLarge" : "circleBindingDuplicate"));
      } else {
        setError(t("circleBindingSaveFailed"));
      }
    }
  }
  return (
    <DialogContent className="max-h-[85vh] overflow-auto">
      <DialogHeader>
        <DialogTitle>{t("circleMergeLibraries")}</DialogTitle>
        <DialogDescription>{t("circleMergeHelp")}</DialogDescription>
      </DialogHeader>
      <fieldset disabled={saving} className="min-w-0 space-y-4">
        <div className="flex flex-wrap gap-2">
          {groups.map((b) => (
            <Button
              key={b.id}
              aria-pressed={id === b.id}
              variant={id === b.id ? "default" : "outline"}
              onClick={() => edit(b)}
            >
              {b.name}
            </Button>
          ))}
          <Button variant={!id ? "default" : "outline"} onClick={() => edit()}>
            {t("circleNewLibrary")}
          </Button>
        </div>
        {id && (
          <p className="text-sm text-muted-foreground">
            {t(automatic ? "circleAutomatic" : "circleCustomized")}
          </p>
        )}
        <label>
          {t("circleDisplayName")}
          <Input
            value={name}
            maxLength={64}
            onChange={(e) => setName(e.target.value)}
            placeholder={t("circleExample")}
          />
        </label>
        {keys.length !== selected.length && <p role="status">{t("circleReconnect")}</p>}
        {[local, ...peers.map((p) => p.name)].map((source) => (
          <fieldset key={source}>
            <legend className="font-semibold">
              {source === local ? t("circleDevelopment") : source}
            </legend>
            {members
              .filter((m) => m.source === source && m.pluginID)
              .map((m) => {
                const key = memberKey(m);
                return (
                  <label
                    className="flex items-center gap-3 py-1.5 has-disabled:opacity-50"
                    key={key}
                  >
                    <Checkbox
                      checked={keys.includes(key)}
                      disabled={
                        !!selected.length &&
                        m.pluginID !== selected[0].pluginID &&
                        !keys.includes(key)
                      }
                      onCheckedChange={(checked) =>
                        setKeys(checked ? [...keys, key] : keys.filter((k) => k !== key))
                      }
                    />
                    {m.title}
                    <span className="ml-auto text-sm text-muted-foreground">{m.pluginID}</span>
                  </label>
                );
              })}
          </fieldset>
        ))}
        {error && <p role="alert">{error}</p>}
        <div className="flex flex-wrap justify-end gap-2">
          {id && !automatic && (
            <Button variant="outline" onClick={() => commit()}>
              {restored ? t("circleRestoreAuto", { name: restored.name }) : t("circleUnmerge")}
            </Button>
          )}
          <Button
            disabled={
              bindingState !== "ready" ||
              saving ||
              !name.trim() ||
              keys.length !== selected.length ||
              !compatible(selected) ||
              (automatic &&
                name.trim() === original?.name &&
                keys.length === original.keys.length &&
                keys.every((k) => original.keys.includes(k))) ||
              groups.some((b) => b.id !== id && b.name.toLowerCase() === name.trim().toLowerCase())
            }
            onClick={() =>
              commit({
                id: !automatic && id ? id : crypto.randomUUID(),
                name: name.trim(),
                plugin: selected[0].pluginID!,
                keys,
              })
            }
          >
            {t(saving ? "circleSaving" : "circleSave")}
          </Button>
        </div>
      </fieldset>
    </DialogContent>
  );
}
export interface SidebarOrderEntry {
  key: string;
  label: string;
  editLabel?: string;
  node: ReactNode | ((label: string) => ReactNode);
  outOfMode?: boolean;
}

export type OrderSection = (
  group: `circle:${string}`,
  label: string,
  entries: SidebarOrderEntry[],
) => { tool?: ReactNode; content: ReactNode; editing?: boolean };
const defaultSection: OrderSection = (group, _label, entries) => ({
  content:
    group === "circle:sections" ? (
      entries.map((e) => (typeof e.node === "function" ? e.node(e.label) : e.node))
    ) : (
      <ul className="bf-side-list">
        {entries
          .filter((e) => !e.outOfMode)
          .map((e) => (typeof e.node === "function" ? e.node(e.label) : e.node))}
      </ul>
    ),
});
export function SharedSidebar({
  hideServerSettings = false,
  showManagementTools = true,
  freeform = false,
  localEntries = [],
  localSection,
  lens,
  orderSection = defaultSection,
  compact = false,
  pathname,
  onNavigate,
}: {
  hideServerSettings?: boolean;
  showManagementTools?: boolean;
  freeform?: boolean;
  localEntries?: SidebarOrderEntry[];
  localSection?: ReactNode;
  lens?: ExperienceMode;
  orderSection?: OrderSection;
  compact?: boolean;
  pathname: string;
  onNavigate: () => void;
}) {
  const t = useT();
  const { members, bindings, offline, refresh, bindingState, reloadBindings } = useDirectory();
  const [edit, setEdit] = useState(false);
  const { manifest } = useSession();
  const mode = lens?.id ?? "all";
  const open = (path: string) => pathname === path || pathname.startsWith(path + "/");
  const lensPlugins = new Set(
    manifest?.libraries
      ?.filter((library) => lens?.libraryIDs.includes(library.id))
      .map((library) => library.pluginID),
  );
  function matchesLens(member: Member) {
    if (mode === "all" || open(memberPath(member))) return true;
    const hasLocalPlugin =
      member.pluginID &&
      manifest?.libraries?.some((library) => library.pluginID === member.pluginID);
    if (hasLocalPlugin) return lensPlugins.has(member.pluginID);
    const { modality } = classifyLibraryModality(member);
    return modality === null || modality === mode;
  }
  function row(
    to: string,
    label: string,
    source?: string,
    pluginID?: string | null,
    displayLabel = label,
  ) {
    const library = pluginID
      ? (manifest?.libraries?.find((l) => l.pluginID === pluginID && l.title === label && l.icon) ??
        manifest?.libraries?.find((l) => l.pluginID === pluginID && l.icon))
      : undefined;
    const Icon = libraryIcon(library?.icon);
    const avatar = source && localStorage.getItem("circles.avatar." + source);
    const active = open(to);
    return (
      <li key={to}>
        <Link
          className={"bf-side-link" + (active ? " is-active" : "")}
          aria-current={active ? "page" : undefined}
          aria-label={source ? displayLabel + " · " + source : displayLabel}
          title={source ? displayLabel + " · " + source : displayLabel}
          to={withExperienceModeParam(to, mode)}
          onClick={onNavigate}
        >
          {Icon ? (
            <span
              aria-hidden
              className="bf-side-tile"
              style={library?.accent ? ({ "--tile": library.accent } as CSSProperties) : undefined}
            >
              <Icon className="size-4" strokeWidth={2.25} />
            </span>
          ) : (
            <span className="bf-side-glyph">
              {avatar ? (
                <img src={avatar} alt="" className="size-5 rounded-full object-cover" />
              ) : source ? (
                <Server size={16} />
              ) : (
                <Layers size={17} />
              )}
            </span>
          )}
          <span className="bf-side-label">{displayLabel}</span>
        </Link>
      </li>
    );
  }
  const groups = mergedLibraries(members, bindings);
  function bindingInMode(binding: Binding) {
    if (mode === "all" || open("/merged/" + binding.id)) return true;
    const sources = resolveBinding(binding, members);
    // Keep saved routes available when their sources are temporarily offline.
    return sources.length === 0 || sources.some(matchesLens);
  }
  const mergedEntries: SidebarOrderEntry[] = groups.map((b) => ({
    key: b.id,
    label: b.name,
    outOfMode: !bindingInMode(b),
    node: (label) => row("/merged/" + b.id, b.name, undefined, b.plugin, label),
  }));
  const peerEntries = (name: string): SidebarOrderEntry[] =>
    members
      .filter((member) => member.source === name)
      .map((member) => ({
        key: member.id,
        label: member.title,
        outOfMode: !matchesLens(member),
        node: (label) => row(memberPath(member), member.title, name, member.pluginID, label),
      }));
  const scopeEntries = (entries: SidebarOrderEntry[], section: string, source: string) =>
    entries.map((entry) => ({
      ...entry,
      key: JSON.stringify([section, entry.key]),
      editLabel: entry.label + " · " + source,
    }));
  const settings = showManagementTools && (
    <Link
      className="bf-side-link"
      title={t("circleServerSettings")}
      to="/circles"
      onClick={onNavigate}
    >
      <span className="bf-side-glyph">
        <Settings2 size={16} />
      </span>
      <span className="bf-side-label">{t("circleServerSettings")}</span>
    </Link>
  );
  const mergeTool = showManagementTools && (
    <Dialog open={edit} onOpenChange={setEdit}>
      <Button
        disabled={bindingState !== "ready"}
        aria-label={t("circleMergeLibraries")}
        title={t("circleMergeLibraries")}
        className="size-7 p-0"
        variant="ghost"
        onClick={() => setEdit(true)}
      >
        <Merge size={15} />
      </Button>
      {edit && <EditBindings close={() => setEdit(false)} />}
    </Dialog>
  );
  if (freeform) {
    const list = orderSection("circle:freeform", t("sidebarEditFreeform"), [
      ...scopeEntries(localEntries, "local", t("circleDevelopment")),
      ...peers.flatMap(({ name, serverID }) =>
        scopeEntries(peerEntries(name), "peer:" + serverID, name),
      ),
      ...scopeEntries(mergedEntries, "merged", t("circleMergedLibraries")),
    ]);
    return (
      <>
        {(list.tool || mergeTool) && (
          <div className="flex items-center gap-2">
            {list.tool}
            {mergeTool}
          </div>
        )}
        {list.content}
        {(offline.length > 0 || bindingState === "failed") && (
          <Button
            variant="ghost"
            onClick={() => {
              refresh();
              reloadBindings();
            }}
          >
            {t("circleRetry")}
          </Button>
        )}
        {settings}
      </>
    );
  }

  const merged = orderSection("circle:merged", t("circleMergedLibraries"), mergedEntries);
  const mergedSection = (
    <div key="merged">
      <div className="bf-side-heading-row">
        <h2 className="bf-side-heading whitespace-normal! me-0!">{t("circleMergedLibraries")}</h2>
        <div className="mt-4 flex items-center gap-0.5 [&_.bf-side-tool]:m-0!">
          {merged.tool}
          {mergeTool}
        </div>
      </div>
      {bindingState === "failed" && (
        <div role="alert" className="px-2 text-sm">
          {t("circleSyncFailed")}{" "}
          <Button variant="ghost" onClick={reloadBindings}>
            {t("circleRetry")}
          </Button>
        </div>
      )}
      {merged.content}
    </div>
  );
  const serverSections = peers.map(({ name, serverID }) => {
    const list = orderSection(`circle:peer:${serverID}`, name, peerEntries(name));
    return {
      key: "peer:" + serverID,
      label: name,
      node: (
        <ServerSection
          key={"peer:" + serverID}
          serverID={serverID}
          label={name}
          compact={compact}
          editing={list.editing}
          tools={
            <>
              {list.tool}
              {offline.includes(name) && (
                <Button variant="ghost" onClick={refresh}>
                  {t("circleRetry")}
                </Button>
              )}
            </>
          }
        >
          {list.content}
          {peers.length === 1 && settings}
        </ServerSection>
      ),
    };
  });
  const sections = orderSection("circle:sections", t("circleReorderSections"), [
    ...(mode === "all" || groups.some(bindingInMode) || merged.editing || bindingState === "failed"
      ? [{ key: "merged", label: t("circleMergedLibraries"), node: mergedSection }]
      : []),
    ...serverSections,
    ...(localSection ? [{ key: "local", label: t("circleDevelopment"), node: localSection }] : []),
  ]);
  return (
    <>
      {sections.tool}
      {sections.editing && <h2 className="bf-side-heading">{t("circleReorderSections")}</h2>}
      {sections.content}
      {peers.length > 1 && !hideServerSettings && settings}
    </>
  );
}
