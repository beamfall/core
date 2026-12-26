// feature:profile-settings
import type { ReactNode } from "react";
import "@testing-library/jest-dom/vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setAdvancedSettings } from "@/lib/advancedSettings";
import {
  clearAllMutes,
  fetchClientPrefs,
  fetchCurrentSession,
  fetchMetadataCredits,
  fetchMutes,
  fetchProfileEntryPins,
  fetchThemes,
  setClientPref,
} from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { RegisterProvider } from "@/lib/register";
import { useSession } from "@/lib/session";
import { ProfileSettingsPage } from "./ProfileSettingsPage";

vi.mock("@/components/chrome/AppShell", () => ({
  AppShell: ({ children }: { children: ReactNode }) => <>{children}</>,
}));

const THEME_TIMES = {
  createdAt: "2026-12-01T00:00:00Z",
  updatedAt: "2026-12-01T00:00:00Z",
  repairs: [],
};

vi.mock("@/lib/graphql", () => ({
  fetchClientPrefs: vi.fn(),
  fetchMutes: vi.fn(async () => []),
  setMute: vi.fn(async () => undefined),
  clearMute: vi.fn(async () => undefined),
  clearAllMutes: vi.fn(async () => 0),
  fetchMetadataCredits: vi.fn(),
  fetchThemes: vi.fn(async () => []),
  setClientPref: vi.fn(),
  fetchCurrentSession: vi.fn(),
  fetchProfileEntryPins: vi.fn(),
  setProfileEntryPin: vi.fn(),
  setProfileSubtitleLanguages: vi.fn(),
  setRevealPin: vi.fn(),
}));

vi.mock("@/lib/session", () => ({
  useSession: vi.fn(),
  useViewerIdentity: () => "p1",
}));

Element.prototype.hasPointerCapture ??= () => false;
Element.prototype.setPointerCapture ??= () => {};
Element.prototype.releasePointerCapture ??= () => {};
Element.prototype.scrollIntoView ??= () => {};

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((r) => {
    resolve = r;
  });
  return { promise, resolve };
}

function setProfileKind(
  kind: "adult" | "managed",
  profileID = "p1",
  more: { isManager?: boolean; revealed?: boolean } = {},
) {
  vi.mocked(useSession).mockReturnValue({
    session: { deviceRole: "manager", profileID, profile: kind, revealed: false },
    profiles: [{ id: profileID, name: "Robin", kind }],
    refreshProfiles: vi.fn().mockResolvedValue(undefined),
    ...more,
  } as unknown as ReturnType<typeof useSession>);
}

beforeEach(() => {
  vi.mocked(fetchClientPrefs).mockReset();
  vi.mocked(fetchMutes).mockReset().mockResolvedValue([]);
  vi.mocked(clearAllMutes).mockClear();
  vi.mocked(setClientPref).mockReset();
  vi.mocked(fetchClientPrefs).mockResolvedValue([{ key: "autoskip.intro", value: "on" }]);
  vi.mocked(setClientPref).mockResolvedValue({ key: "autoskip.recap" });
  vi.mocked(fetchMetadataCredits).mockReset();
  vi.mocked(fetchMetadataCredits).mockResolvedValue([]);
  vi.mocked(fetchThemes).mockReset().mockResolvedValue([]);
  setProfileKind("adult");
});

afterEach(() => {
  localStorage.clear();
  setAdvancedSettings(false);
});

async function showAdvanced(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByRole("switch", { name: "Show advanced settings" }));
}

function renderPage() {
  return render(
    <MemoryRouter>
      <I18nProvider>
        <RegisterProvider>
          <ProfileSettingsPage />
        </RegisterProvider>
      </I18nProvider>
    </MemoryRouter>,
  );
}

// A long user-event flow: it runs in well under a second alone but can pass 5s
// when the machine is oversubscribed (two vitest runs at once), so it gets its
// own budget rather than a raised global timeout (CORE-2890).
const SLOW_FLOW_TIMEOUT = 15_000;

