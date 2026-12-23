import "@testing-library/jest-dom/vitest";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { NavigationManifest, SessionInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { RegisterProvider } from "@/lib/register";
import { SessionProvider, useSession } from "@/lib/session";
import { type Locale, STRINGS } from "@/strings";
import { ManageArea } from ".";

const session: SessionInfo = {
  deviceRole: "manager",
  profileID: "profile-alpha",
  profile: "adult",
  revealed: false,
};

const manifest = {
  profileID: "profile-alpha",
  revealed: false,
  generatedAt: "2026-08-02T00:00:00Z",
  navigation: [],
  layouts: [],
  libraries: [],
  theme: { accentColor: "#336699" },
} satisfies NavigationManifest;

interface HeldTransport {
  operation: string;
  signal: AbortSignal;
  aborted: ReturnType<typeof vi.fn>;
}

function jsonResponse(body: unknown, status = 200): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => body,
  } as Response;
}

function queryFrom(init?: RequestInit): string {
  return JSON.parse(String(init?.body)).query as string;
}

function deferredSubtitleLanguages() {
  let resolve!: (languages: string[]) => void;
  const promise = new Promise<string[]>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

function holdUntilAbort(operation: string, signal: AbortSignal): HeldTransport & Promise<Response> {
  const aborted = vi.fn();
  signal.addEventListener("abort", aborted, { once: true });
  const pending = new Promise<Response>((_resolve, reject) => {
    signal.addEventListener(
      "abort",
      () => reject(signal.reason ?? new DOMException("Aborted", "AbortError")),
      { once: true },
    );
  });
  return Object.assign(pending, { operation, signal, aborted });
}

function installProductionTransport(authStatus: 401 | 403): HeldTransport[] {
  const held: HeldTransport[] = [];
  let sessionRequests = 0;

  vi.stubGlobal(
    "fetch",
    vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input);
      if (path === "/api/compat/handshake") {
        return Promise.resolve(
          jsonResponse({ decision: "compatible", messageClass: "compat-compatible" }),
        );
      }
      if (path.split("?")[0] === "/api/manifest") return Promise.resolve(jsonResponse(manifest));
      if (path !== "/api/graphql") throw new Error(`Unexpected production request: ${path}`);

      const query = queryFrom(init);
      if (query.includes("CurrentSession")) {
        sessionRequests++;
        return Promise.resolve(
          sessionRequests === 1
            ? jsonResponse({ data: { currentSession: session } })
            : jsonResponse({}, authStatus),
        );
      }
      if (query.includes("Profiles")) {
        return Promise.resolve(jsonResponse({ data: { profiles: [] } }));
      }
      if (query.includes("Notifications")) {
        return Promise.resolve(jsonResponse({ data: { notifications: [] } }));
      }
      for (const operation of ["Libraries", "Plugins"]) {
        if (!query.includes(operation)) continue;
        const signal = init?.signal as AbortSignal;
        const pending = holdUntilAbort(operation, signal);
        held.push(pending);
        return pending;
      }
      throw new Error(`Unexpected production GraphQL request: ${query}`);
    }),
  );

  return held;
}

function RefreshProbe() {
  const { needsEnroll, refresh, session } = useSession();
  return (
    <>
      <button type="button" onClick={() => void refresh()}>
        Refresh identity
      </button>
      <output data-testid="needs-enroll">{String(needsEnroll)}</output>
      <output data-testid="session-subtitles">{session?.subtitleLanguages?.join(", ")}</output>
    </>
  );
}

function ManageHarness({ page = "libraries", locale = "en" }: { page?: string; locale?: Locale }) {
  return (
    <MemoryRouter initialEntries={[`/manage/${page}`]}>
      <I18nProvider initialLocale={locale}>
        <RegisterProvider>
          <SessionProvider>
            <RefreshProbe />
            <Routes>
              <Route path="/manage/*" element={<ManageArea />} />
            </Routes>
          </SessionProvider>
        </RegisterProvider>
      </I18nProvider>
    </MemoryRouter>
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  document.documentElement.removeAttribute("data-register");
  document.documentElement.removeAttribute("data-theme");
});

