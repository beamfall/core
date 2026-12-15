import { useState } from "react";
import { Button } from "@/components/ui/button";
import { NativeSelect } from "@/components/ui/select";
import { switchHomeFocus } from "@/lib/graphql/homeFocus";
import type { HomeFocusState } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { requestManifestRefresh } from "@/lib/manifestRefresh";

export function HomeFocusSwitcher({ focus }: { focus: HomeFocusState }) {
  const t = useT();
  const [pending, setPending] = useState(false);
  const [failed, setFailed] = useState(false);

  async function choose(modeID: string) {
    setPending(true);
    setFailed(false);
    try {
      await switchHomeFocus(modeID);
      requestManifestRefresh();
    } catch {
      setFailed(true);
    } finally {
      setPending(false);
    }
  }

  return (
    <div className="mr-auto flex flex-wrap items-center gap-2">
      <span aria-live="polite" className="rounded-full border border-border px-3 py-1 text-sm">
        {t("homeFocusCurrent", { name: focus.activeMode?.name ?? t("homeFocusNormal") })}
      </span>
      <NativeSelect
        aria-label={t("homeFocusSwitch")}
        size="sm"
        disabled={pending}
        value=""
        onChange={(event) => void choose(event.currentTarget.value)}
      >
        <option value="" disabled>
          {t("homeFocusSwitch")}
        </option>
        {focus.modes.map((mode) => (
          <option key={mode.id} value={mode.id}>
            {mode.name}
          </option>
        ))}
      </NativeSelect>
      {focus.manual && (
        <Button variant="ghost" size="sm" disabled={pending} onClick={() => void choose("")}>
          {t("homeFocusBack")}
        </Button>
      )}
      {failed && (
        <span role="alert" className="text-sm">
          {t("homeFocusSwitchFailed")}
        </span>
      )}
    </div>
  );
}
