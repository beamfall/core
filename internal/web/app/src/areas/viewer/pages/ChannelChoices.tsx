import { useState } from "react";
import { InlineAlert } from "@/components/layout";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { setClientPref } from "@/lib/graphql/viewer";
import { choiceKey } from "./channelProgress";
import type { Suggestion } from "./channelRecommendations";

export function ChannelChoices({
  groups,
  overrides,
  changed,
}: {
  groups: Map<string, Suggestion>;
  overrides: Map<string, boolean>;
  changed: (keys: Map<string, boolean>) => void;
}) {
  const [open, setOpen] = useState(false);
  const [search, setSearch] = useState("");
  const [saving, setSaving] = useState(false);
  const [failed, setFailed] = useState(false);
  async function update(key: string, on: boolean | null) {
    setSaving(true);
    setFailed(false);
    try {
      await setClientPref(key, on === null ? "" : on ? "on" : "off");
      const next = new Map(overrides);
      if (on !== null) next.set(key, on);
      else next.delete(key);
      changed(next);
    } catch {
      setFailed(true);
    } finally {
      setSaving(false);
    }
  }
  const [onlyAny, setOnlyAny] = useState(false);
  const choices = [...groups].map(([id, group]) => {
    const key = choiceKey(id);
    return {
      ...group,
      id,
      key,
      on: overrides.get(key) ?? group.independent,
      manual: overrides.has(key),
    };
  });
  const count = choices.filter((c) => c.on).length;
  const results = choices
    .filter((c) => (!onlyAny || c.on) && c.name.toLowerCase().includes(search.trim().toLowerCase()))
    .sort((a, b) => a.name.localeCompare(b.name));
  return (
    <>
      <Button variant="outline" onClick={() => setOpen(true)}>
        Episode rules
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Episode rules</DialogTitle>
            <DialogDescription>
              Auto uses your library plugin’s recommendation. Uncertain shows follow Next Up. Switch
              a show to override it across your channels.
            </DialogDescription>
          </DialogHeader>
          <div className="flex gap-2">
            <Button
              variant={onlyAny ? "outline" : "secondary"}
              aria-pressed={!onlyAny}
              onClick={() => setOnlyAny(false)}
            >
              All shows · {choices.length}
            </Button>
            <Button
              variant={onlyAny ? "secondary" : "outline"}
              aria-pressed={onlyAny}
              onClick={() => setOnlyAny(true)}
            >
              Any episode · {count}
            </Button>
          </div>
          <Input
            aria-label="Search shows"
            placeholder="Search shows"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
          {failed && <InlineAlert tone="warning">Could not save this rule. Try again.</InlineAlert>}
          <div className="max-h-[50vh] overflow-y-auto">
            {results.map(({ id, name, key, on, manual, reason }) => {
              return (
                <div key={id} className="flex items-center gap-3 border-b px-1 py-3">
                  <span className="min-w-0 flex-1 truncate text-sm" title={name}>
                    {name}
                  </span>
                  {manual && (
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={saving}
                      aria-label={"Restore Auto for " + name}
                      onClick={() => void update(key, null)}
                    >
                      Reset
                    </Button>
                  )}
                  <span
                    className="text-xs text-muted-foreground"
                    title={
                      manual
                        ? "Your choice"
                        : reason === "unknown"
                          ? "No clear evidence. Following progress."
                          : "Plugin recommendation · " + reason
                    }
                  >
                    {manual ? "Manual" : "Auto"} · {on ? "Any episode" : "Next Up"}
                  </span>
                  <Switch
                    aria-label={"Any episode for " + name}
                    checked={on}
                    disabled={saving}
                    onCheckedChange={(on) => void update(key, on)}
                  />
                </div>
              );
            })}
            {!results.length && (
              <p className="py-3 text-sm">No matching shows in these channels.</p>
            )}
          </div>
        </DialogContent>
      </Dialog>
    </>
  );
}