describe("Manage production identity boundary", () => {
  it.each([401, 403] as const)(
    "aborts deferred Manage transports when identity refresh returns %s",
    async (status) => {
      const held = installProductionTransport(status);
      const user = userEvent.setup();
      render(<ManageHarness />);

      await waitFor(() => expect(held).toHaveLength(2));
      expect(held.map((request) => request.operation).sort()).toEqual(["Libraries", "Plugins"]);
      expect(new Set(held.map((request) => request.signal)).size).toBe(held.length);
      expect(held.every((request) => !request.signal.aborted)).toBe(true);
      expect(screen.getByRole("navigation", { name: "Manage" })).toBeInTheDocument();

      await user.click(screen.getByRole("button", { name: "Refresh identity" }));

      await waitFor(() => expect(screen.getByTestId("needs-enroll")).toHaveTextContent("true"));
      expect(screen.queryByRole("navigation", { name: "Manage" })).not.toBeInTheDocument();
      expect(held.every((request) => request.signal.aborted)).toBe(true);
      expect(held.every((request) => request.aborted.mock.calls.length === 1)).toBe(true);
    },
  );
});

function installProfileServer({
  switchRefusal,
  pinSetAfterLoad = false,
  rejectRosterRefresh = false,
  readSubtitleLanguages = async (languages: string[]) => languages,
}: {
  switchRefusal?: string;
  /** Sam's entry PIN is set elsewhere after the roster loaded (CORE-2906). */
  pinSetAfterLoad?: boolean;
  rejectRosterRefresh?: boolean;
  readSubtitleLanguages?: (languages: string[]) => Promise<string[]>;
} = {}) {
  const profiles = [
    { id: session.profileID, name: "Alex", kind: "adult" },
    { id: "profile-sam", name: "Sam", kind: "adult" },
  ];
  const pins = new Map<string, string>();
  if (switchRefusal) pins.set("profile-sam", "2468");
  let currentID = session.profileID;
  let subtitleLanguages = ["en"];
  const attempts: Record<string, unknown>[] = [];
  const rejectedRosterRefresh = vi.fn();

  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input);
      if (path === "/api/compat/handshake") {
        return jsonResponse({ decision: "compatible", messageClass: "compat-compatible" });
      }
      if (path.split("?")[0] === "/api/manifest")
        return jsonResponse({ ...manifest, profileID: currentID });
      if (path !== "/api/graphql") throw new Error(`Unexpected request: ${path}`);

      const { query, variables } = JSON.parse(String(init?.body)) as {
        query: string;
        variables: Record<string, unknown>;
      };
      if (query.startsWith("query CurrentSession")) {
        const languages = await readSubtitleLanguages(subtitleLanguages);
        return jsonResponse({
          data: {
            currentSession: { ...session, profileID: currentID, subtitleLanguages: languages },
          },
        });
      }
      if (query.startsWith("query Profiles")) {
        if (
          rejectRosterRefresh &&
          pins.has("profile-sam") &&
          query.includes("pictureURL") &&
          rejectedRosterRefresh.mock.calls.length === 0
        ) {
          rejectedRosterRefresh();
          throw new Error("Roster refresh failed");
        }
        const roster = query.includes("entryPinSet")
          ? profiles.map((profile) => ({ ...profile, entryPinSet: pins.has(profile.id) }))
          : profiles;
        return jsonResponse({ data: { profiles: roster } });
      }
      if (query.startsWith("query AdminSession")) {
        return jsonResponse({ data: { adminSession: { active: true } } });
      }
      if (query.startsWith("query SetupState")) {
        return jsonResponse({ data: { setupState: { adminPasswordSet: true } } });
      }
      if (query.startsWith("query CapabilityStates")) {
        return jsonResponse({ data: { capabilityStates: [] } });
      }
      if (query.startsWith("query Notifications")) {
        return jsonResponse({ data: { notifications: [] } });
      }
      if (
        query.startsWith("mutation UpdateProfile") &&
        variables.profileID === "profile-sam" &&
        typeof variables.entryPIN === "string"
      ) {
        pins.set("profile-sam", variables.entryPIN);
        return jsonResponse({ data: { updateProfile: { id: "profile-sam" } } });
      }
      if (
        query.startsWith("mutation UpdateProfile") &&
        Array.isArray(variables.subtitleLanguages)
      ) {
        subtitleLanguages = variables.subtitleLanguages;
        return jsonResponse({ data: { updateProfile: { subtitleLanguages } } });
      }
      if (query.startsWith("mutation SwitchProfile")) {
        attempts.push(variables);
        if (pinSetAfterLoad && !pins.has("profile-sam")) pins.set("profile-sam", "2468");
        const pin = pins.get(String(variables.profileID));
        if (switchRefusal || (pin && variables.pin !== pin)) {
          return jsonResponse({ errors: [{ message: switchRefusal ?? "profile PIN required" }] });
        }
        currentID = String(variables.profileID);
        return jsonResponse({ data: { switchProfile: { profileID: currentID, revealed: false } } });
      }
      throw new Error(`Unexpected GraphQL request: ${query}`);
    }),
  );
  return { attempts, rejectedRosterRefresh };
}