describe("ProfileSettingsPage", () => {
  it("sets each skip direction and can disable smart rewind", async () => {
    vi.mocked(fetchClientPrefs).mockResolvedValue([{ key: "playback.skip-interval", value: "45" }]);
    const user = userEvent.setup();
    renderPage();
    await showAdvanced(user);

    for (const [label, key, option] of [
      ["Skip back", "playback.skip-back", "15s"],
      ["Skip forward", "playback.skip-forward", "Media default"],
    ]) {
      const select = screen.getByRole("combobox", { name: label });
      expect(select).toHaveTextContent("45");
      await user.click(select);
      await user.click(await screen.findByRole("option", { name: option }));
      expect(setClientPref).toHaveBeenCalledWith(key, key.endsWith("back") ? "15" : "default");
    }

    const rewind = screen.getByRole("switch", { name: "Smart rewind for spoken audio" });
    expect(rewind).toBeChecked();
    await user.click(rewind);
    expect(setClientPref).toHaveBeenCalledWith("playback.smart-rewind", "off");
    expect(rewind).not.toBeChecked();
  });

  it("hydrates toggles from clientPrefs and persists a self-service change", async () => {
    const user = userEvent.setup();
    renderPage();

    const intro = await screen.findByRole("switch", { name: "Skip intros" });
    expect(intro).toBeChecked();

    await user.click(screen.getByRole("switch", { name: "Skip recaps" }));
    expect(setClientPref).toHaveBeenCalledWith("autoskip.recap", "on");
  });

  it("turns Hide watched on and shows every hidden item again (CORE-2836)", async () => {
    vi.mocked(fetchMutes).mockResolvedValue([
      {
        kind: "entity",
        targetID: "show-1",
        includeDescendants: true,
        mutedAt: "2026-11-20T00:00:00Z",
      },
      { kind: "media", targetID: "m1", includeDescendants: false, mutedAt: "2026-11-20T00:00:00Z" },
    ]);
    const user = userEvent.setup();
    renderPage();

    await user.click(await screen.findByRole("switch", { name: "Hide watched" }));
    expect(setClientPref).toHaveBeenCalledWith("profile.hide-watched", "on");

    expect(await screen.findByText("Hidden: 2")).toBeInTheDocument();
    vi.mocked(fetchMutes).mockResolvedValue([]);
    await user.click(screen.getByRole("button", { name: "Unhide all" }));
    expect(clearAllMutes).toHaveBeenCalledOnce();
    expect(await screen.findByText("Hidden: 0")).toBeInTheDocument();
  });

  it("turns the spoiler guard off with its stored key, on by default (CORE-3057)", async () => {
    const user = userEvent.setup();
    renderPage();

    const guard = await screen.findByRole("switch", { name: "Hide details of unwatched items" });
    expect(guard).toBeChecked();
    await user.click(guard);
    expect(setClientPref).toHaveBeenCalledWith("profile.show-unplayed-details", "on");
  });

  it("clears a boolean preference with an empty value", async () => {
    const user = userEvent.setup();
    renderPage();

    await user.click(await screen.findByRole("switch", { name: "Skip intros" }));
    expect(setClientPref).toHaveBeenCalledWith("autoskip.intro", "");
  });

  it("turns on pre-play and then offers the suggested-item count (CORE-1701)", async () => {
    vi.mocked(setClientPref).mockResolvedValue({ key: "preplay.enabled" });
    const user = userEvent.setup();
    renderPage();

    const toggle = await screen.findByRole("switch", { name: "Play intros and previews first" });
    expect(toggle).not.toBeChecked();
    expect(screen.queryByLabelText("Previews before a title")).toBeNull();

    await user.click(toggle);
    expect(setClientPref).toHaveBeenCalledWith("preplay.enabled", "on");

    await user.click(await screen.findByLabelText("Previews before a title"));
    await user.click(await screen.findByRole("option", { name: "4" }));
    expect(setClientPref).toHaveBeenCalledWith("preplay.extras", "4");
  });

  it("re-skins with a theme preset, saves it to the Profile and keeps the scheme on the device (CORE-1179)", async () => {
    const user = userEvent.setup();
    renderPage();

    await user.click(await screen.findByLabelText("Theme"));
    await user.click(await screen.findByRole("option", { name: "Moss" }));
    expect(setClientPref).toHaveBeenCalledWith("theme.preset", "moss");
    expect(document.documentElement.style.getPropertyValue("--theme-dark-accent")).not.toBe("");

    await user.click(screen.getByLabelText("Color scheme"));
    await user.click(await screen.findByRole("option", { name: "Light" }));
    expect(document.documentElement.dataset.theme).toBe("light");
    expect(setClientPref).toHaveBeenCalledTimes(1);
    expect(JSON.parse(localStorage.getItem("beamfall.web.appearance.v1") ?? "{}")).toEqual({
      scheme: "light",
      preset: "moss",
    });
    localStorage.clear();
    delete document.documentElement.dataset.theme;
  });

  it("rolls the theme preset back when the save fails (CORE-1179)", async () => {
    const user = userEvent.setup();
    vi.mocked(setClientPref).mockRejectedValue(new Error("offline"));
    renderPage();

    await user.click(await screen.findByLabelText("Theme"));
    await user.click(await screen.findByRole("option", { name: "Moss" }));
    expect(setClientPref).toHaveBeenCalledWith("theme.preset", "moss");
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem("beamfall.web.appearance.v1") ?? "{}").preset).toBe(
        "beamfall",
      ),
    );
    expect(screen.getByLabelText("Theme")).not.toHaveTextContent("Moss");
    localStorage.clear();
  });

  it(
    "keeps a newer saved theme when an older save fails afterwards (CORE-1179)",
    async () => {
      const user = userEvent.setup();
      let failMoss: (error: Error) => void = () => {};
      vi.mocked(setClientPref)
        .mockImplementationOnce(
          () =>
            new Promise((_, reject) => {
              failMoss = reject;
            }),
        )
        .mockResolvedValueOnce(undefined as never);
      renderPage();

      await user.click(await screen.findByLabelText("Theme"));
      await user.click(await screen.findByRole("option", { name: "Moss" }));
      await user.click(screen.getByLabelText("Theme"));
      await user.click(await screen.findByRole("option", { name: "Tide" }));
      expect(setClientPref).toHaveBeenLastCalledWith("theme.preset", "tide");
      await waitFor(() => expect(screen.getByLabelText("Theme")).toHaveTextContent("Tide"));

      failMoss(new Error("offline"));
      await waitFor(() => expect(screen.getByRole("alert")).toBeTruthy());
      expect(screen.getByLabelText("Theme")).toHaveTextContent("Tide");
      expect(JSON.parse(localStorage.getItem("beamfall.web.appearance.v1") ?? "{}").preset).toBe(
        "tide",
      );
      localStorage.clear();
    },
    SLOW_FLOW_TIMEOUT,
  );

  it(
    "shows an older theme save that succeeds after the newest one failed (CORE-1179)",
    async () => {
      const user = userEvent.setup();
      let saveMoss: () => void = () => {};
      vi.mocked(setClientPref)
        .mockImplementationOnce(
          () =>
            new Promise((resolve) => {
              saveMoss = () => resolve(undefined as never);
            }),
        )
        .mockRejectedValueOnce(new Error("offline"));
      renderPage();

      await user.click(await screen.findByLabelText("Theme"));
      await user.click(await screen.findByRole("option", { name: "Moss" }));
      await user.click(screen.getByLabelText("Theme"));
      await user.click(await screen.findByRole("option", { name: "Tide" }));
      await waitFor(() => expect(screen.getByRole("alert")).toBeTruthy());
      await waitFor(() => expect(screen.getByLabelText("Theme")).not.toHaveTextContent("Tide"));

      saveMoss();
      await waitFor(() => expect(screen.getByLabelText("Theme")).toHaveTextContent("Moss"));
      expect(JSON.parse(localStorage.getItem("beamfall.web.appearance.v1") ?? "{}").preset).toBe(
        "moss",
      );
      localStorage.clear();
    },
    SLOW_FLOW_TIMEOUT,
  );

  it(
    "re-saves the newest theme when an older save lands after it (CORE-2153)",
    async () => {
      const user = userEvent.setup();
      let saveMoss: () => void = () => {};
      vi.mocked(setClientPref)
        .mockImplementationOnce(
          () =>
            new Promise((resolve) => {
              saveMoss = () => resolve(undefined as never);
            }),
        )
        .mockResolvedValueOnce(undefined as never);
      renderPage();

      await user.click(await screen.findByLabelText("Theme"));
      await user.click(await screen.findByRole("option", { name: "Moss" }));
      await user.click(screen.getByLabelText("Theme"));
      await user.click(await screen.findByRole("option", { name: "Tide" }));
      await waitFor(() => expect(setClientPref).toHaveBeenCalledTimes(2));

      saveMoss();
      await waitFor(() => expect(setClientPref).toHaveBeenCalledTimes(3));
      expect(setClientPref).toHaveBeenLastCalledWith("theme.preset", "tide");
      expect(screen.getByLabelText("Theme")).toHaveTextContent("Tide");
      localStorage.clear();
    },
    SLOW_FLOW_TIMEOUT,
  );

  it(
    "lists the Profile's saved themes, applies one through theme.selected, and a preset clears it (CORE-1184)",
    async () => {
      const user = userEvent.setup();
      vi.mocked(fetchThemes).mockResolvedValue([
        {
          themeID: "t1",
          document: JSON.stringify({
            schema_version: 3,
            name: "Dusk",
            color_overrides: { dark: { accent: "#e07a5f" }, light: { accent: "#e07a5f" } },
          }),
          selected: false,
          ...THEME_TIMES,
        },
        { themeID: "t2", document: '{"schema_version":3}', selected: false, ...THEME_TIMES },
      ]);
      vi.mocked(setClientPref).mockResolvedValue(undefined as never);
      renderPage();

      await user.click(await screen.findByLabelText("Theme"));
      expect(await screen.findByRole("option", { name: "Custom theme 2" })).toBeTruthy();
      await user.click(await screen.findByRole("option", { name: "Dusk" }));
      expect(setClientPref).toHaveBeenCalledWith("theme.selected", "t1");
      expect(setClientPref).toHaveBeenCalledTimes(1);
      expect(document.documentElement.style.getPropertyValue("--theme-dark-accent")).toBe(
        "#e07a5f",
      );
      await waitFor(() => expect(screen.getByLabelText("Theme")).toHaveTextContent("Dusk"));

      await user.click(screen.getByLabelText("Theme"));
      await user.click(await screen.findByRole("option", { name: "Tide" }));
      await waitFor(() => expect(setClientPref).toHaveBeenCalledWith("theme.selected", ""));
      expect(setClientPref).toHaveBeenCalledWith("theme.preset", "tide");
      expect(screen.getByLabelText("Theme")).toHaveTextContent("Tide");
      expect(JSON.parse(localStorage.getItem("beamfall.web.appearance.v1") ?? "{}")).toEqual({
        scheme: "dark",
        preset: "tide",
      });
      localStorage.clear();
    },
    SLOW_FLOW_TIMEOUT,
  );

  it(
    "applies bfp plugin skins through theme.preset (never theme.selected) and clears cleanly back to a preset",
    async () => {
      const user = userEvent.setup();
      vi.mocked(fetchThemes).mockResolvedValue([
        {
          themeID: "bfp:demo.pack:sunset",
          document: JSON.stringify({
            schema_version: 3,
            name: "Sunset Skin",
            color_overrides: { dark: { "bg-root": "#101018" } },
          }),
          selected: false,
          ...THEME_TIMES,
        },
      ]);
      vi.mocked(setClientPref).mockResolvedValue(undefined as never);
      renderPage();

      await user.click(await screen.findByLabelText("Theme"));
      await user.click(await screen.findByRole("option", { name: "Sunset Skin" }));
      await waitFor(() =>
        expect(setClientPref).toHaveBeenCalledWith("theme.preset", "bfp:demo.pack:sunset"),
      );
      expect(setClientPref).not.toHaveBeenCalledWith("theme.selected", "bfp:demo.pack:sunset");
      expect(setClientPref).toHaveBeenCalledTimes(1);
      expect(document.documentElement.style.getPropertyValue("--theme-dark-bg-root")).toBe(
        "#101018",
      );
      expect(screen.getByLabelText("Theme")).toHaveTextContent("Sunset Skin");

      vi.mocked(setClientPref).mockClear();
      await user.click(screen.getByLabelText("Theme"));
      await user.click(await screen.findByRole("option", { name: "Tide" }));
      await waitFor(() => expect(setClientPref).toHaveBeenCalledWith("theme.preset", "tide"));
      expect(setClientPref).not.toHaveBeenCalledWith("theme.selected", "");
      expect(setClientPref).toHaveBeenCalledTimes(1);
      expect(screen.getByLabelText("Theme")).toHaveTextContent("Tide");
      expect(JSON.parse(localStorage.getItem("beamfall.web.appearance.v1") ?? "{}")).toEqual({
        scheme: "dark",
        preset: "tide",
      });
      localStorage.clear();
    },
    SLOW_FLOW_TIMEOUT,
  );

  it(
    "does not clear theme.selected when saving a bfp plugin skin preset fails",
    async () => {
      const user = userEvent.setup();
      vi.mocked(fetchThemes).mockResolvedValue([
        {
          themeID: "t1",
          document: JSON.stringify({
            schema_version: 3,
            name: "Dusk",
            color_overrides: { dark: { accent: "#e07a5f" }, light: { accent: "#e07a5f" } },
          }),
          selected: true,
          ...THEME_TIMES,
        },
        {
          themeID: "bfp:demo.pack:sunset",
          document: JSON.stringify({
            schema_version: 3,
            name: "Sunset Skin",
            color_overrides: { dark: { "bg-root": "#101018" } },
          }),
          selected: false,
          ...THEME_TIMES,
        },
      ]);
      vi.mocked(setClientPref).mockImplementation(async (key) => {
        if (key === "theme.preset") throw new Error("write failed");
        return undefined as never;
      });
      renderPage();

      await user.click(await screen.findByLabelText("Theme"));
      await user.click(await screen.findByRole("option", { name: "Dusk" }));
      vi.mocked(setClientPref).mockClear();

      await user.click(screen.getByLabelText("Theme"));
      await user.click(await screen.findByRole("option", { name: "Sunset Skin" }));
      await waitFor(() =>
        expect(setClientPref).toHaveBeenCalledWith("theme.preset", "bfp:demo.pack:sunset"),
      );
      expect(setClientPref).not.toHaveBeenCalledWith("theme.selected", "");
      localStorage.clear();
    },
    SLOW_FLOW_TIMEOUT,
  );

  it("picks an accent over the theme, saves it to the Profile and clears it (CORE-1184)", async () => {
    const user = userEvent.setup();
    vi.mocked(setClientPref).mockResolvedValue(undefined as never);
    renderPage();

    const group = await screen.findByRole("radiogroup", { name: "Accent color" });
    expect(within(group).getByRole("radio", { name: "Theme default" })).toBeChecked();
    expect(within(group).getByLabelText("Custom accent color")).toBeTruthy();
    await user.click(within(group).getByRole("radio", { name: "Ember" }));
    expect(setClientPref).toHaveBeenCalledWith("theme.accent", "#ff7a3d");
    expect(within(group).getByRole("radio", { name: "Ember" })).toBeChecked();
    expect(JSON.parse(localStorage.getItem("beamfall.web.appearance.v1") ?? "{}").accent).toBe(
      "#ff7a3d",
    );

    await user.click(within(group).getByRole("radio", { name: "Theme default" }));
    expect(setClientPref).toHaveBeenLastCalledWith("theme.accent", "");
    await waitFor(() =>
      expect(JSON.parse(localStorage.getItem("beamfall.web.appearance.v1") ?? "{}")).toEqual({
        scheme: "dark",
        preset: "beamfall",
      }),
    );
    localStorage.clear();
  });

  it("rolls the accent back when the save fails (CORE-1184)", async () => {
    const user = userEvent.setup();
    vi.mocked(setClientPref).mockRejectedValue(new Error("offline"));
    renderPage();

    const group = await screen.findByRole("radiogroup", { name: "Accent color" });
    await user.click(within(group).getByRole("radio", { name: "Moss" }));
    expect(setClientPref).toHaveBeenCalledWith("theme.accent", "#9ecb9a");
    await waitFor(() => expect(screen.getByRole("alert")).toBeTruthy());
    await waitFor(() =>
      expect(within(group).getByRole("radio", { name: "Theme default" })).toBeChecked(),
    );
    localStorage.clear();
  });

  it("persists the downstream audio preference", async () => {
    const user = userEvent.setup();
    renderPage();
    await showAdvanced(user);

    await user.click(await screen.findByLabelText("Audio output"));
    await user.click(await screen.findByRole("option", { name: "Surround" }));

    expect(setClientPref).toHaveBeenCalledWith("playback.downstream-audio", "surround");
  });

  it("persists a forward interval from the media default", async () => {
    const user = userEvent.setup();
    renderPage();
    await showAdvanced(user);

    await user.click(await screen.findByLabelText("Skip forward"));
    await user.click(await screen.findByRole("option", { name: "30s" }));

    expect(setClientPref).toHaveBeenCalledWith("playback.skip-forward", "30");
  });

  it("labels trim silence as long-pause removal and persists the toggle", async () => {
    const user = userEvent.setup();
    renderPage();
    await showAdvanced(user);

    await user.click(await screen.findByRole("switch", { name: "Remove long pauses" }));

    expect(screen.getByText(/Skips long silent gaps/i)).toBeInTheDocument();
    expect(setClientPref).toHaveBeenCalledWith("playback.trim-silence", "on");
  });

  it("leaves trim silence, skip interval and audio output to Advanced at their defaults", async () => {
    const user = userEvent.setup();
    renderPage();

    await screen.findByRole("switch", { name: "Skip intros" });
    expect(screen.queryByRole("switch", { name: "Remove long pauses" })).toBeNull();
    expect(screen.queryByLabelText("Skip back")).toBeNull();
    expect(screen.queryByLabelText("Skip forward")).toBeNull();
    expect(screen.queryByLabelText("Audio output")).toBeNull();

    await showAdvanced(user);
    expect(screen.getByRole("switch", { name: "Remove long pauses" })).toBeVisible();
    expect(screen.getByLabelText("Skip back")).toBeVisible();
    expect(screen.getByLabelText("Skip forward")).toBeVisible();
    expect(screen.getByLabelText("Audio output")).toBeVisible();
  });

  it("keeps an Advanced setting in view while it is not at its default", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchClientPrefs).mockResolvedValue([
      { key: "playback.trim-silence", value: "on" },
      { key: "playback.skip-interval", value: "30" },
    ]);
    renderPage();

    const trim = await screen.findByRole("switch", { name: "Remove long pauses" });
    expect(screen.getByLabelText("Skip back")).toBeVisible();
    expect(screen.getByLabelText("Skip forward")).toBeVisible();
    expect(screen.queryByLabelText("Audio output")).toBeNull();

    // Turning it back to the default does not make it vanish mid-edit.
    await user.click(trim);
    expect(setClientPref).toHaveBeenCalledWith("playback.trim-silence", "");
    expect(screen.getByRole("switch", { name: "Remove long pauses" })).not.toBeChecked();
  });

  it("shows the recommendations opt-in for an adult Profile", async () => {
    renderPage();
    expect(
      await screen.findByRole("switch", { name: "Personalized recommendations" }),
    ).toBeInTheDocument();
  });

  it("turns auto-reclaim watched Offline Packs on and clears it when turned off", async () => {
    const user = userEvent.setup();
    renderPage();

    const reclaim = await screen.findByRole("switch", {
      name: "Auto-reclaim watched Offline Packs",
    });
    expect(reclaim).not.toBeChecked();
    await user.click(reclaim);
    expect(setClientPref).toHaveBeenCalledWith("profile.offline-pack-reclaim-watched", "on");
    await user.click(reclaim);
    expect(setClientPref).toHaveBeenCalledWith("profile.offline-pack-reclaim-watched", "");
  });

  it("shows only the ADR-0082 §37 harmless subset for a managed Profile and shows the managed note", async () => {
    setProfileKind("managed");
    renderPage();

    expect(await screen.findByRole("switch", { name: "Skip intros" })).toBeInTheDocument();
    expect(screen.getByRole("switch", { name: "Skip recaps" })).toBeInTheDocument();
    expect(screen.getByRole("switch", { name: "Skip credits" })).toBeInTheDocument();
    expect(screen.getByRole("switch", { name: "Skip ads" })).toBeInTheDocument();
    expect(screen.getByLabelText("Default playback speed")).toBeInTheDocument();
    expect(screen.getByLabelText("Ask if anyone is still watching")).toBeInTheDocument();
    expect(screen.getByRole("switch", { name: "Reduce motion" })).toBeInTheDocument();

    expect(screen.queryByRole("switch", { name: "Personalized recommendations" })).toBeNull();
    expect(screen.queryByRole("switch", { name: "Show advanced settings" })).toBeNull();
    expect(screen.queryByRole("switch", { name: "Play intros and previews first" })).toBeNull();
    expect(screen.queryByRole("switch", { name: "Hide watched" })).toBeNull();
    expect(screen.queryByRole("switch", { name: "Hide details of unwatched items" })).toBeNull();
    expect(screen.queryByRole("switch", { name: "Auto-reclaim watched Offline Packs" })).toBeNull();
    expect(screen.queryByLabelText("Theme")).toBeNull();
    expect(screen.queryByLabelText("Color scheme")).toBeNull();
    expect(screen.queryByRole("group", { name: "Color" })).toBeNull();
    expect(screen.getByText(/set by the person who runs the server/i)).toBeInTheDocument();
  });

  it("surfaces a save error and reloads when a write fails", async () => {
    const user = userEvent.setup();
    vi.mocked(setClientPref).mockRejectedValueOnce(new Error("boom"));
    renderPage();

    await user.click(await screen.findByRole("switch", { name: "Skip recaps" }));
    await waitFor(() => {
      expect(screen.getByRole("alert")).toBeInTheDocument();
    });
    // Reloaded canonical state after the failed write.
    expect(fetchClientPrefs).toHaveBeenCalledTimes(2);
  });

  function tones() {
    const group = screen.getByRole("group", { name: "Color" });
    return Array.from(group.querySelectorAll<HTMLInputElement>("input[type=radio]"));
  }

  it("keeps a saved avatar when only the Profile list refresh fails", async () => {
    const user = userEvent.setup();
    const refreshProfiles = vi.fn().mockRejectedValue(new Error("offline"));
    vi.mocked(useSession).mockReturnValue({
      session: { deviceRole: "manager", profileID: "p1", profile: "adult", revealed: false },
      profiles: [{ id: "p1", name: "Robin", kind: "adult" }],
      refreshProfiles,
    } as unknown as ReturnType<typeof useSession>);
    renderPage();
    await screen.findByRole("group", { name: "Color" });
    const target = tones().findIndex((tone) => !tone.checked);

    await user.click(tones()[target]);

    await waitFor(() => expect(refreshProfiles).toHaveBeenCalledTimes(1));
    expect(setClientPref).toHaveBeenCalledWith("profile.avatar", expect.any(String));
    expect(tones()[target]).toBeChecked();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("undoes the avatar choice and says so when the write fails", async () => {
    const user = userEvent.setup();
    vi.mocked(setClientPref).mockRejectedValueOnce(new Error("boom"));
    renderPage();
    await screen.findByRole("group", { name: "Color" });
    const before = tones().findIndex((tone) => tone.checked);
    const target = tones().findIndex((tone) => !tone.checked);

    await user.click(tones()[target]);

    expect(await screen.findByRole("alert")).toBeInTheDocument();
    await waitFor(() => expect(tones()[before]).toBeChecked());
  });

  it("does not let a stale Profile preference load overwrite the current Profile", async () => {
    const p1Load = deferred<{ key: string; value: string }[]>();
    const p2Load = deferred<{ key: string; value: string }[]>();
    vi.mocked(fetchClientPrefs)
      .mockReturnValueOnce(p1Load.promise)
      .mockReturnValueOnce(p2Load.promise);

    const view = renderPage();

    setProfileKind("adult", "p2");
    view.rerender(
      <MemoryRouter>
        <I18nProvider>
          <RegisterProvider>
            <ProfileSettingsPage />
          </RegisterProvider>
        </I18nProvider>
      </MemoryRouter>,
    );

    await act(async () => {
      p2Load.resolve([{ key: "autoskip.recap", value: "on" }]);
      await p2Load.promise;
    });

    expect(await screen.findByRole("switch", { name: "Skip recaps" })).toBeChecked();
    expect(screen.getByRole("switch", { name: "Skip intros" })).not.toBeChecked();

    await act(async () => {
      p1Load.resolve([{ key: "autoskip.intro", value: "on" }]);
      await p1Load.promise;
    });

    expect(screen.getByRole("switch", { name: "Skip recaps" })).toBeChecked();
    expect(screen.getByRole("switch", { name: "Skip intros" })).not.toBeChecked();
  });

  it("lists metadata credits as safe external links (CORE-1126)", async () => {
    vi.mocked(fetchMetadataCredits).mockResolvedValue([
      { text: { en: "Metadata provided by Fixture" }, url: "https://fixture.example.test/" },
      { text: { en: "Data from Another fixture" }, url: "http://another.example.test/" },
    ]);
    renderPage();

    const section = await screen.findByRole("region", { name: "Credits" });
    const link = within(section).getByRole("link", { name: "Metadata provided by Fixture" });
    expect(link).toHaveAttribute("href", "https://fixture.example.test/");
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
    expect(within(section).getByText("Data from Another fixture")).toBeInTheDocument();
    expect(within(section).getAllByRole("link")).toHaveLength(1);
  });

  it("omits the Credits section when no plugin declares an attribution", async () => {
    renderPage();

    await screen.findByRole("switch", { name: "Skip intros" });
    await waitFor(() => expect(fetchMetadataCredits).toHaveBeenCalled());
    expect(screen.queryByRole("region", { name: "Credits" })).toBeNull();
  });

  it("defaults Gapless playback to on and persists toggling it off and back on", async () => {
    const user = userEvent.setup();
    renderPage();

    const toggle = await screen.findByRole("switch", { name: "Gapless playback" });
    expect(toggle).toBeChecked();
    expect(screen.getByText(/Pre-buffers the next track/i)).toBeInTheDocument();

    await user.click(toggle);
    expect(setClientPref).toHaveBeenCalledWith("playback.gapless", "off");
    expect(toggle).not.toBeChecked();

    await user.click(toggle);
    expect(setClientPref).toHaveBeenCalledWith("playback.gapless", "");
    expect(toggle).toBeChecked();
  });

  it("shows Restrictions to an adult on a manager device, without the Library setup link (CORE-5036)", async () => {
    setProfileKind("adult", "p1", { isManager: true, revealed: true });
    const { container } = renderPage();

    const card = await screen.findByRole("region", { name: "Restrictions" });
    expect(within(card).getByRole("button", { name: "Lock" })).toBeVisible();
    expect(within(card).queryByRole("link")).toBeNull();
    expect(container.querySelectorAll('[data-setting="settings.restrictions.pin"]')).toHaveLength(
      1,
    );
  });

  it("offers an adult their own PIN and subtitle languages without asking the server first (CORE-5036)", async () => {
    renderPage();

    const card = await screen.findByRole("region", { name: "Profile PIN and subtitle languages" });
    expect(within(card).getByRole("button", { name: "Open settings" })).toBeVisible();
    expect(screen.queryByRole("region", { name: "Restrictions" })).toBeNull();
    expect(fetchProfileEntryPins).not.toHaveBeenCalled();
    expect(fetchCurrentSession).not.toHaveBeenCalled();
  });

  it("shows a managed Profile neither card (CORE-5036)", async () => {
    setProfileKind("managed", "p1", { isManager: true });
    renderPage();

    await waitFor(() => expect(fetchClientPrefs).toHaveBeenCalled());
    expect(screen.queryByRole("region", { name: "Restrictions" })).toBeNull();
    expect(screen.queryByRole("region", { name: "Profile PIN and subtitle languages" })).toBeNull();
  });
});
