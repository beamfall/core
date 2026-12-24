import "@testing-library/jest-dom/vitest";
import { act, cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { NavigationManifest, SessionInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { SessionProvider, useSession } from "@/lib/session";
import { STRINGS } from "@/strings";
import { ProfileAdminSettings } from "./ProfileAdminSettings";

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

function installServer(readSubtitleLanguages: (languages: string[]) => Promise<string[]>) {
  let subtitleLanguages = ["en"];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input);
      if (path === "/api/compat/handshake") {
        return Response.json({ decision: "compatible", messageClass: "compat-compatible" });
      }
      if (path.split("?")[0] === "/api/manifest") return Response.json(manifest);
      if (path !== "/api/graphql") throw new Error(`Unexpected request: ${path}`);

      const { query, variables } = JSON.parse(String(init?.body)) as {
        query: string;
        variables: Record<string, unknown>;
      };
      if (query.startsWith("query CurrentSession")) {
        const languages = await readSubtitleLanguages(subtitleLanguages);
        return Response.json({
          data: { currentSession: { ...session, subtitleLanguages: languages } },
        });
      }
      if (query.startsWith("query Profiles")) {
        return Response.json({
          data: {
            profiles: [{ id: session.profileID, name: "Alex", kind: "adult", entryPinSet: false }],
          },
        });
      }
      if (query.startsWith("query AdminSession")) {
        return Response.json({ data: { adminSession: { active: true } } });
      }
      if (query.startsWith("query SetupState")) {
        return Response.json({ data: { setupState: { adminPasswordSet: true } } });
      }
      if (query.startsWith("mutation UpdateProfile")) {
        subtitleLanguages = variables.subtitleLanguages as string[];
        return Response.json({ data: { updateProfile: { subtitleLanguages } } });
      }
      throw new Error(`Unexpected GraphQL request: ${query}`);
    }),
  );
}

function deferredSubtitleLanguages() {
  let resolve!: (languages: string[]) => void;
  const promise = new Promise<string[]>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

function SharedSubtitles() {
  const { session: current } = useSession();
  return <output data-testid="session-subtitles">{current?.subtitleLanguages?.join(", ")}</output>;
}

function Harness() {
  return (
    <I18nProvider>
      <SessionProvider>
        <SharedSubtitles />
        <ProfileAdminSettings />
      </SessionProvider>
    </I18nProvider>
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("ProfileAdminSettings with the real session", () => {
  it("shares each confirmed subtitle save and ignores a refresh that arrives out of order", async () => {
    const readSubtitleLanguages = vi.fn(async (languages: string[]) => languages);
    installServer(readSubtitleLanguages);
    const user = userEvent.setup();
    render(<Harness />);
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
});