describe("Manage profile settings in the workspace", () => {
  it.each([false, true])(
    "switches with a PIN after setting it (roster refresh rejected: %s)",
    async (rejectRosterRefresh) => {
      const { attempts, rejectedRosterRefresh } = installProfileServer({ rejectRosterRefresh });
      const user = userEvent.setup();
      render(<ManageHarness page="profile" />);

      await user.click(await screen.findByRole("button", { name: "Sam" }));
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      await waitFor(() =>
        expect(screen.getByRole("button", { name: /^Sam/ })).toHaveAttribute(
          "aria-current",
          "true",
        ),
      );
      await user.click(screen.getByRole("button", { name: "Alex" }));
      await waitFor(() =>
        expect(screen.getByRole("button", { name: /^Alex/ })).toHaveAttribute(
          "aria-current",
          "true",
        ),
      );
      const pinFreeSwitches = [{ profileID: "profile-sam" }, { profileID: session.profileID }];
      expect(attempts).toEqual(pinFreeSwitches);

      await user.click(await screen.findByRole("button", { name: "Open settings" }));
      await user.selectOptions(await screen.findByLabelText("Profile"), "profile-sam");
      await user.type(screen.getByLabelText("New PIN"), "Ab42x7");
      await user.type(screen.getByLabelText("Confirm PIN"), "Ab42x7");
      await user.click(screen.getByRole("button", { name: "Set PIN" }));
      expect(await screen.findByText("PIN saved.")).toBeVisible();
      expect(rejectedRosterRefresh).toHaveBeenCalledTimes(Number(rejectRosterRefresh));

      const sam = screen.getByRole("button", { name: "Sam" });
      await waitFor(() => expect(sam).toBeEnabled());
      await user.click(sam);
      expect(await screen.findByRole("dialog", { name: "Hi, Sam" })).toBeVisible();
      expect(screen.getByLabelText("PIN", { exact: true })).toHaveValue("");
      expect(screen.getByRole("button", { name: "Continue" })).toBeDisabled();
      await user.click(screen.getByRole("button", { name: "Cancel" }));
      expect(attempts).toEqual(pinFreeSwitches);
      await user.click(sam);
      await user.type(screen.getByLabelText("PIN", { exact: true }), "Ab42x7");
      await user.click(screen.getByRole("button", { name: "Continue" }));

      await waitFor(() =>
        expect(screen.getByRole("button", { name: /^Sam/ })).toHaveAttribute(
          "aria-current",
          "true",
        ),
      );
      expect(attempts).toEqual([...pinFreeSwitches, { profileID: "profile-sam", pin: "Ab42x7" }]);
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    },
  );

  it("shares each confirmed subtitle save and ignores a refresh that arrives out of order", async () => {
    const readSubtitleLanguages = vi.fn(async (languages: string[]) => languages);
    installProfileServer({ readSubtitleLanguages });
    const user = userEvent.setup();
    render(<ManageHarness page="profile" />);
    await user.click(await screen.findByRole("button", { name: "Open settings" }));
    const field = await screen.findByRole("textbox", {
      name: STRINGS.en.manageProfileSubtitleLanguages,
    });
    const shared = screen.getByTestId("session-subtitles");
    expect(field).toHaveValue("en");
    expect(shared).toHaveTextContent("en");
    readSubtitleLanguages.mockClear();
    const first = deferredSubtitleLanguages();
    const second = deferredSubtitleLanguages();
    readSubtitleLanguages.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise);

    await user.clear(field);
    await user.type(field, "fr");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText(STRINGS.en.manageProfileSubtitleLanguagesSaved)).toBeVisible();
    expect(shared).toHaveTextContent("fr");

    await user.clear(field);
    await user.type(field, "es, de");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText(STRINGS.en.manageProfileSubtitleLanguagesSaved)).toBeVisible();
    expect(shared).toHaveTextContent("es, de");
    expect(readSubtitleLanguages.mock.calls).toEqual([[["fr"]], [["es", "de"]]]);

    await act(async () => second.resolve(["es", "de"]));
    await act(async () => first.resolve(["fr"]));
    expect(shared).toHaveTextContent("es, de");
  });

  it("opens the PIN prompt, not the wrong-PIN error, when a PIN was set after the roster loaded (CORE-2906)", async () => {
    const { attempts } = installProfileServer({ pinSetAfterLoad: true });
    const user = userEvent.setup();
    render(<ManageHarness page="profile" />);

    await user.click(await screen.findByRole("button", { name: "Sam" }));
    const field = await screen.findByLabelText(STRINGS.en.pin, { exact: true });
    expect(screen.queryByRole("alert")).toBeNull();
    expect(attempts).toEqual([{ profileID: "profile-sam" }]);

    await user.type(field, "2468");
    await user.click(screen.getByRole("button", { name: STRINGS.en.whosWatchingContinue }));
    await waitFor(() =>
      expect(attempts).toEqual([
        { profileID: "profile-sam" },
        { profileID: "profile-sam", pin: "2468" },
      ]),
    );
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it.each([
    ["profile PIN required", "fr", "whosWatchingPinWrong"],
    ["profile PIN attempts throttled", "de", "whosWatchingPinThrottled"],
    ["server refusal", "es", "couldNotSwitchProfile"],
  ] as const)(
    "keeps the localized switch error visible after session reload for %s",
    async (refusal, locale, reason) => {
      const { attempts } = installProfileServer({ switchRefusal: refusal });
      const user = userEvent.setup();
      const copy = STRINGS[locale];
      render(<ManageHarness page="profile" locale={locale} />);

      const sam = await screen.findByRole("button", { name: "Sam" });
      await user.click(sam);
      await user.type(screen.getByLabelText(copy.pin, { exact: true }), "0000");
      await user.click(screen.getByRole("button", { name: copy.whosWatchingContinue }));

      expect(await screen.findByRole("alert")).toHaveTextContent(copy[reason]);
      expect(sam).not.toBeInTheDocument();
      expect(attempts).toEqual([{ profileID: "profile-sam", pin: "0000" }]);
      if (reason === "couldNotSwitchProfile") {
        await user.click(screen.getByRole("button", { name: "Sam" }));
      } else {
        // A refused PIN reopens the prompt with the reason beside the field.
        expect(within(screen.getByRole("dialog")).getByRole("alert")).toBeVisible();
        expect(screen.getByLabelText(copy.pin, { exact: true })).toHaveFocus();
      }
      expect(screen.getByLabelText(copy.pin, { exact: true })).toHaveValue("");
    },
  );

  it.each([
    ["Profile PIN", /^Profile PIN /, "combobox", "Profile"],
    [
      "subtitle languages",
      /^Preferred subtitle languages for your current profile /,
      "textbox",
      STRINGS.en.manageProfileSubtitleLanguages,
    ],
  ] as const)(
    "finds %s, focuses the opener, and focuses the control when opened",
    async (query, result, role, field) => {
      installProfileServer();
      const user = userEvent.setup();
      render(<ManageHarness page="profile" />);

      const search = await screen.findByRole("searchbox", { name: "Search settings" });
      await user.type(search, query);
      const link = screen.getByRole("link", { name: result });
      expect(link).toHaveAttribute("href", "/manage/profile");
      await user.click(link);
      const opener = screen.getByRole("button", { name: "Open settings" });
      await waitFor(() => expect(opener).toHaveFocus(), { timeout: 3000 });
      await user.click(opener);

      const control = await screen.findByRole(role, { name: field });
      expect(control).toBeVisible();
      await user.type(search, query);
      await user.click(screen.getByRole("link", { name: result }));
      await waitFor(() => expect(control).toHaveFocus());
    },
  );
});
