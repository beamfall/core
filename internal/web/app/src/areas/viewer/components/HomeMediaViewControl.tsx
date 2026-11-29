import { useId, useState } from "react";
import { setHomeMediaView } from "@/lib/graphql/homeFocus";
import type { HomeMediaView } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { requestManifestRefresh } from "@/lib/manifestRefresh";

const options = [
  ["listen", "lensModeListen"],
  ["watch", "lensModeWatch"],
  ["all", "lensModeAll"],
] as const;

export function HomeMediaViewControl({ view }: { view: HomeMediaView }) {
  const t = useT();
  const group = useId();
  const [pending, setPending] = useState(false);
  const [failed, setFailed] = useState(false);

  async function choose(next: HomeMediaView) {
    if (pending) return;
    setPending(true);
    setFailed(false);
    try {
      await setHomeMediaView(next);
      requestManifestRefresh();
    } catch {
      setFailed(true);
    } finally {
      setPending(false);
    }
  }

  return (
    <div className="mr-auto flex flex-wrap items-center gap-2">
      <fieldset
        role="radiogroup"
        aria-labelledby={`${group}-label`}
        aria-busy={pending}
        className="inline-flex rounded-lg border border-border bg-muted p-0.5"
      >
        <legend id={`${group}-label`} className="sr-only">
          {t("homeMediaView")}
        </legend>
        {options.map(([value, label]) => (
          <label key={value} className="cursor-pointer">
            <input
              type="radio"
              name={group}
              value={value}
              checked={view === value}
              className="peer sr-only"
              onChange={() => void choose(value)}
              onClick={() => {
                if (view === value) void choose(value);
              }}
            />
            <span className="block rounded-md px-3 py-1 text-sm peer-checked:bg-background peer-checked:font-semibold peer-checked:shadow-sm peer-focus-visible:outline-2 peer-focus-visible:outline-ring">
              {t(label)}
            </span>
          </label>
        ))}
      </fieldset>
      {failed && <span role="alert">{t("homeMediaViewSaveFailed")}</span>}
    </div>
  );
}
