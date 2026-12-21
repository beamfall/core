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

export function ChannelChoices({
  groups,
  any,
  changed,
}: {
  groups: Map<string, string>;
  any: ReadonlySet<string>;
  changed: (keys: Set<string>) => void;
}) {
  const [open, setOpen] = useState(false);
  const [search, setSearch] = useState("");
  const [saving, setSaving] = useState(false);
  const [failed, setFailed] = useState(false);
  async function update(key: string, on: boolean) {
    setSaving(true);
    setFailed(false);
    try {
      await setClientPref(key, on ? "on" : "");
      const next = new Set(any);
      if (on) next.add(key);
      else next.delete(key);
      changed(next);
    } catch {
      setFailed(true);
    } finally {
      setSaving(false);
    }
  }
  const results = [...groups]
    .filter(([, name]) => name.toLowerCase().includes(search.trim().toLowerCase()))
    .sort((a, b) => a[1].localeCompare(b[1]));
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
              Next Up follows your profile’s progress. Turn on Any episode for shows you can watch
              in any order. Changes apply across your channels.
            </DialogDescription>
          </DialogHeader>
          <Input
            aria-label="Search shows"
            placeholder="Search shows"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
          {failed && <InlineAlert tone="warning">Could not save this rule. Try again.</InlineAlert>}
          <div className="max-h-[50vh] overflow-y-auto">
            {results.map(([id, name]) => {
              const key = choiceKey(id);
              return (
                <div key={id} className="flex items-center gap-3 border-b px-1 py-3">
                  <span className="min-w-0 flex-1 truncate text-sm" title={name}>
                    {name}
                  </span>
                  <span className="text-xs text-muted-foreground">
                    {any.has(key) ? "Any episode" : "Next Up"}
                  </span>
                  <Switch
                    aria-label={"Any episode for " + name}
                    checked={any.has(key)}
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
