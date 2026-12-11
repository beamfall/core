// A Profile's interface language roams through profile_client_prefs (profile.language) and is
// named to Core in Accept-Language (CORE-2124).
import { render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { getJSON, setRequestLocale } from "@/lib/api";
import { I18nProvider, useI18n } from "@/lib/i18n";
import { LanguagePrefsSync } from "./LanguagePrefsSync";

const mocks = vi.hoisted(() => ({
  fetchClientPrefs: vi.fn(),
  session: { profileID: "p1" } as { profileID: string } | null,
}));

vi.mock("@/lib/graphql/viewer", () => ({ fetchClientPrefs: mocks.fetchClientPrefs }));
vi.mock("@/lib/session", () => ({ useSession: () => ({ session: mocks.session }) }));

function ShownLocale() {
  const { locale, chosenLocale } = useI18n();
  return <output>{`${locale}:${chosenLocale ?? "browser"}`}</output>;
}

function renderSync() {
  return render(
    <I18nProvider initialLocale="en">
      <LanguagePrefsSync />
      <ShownLocale />
    </I18nProvider>,
  );
}

const fetchMock = vi.fn();

beforeEach(() => {
  mocks.fetchClientPrefs.mockReset();
  mocks.session = { profileID: "p1" };
  fetchMock.mockReset().mockResolvedValue(new Response("{}", { status: 200 }));
  vi.stubGlobal("fetch", fetchMock);
});

afterEach(() => {
  setRequestLocale(undefined);
  vi.unstubAllGlobals();
});

function sentAcceptLanguage(): string | undefined {
  const init = fetchMock.mock.calls.at(-1)?.[1] as RequestInit | undefined;
  return (init?.headers as Record<string, string> | undefined)?.["Accept-Language"];
}

describe("LanguagePrefsSync", () => {
  it("shows the Profile's stored language and names it to Core", async () => {
    mocks.fetchClientPrefs.mockResolvedValue([{ key: "profile.language", value: "fr" }]);
    renderSync();
    await waitFor(() => expect(screen.getByRole("status").textContent).toBe("fr:fr"));
    await getJSON("/api/probe");
    expect(sentAcceptLanguage()).toBe("fr");
  });

  it("leaves the browser's languages in charge when none or an unoffered one is stored", async () => {
    mocks.fetchClientPrefs.mockResolvedValue([{ key: "profile.language", value: "xx" }]);
    renderSync();
    await waitFor(() => expect(mocks.fetchClientPrefs).toHaveBeenCalled());
    await waitFor(() => expect(screen.getByRole("status").textContent).toMatch(/:browser$/));
    await getJSON("/api/probe");
    expect(sentAcceptLanguage()).toBeUndefined();
  });
});
