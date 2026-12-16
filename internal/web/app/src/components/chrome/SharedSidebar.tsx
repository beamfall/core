import { Layers, Merge, Server, Settings2 } from "lucide-react";
import { useState } from "react";
import { Link } from "react-router";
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
  memberKey,
  memberPath,
  peers,
  useDirectory,
} from "@/lib/circleDirectory";
import { useT } from "@/lib/i18n";

function EditBindings({ close }: { close: () => void }) {
  const t = useT();
  const { members, bindings, save, saving, bindingState } = useDirectory();
  const [original, setOriginal] = useState<Binding>();
  const id = original?.id ?? "";
  const [name, setName] = useState("");
  const [keys, setKeys] = useState<string[]>([]);
  const [error, setError] = useState("");
  const selected = members.filter((m) => keys.includes(memberKey(m)));
  function edit(b?: Binding) {
    setOriginal(b);
    setError("");
    setName(b?.name ?? "");
    setKeys(b?.keys ?? []);
  }
  async function commit(next?: Binding) {
    try {
      await save(original, next);
      close();
    } catch (e) {
      if (e instanceof Error && e.message.includes("changed on another device")) {
        setError("Merged libraries changed on another device. Reopen the editor to review them.");
      } else if (e instanceof Error && e.message.includes("preference key must be namespaced")) {
        setError("Update the development server to save merged libraries.");
      } else if (
        e instanceof RangeError ||
        (e instanceof Error && e.message === "That library name is already in use.")
      ) {
        setError(e.message);
      } else {
        setError("Couldn’t save to your profile. Check the connection and retry.");
      }
    }
  }
  return (
    <DialogContent className="max-h-[85vh] overflow-auto">
      <DialogHeader>
        <DialogTitle>{t("circleMergeLibraries")}</DialogTitle>
        <DialogDescription>
          Choose libraries using the same plugin. Changes follow your profile on devices that
          support Circles.
        </DialogDescription>
      </DialogHeader>
      <fieldset disabled={saving} className="min-w-0 space-y-4">
        <div className="flex flex-wrap gap-2">
          {bindings.map((b) => (
            <Button
              key={b.id}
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
        <label>
          {t("circleDisplayName")}
          <Input
            value={name}
            maxLength={64}
            onChange={(e) => setName(e.target.value)}
            placeholder="Movies"
          />
        </label>
        {keys.length !== selected.length && (
          <p role="status">Some members are unavailable. Reconnect before editing this group.</p>
        )}
        {[local, ...peers.map((p) => p.name)].map((source) => (
          <fieldset key={source}>
            <legend className="font-semibold">{source}</legend>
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
          {id && (
            <Button variant="outline" onClick={() => commit()}>
              {t("circleUnmerge")}
            </Button>
          )}
          <Button
            disabled={
              bindingState !== "ready" ||
              saving ||
              !name.trim() ||
              keys.length !== selected.length ||
              !compatible(selected) ||
              bindings.some(
                (b) => b.id !== id && b.name.toLowerCase() === name.trim().toLowerCase(),
              )
            }
            onClick={() =>
              commit({
                id: id || crypto.randomUUID(),
                name: name.trim(),
                plugin: selected[0].pluginID!,
                keys,
              })
            }
          >
            {saving ? "Saving…" : "Save library"}
          </Button>
        </div>
      </fieldset>
    </DialogContent>
  );
}
export function SharedSidebar({
  pathname,
  onNavigate,
}: {
  pathname: string;
  onNavigate: () => void;
}) {
  const t = useT();
  const { members, bindings, offline, refresh, bindingState, reloadBindings } = useDirectory();
  const [edit, setEdit] = useState(false);
  function row(to: string, label: string, source?: string) {
    const avatar = source && localStorage.getItem("circles.avatar." + source);
    const active = pathname === to;
    return (
      <li key={to}>
        <Link
          className={"bf-side-link" + (active ? " is-active" : "")}
          aria-current={active ? "page" : undefined}
          aria-label={source ? label + " · " + source : label}
          title={source ? label + " · " + source : label}
          to={to}
          onClick={onNavigate}
        >
          <span className="bf-side-glyph">
            {avatar ? (
              <img src={avatar} alt="" className="size-5 rounded-full object-cover" />
            ) : source ? (
              <Server size={16} />
            ) : (
              <Layers size={17} />
            )}
          </span>
          <span className="bf-side-label">{label}</span>
        </Link>
      </li>
    );
  }
  return (
    <>
      <div className="bf-side-heading-row">
        <h2 className="bf-side-heading">{t("circleMergedLibraries")}</h2>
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
      </div>
      {bindingState === "failed" && (
        <div role="alert" className="px-2 text-sm">
          Profile sync unavailable.{" "}
          <Button variant="ghost" onClick={reloadBindings}>
            {t("circleRetry")}
          </Button>
        </div>
      )}
      <ul className="bf-side-list">{bindings.map((b) => row("/merged/" + b.id, b.name))}</ul>
      {peers.map(({ name }) => (
        <div key={name}>
          <div className="bf-side-heading-row">
            <h2 className="bf-side-heading">{name}</h2>
            {offline.includes(name) && (
              <Button variant="ghost" onClick={refresh}>
                {t("circleRetry")}
              </Button>
            )}
          </div>
          <ul className="bf-side-list">
            {members.filter((m) => m.source === name).map((m) => row(memberPath(m), m.title, name))}
          </ul>
        </div>
      ))}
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
    </>
  );
}
