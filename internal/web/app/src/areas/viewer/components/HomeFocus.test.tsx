import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { DECLARED_LOCALE_TAGS } from "@/l10n/locales";
import {
  fetchHomeFocus,
  saveHomeFocus,
  setHomeMediaView,
  switchHomeFocus,
} from "@/lib/graphql/homeFocus";
import type { HomeFocusSettings } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { requestManifestRefresh } from "@/lib/manifestRefresh";
import type { Locale } from "@/strings";
import { homeFocusStrings } from "@/strings/home-focus";
import { viewerExperienceStrings } from "@/strings/viewer-experience";
import { HomeFocusEditor } from "./HomeFocusEditor";
import { HomeFocusSwitcher } from "./HomeFocusSwitcher";
import { HomeMediaViewControl } from "./HomeMediaViewControl";

// jsdom has no ResizeObserver; the Radix Checkbox (via react-use-size) needs one.
class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver ??= ResizeObserverStub as unknown as typeof ResizeObserver;

vi.mock("@/lib/graphql/homeFocus", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/graphql/homeFocus")>()),
  fetchHomeFocus: vi.fn(),
  saveHomeFocus: vi.fn(),
  setHomeMediaView: vi.fn(),
  switchHomeFocus: vi.fn(),
}));
vi.mock("@/lib/manifestRefresh", () => ({ requestManifestRefresh: vi.fn() }));

const settings: HomeFocusSettings = {
  modes: [],
  windows: [],
  sections: [
    { id: "a", title: "Shelf A" },
    { id: "b", title: "Shelf B" },
  ],
  listeningOrder: ["b", "a"],
  watchingOrder: ["a", "b"],
};

afterEach(() => {
  cleanup();
  vi.resetAllMocks();
});

describe("Home Focus controls", () => {
  it.each(DECLARED_LOCALE_TAGS as readonly Locale[])(
    "localizes a failed media-view write in %s",
    async (locale) => {
      vi.mocked(setHomeMediaView).mockRejectedValue(new Error("offline"));
      const user = userEvent.setup();
      render(
        <I18nProvider initialLocale={locale}>
          <HomeMediaViewControl view="listen" />
        </I18nProvider>,
      );
      const group = screen.getByRole("radiogroup", {
        name: homeFocusStrings[locale].homeMediaView,
      });
      await user.click(
        within(group).getByRole("radio", { name: viewerExperienceStrings[locale].lensModeWatch }),
      );
      expect(await screen.findByRole("alert")).toHaveTextContent(
        homeFocusStrings[locale].homeMediaViewSaveFailed,
      );
      expect(
        within(group).getByRole("radio", { name: viewerExperienceStrings[locale].lensModeListen }),
      ).toBeChecked();
      expect(requestManifestRefresh).not.toHaveBeenCalled();
    },
  );

  it("switches from Home and returns to the schedule", async () => {
    const user = userEvent.setup();
    const evening = { id: "evening", name: "Evening" };
    const commute = { id: "commute", name: "Commute" };
    const focus = { activeMode: evening, manual: false, modes: [evening, commute] };
    vi.mocked(switchHomeFocus).mockResolvedValue({ ...focus, activeMode: commute, manual: true });
    const view = render(
      <I18nProvider initialLocale="en">
        <HomeFocusSwitcher focus={focus} />
      </I18nProvider>,
    );
    expect(screen.getByText("Focus: Evening")).toBeInTheDocument();
    await user.selectOptions(
      screen.getByRole("combobox", { name: "Switch Focus mode" }),
      "commute",
    );
    expect(switchHomeFocus).toHaveBeenCalledWith("commute");
    expect(requestManifestRefresh).toHaveBeenCalledTimes(1);
    view.rerender(
      <I18nProvider initialLocale="en">
        <HomeFocusSwitcher focus={{ ...focus, activeMode: commute, manual: true }} />
      </I18nProvider>,
    );
    expect(screen.getByText("Focus: Commute")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Back to schedule" }));
    expect(switchHomeFocus).toHaveBeenLastCalledWith("");
    expect(requestManifestRefresh).toHaveBeenCalledTimes(2);
  });

  it("starts with a preset, edits shelves, saves a window and deletes the mode", async () => {
    vi.mocked(fetchHomeFocus).mockResolvedValue(settings);
    vi.mocked(saveHomeFocus).mockImplementation(async (modes, windows) => ({
      ...settings,
      modes,
      windows,
    }));
    const view = render(
      <I18nProvider initialLocale="en">
        <HomeFocusEditor />
      </I18nProvider>,
    );
    const details = view.container.querySelector("details");
    if (!details) throw new Error("Missing focus settings card");
    await act(async () => {
      details.open = true;
      fireEvent(details, new Event("toggle"));
    });

    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Listening" }));
    expect(screen.getAllByRole("listitem")[0]).toHaveTextContent("Shelf B");
    fireEvent.change(screen.getByRole("textbox", { name: "Mode name" }), {
      target: { value: "Commute" },
    });
    await user.click(screen.getByRole("checkbox", { name: "Show Shelf A on Home" }));
    await user.click(screen.getByRole("button", { name: "Move Shelf A up" }));
    await user.click(screen.getByRole("button", { name: "Add time window" }));
    await user.click(screen.getByRole("checkbox", { name: "Tue" }));
    await user.click(screen.getByRole("button", { name: "Save" }));
    await screen.findByText("Focus settings saved.");
    const [modes, windows] = vi.mocked(saveHomeFocus).mock.calls[0];
    expect(modes).toMatchObject([
      { name: "Commute", destination: "listen", sectionOrder: ["a", "b"], hiddenSectionIDs: ["a"] },
    ]);
    expect(windows).toEqual([{ modeID: modes[0].id, days: [1, 2], start: 480, end: 540 }]);

    await user.click(screen.getByRole("button", { name: "Delete mode" }));
    expect(screen.queryByText("Window 1")).toBeNull();
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(saveHomeFocus).toHaveBeenLastCalledWith([], []));
    expect(requestManifestRefresh).toHaveBeenCalledTimes(2);
  });

  it("localizes a switch failure without displaying the server message", async () => {
    const user = userEvent.setup();
    vi.mocked(switchHomeFocus).mockRejectedValue(new Error("unknown Home Focus mode"));
    render(
      <I18nProvider initialLocale="fr">
        <HomeFocusSwitcher focus={{ manual: false, modes: [{ id: "a", name: "A" }] }} />
      </I18nProvider>,
    );
    await user.selectOptions(screen.getByRole("combobox"), "a");
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Impossible de changer de mode de concentration. Réessayez.",
    );
    expect(requestManifestRefresh).not.toHaveBeenCalled();
  });

  it("localizes load and save failures in settings", async () => {
    vi.mocked(fetchHomeFocus)
      .mockRejectedValueOnce(new Error("Server failure"))
      .mockResolvedValueOnce(settings);
    vi.mocked(saveHomeFocus).mockRejectedValue(new Error("invalid Home Focus mode"));
    const view = render(
      <I18nProvider initialLocale="fr">
        <HomeFocusEditor />
      </I18nProvider>,
    );
    const details = view.container.querySelector("details");
    if (!details) throw new Error("Missing focus settings card");
    await act(async () => {
      details.open = true;
      fireEvent(details, new Event("toggle"));
    });
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Impossible de charger les modes de concentration.",
    );
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Réessayer" }));
    await user.click(await screen.findByRole("button", { name: "Écoute" }));
    await user.click(screen.getByRole("button", { name: "Enregistrer" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/impossible/i);
    expect(screen.queryByText("invalid Home Focus mode")).toBeNull();
  });
});
