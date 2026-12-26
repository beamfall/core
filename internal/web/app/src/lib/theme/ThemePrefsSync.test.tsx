// The Profile's theme roams through profile_client_prefs: theme.preset (CORE-1179), theme.accent
// and theme.selected, which names one of core's saved themes (CORE-1184).
import { act, render, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ThemePrefsSync } from "./ThemePrefsSync";

const mocks = vi.hoisted(() => ({
  fetchClientPrefs: vi.fn(),
  fetchThemes: vi.fn(),
  setPreset: vi.fn(),
  setAccent: vi.fn(),
  setSavedTheme: vi.fn(),
  preset: "beamfall",
  accent: "",
  session: { profileID: "p1" } as { profileID: string } | null,
}));

vi.mock("@/lib/graphql/viewer", () => ({
  fetchClientPrefs: mocks.fetchClientPrefs,
}));
vi.mock("@/lib/graphql/themes", () => ({
  fetchThemes: mocks.fetchThemes,
}));
vi.mock("@/lib/register", () => ({
  useRegister: () => ({
    preset: mocks.preset,
    setPreset: mocks.setPreset,
    accent: mocks.accent,
    setAccent: mocks.setAccent,
    savedTheme: null,
    setSavedTheme: mocks.setSavedTheme,
  }),
}));
vi.mock("@/lib/session", () => ({ useSession: () => ({ session: mocks.session }) }));

beforeEach(() => {
  mocks.fetchClientPrefs.mockReset();
  mocks.fetchThemes.mockReset().mockResolvedValue([]);
  mocks.setPreset.mockReset();
  mocks.setAccent.mockReset();
  mocks.setSavedTheme.mockReset();
  mocks.preset = "beamfall";
  mocks.accent = "";
  mocks.session = { profileID: "p1" };
});

describe("ThemePrefsSync", () => {
  it("applies the Profile's stored preset", async () => {
    mocks.fetchClientPrefs.mockResolvedValue([{ key: "theme.preset", value: "moss" }]);
    render(<ThemePrefsSync />);
    await waitFor(() => expect(mocks.setPreset).toHaveBeenCalledWith("moss"));
  });

  it("applies the stored accent and the saved theme theme.selected names", async () => {
    const document = '{"schema_version":3,"name":"Dusk","seeds":{"accent":"#3366cc"}}';
    mocks.fetchClientPrefs.mockResolvedValue([
      { key: "theme.preset", value: "moss" },
      { key: "theme.accent", value: "#ff7a3d" },
      { key: "theme.selected", value: "t2" },
    ]);
    mocks.fetchThemes.mockResolvedValue([
      { themeID: "t1", document: "{}", selected: false },
      { themeID: "t2", document, selected: true },
    ]);
    render(<ThemePrefsSync />);
    await waitFor(() => expect(mocks.setSavedTheme).toHaveBeenCalledWith({ id: "t2", document }));
    expect(mocks.setPreset).toHaveBeenCalledWith("moss");
    expect(mocks.setAccent).toHaveBeenCalledWith("#ff7a3d");
  });

  it("clears the accent and saved theme when none is stored, without reading themes", async () => {
    mocks.fetchClientPrefs.mockResolvedValue([{ key: "theme.accent", value: "orange" }]);
    render(<ThemePrefsSync />);
    await waitFor(() => expect(mocks.setSavedTheme).toHaveBeenCalledWith(null));
    expect(mocks.setAccent).toHaveBeenCalledWith("");
    expect(mocks.fetchThemes).not.toHaveBeenCalled();
  });

  it("preserves and applies a stored bfp plugin skin preset via fetchThemes", async () => {
    const document =
      '{"schema_version":3,"name":"Sunset","color_overrides":{"dark":{"bg-root":"#101018"}}}';
    mocks.fetchClientPrefs.mockResolvedValue([
      { key: "theme.preset", value: "bfp:demo.pack:sunset" },
    ]);
    mocks.fetchThemes.mockResolvedValue([
      { themeID: "bfp:demo.pack:sunset", document, selected: true },
    ]);
    render(<ThemePrefsSync />);
    await waitFor(() =>
      expect(mocks.setSavedTheme).toHaveBeenCalledWith({
        id: "bfp:demo.pack:sunset",
        document,
      }),
    );
    expect(mocks.setPreset).toHaveBeenCalledWith("bfp:demo.pack:sunset");
  });

  it("falls back to the default preset when a stored bfp plugin skin is no longer available", async () => {
    mocks.fetchClientPrefs.mockResolvedValue([
      { key: "theme.preset", value: "bfp:demo.pack:removed" },
    ]);
    mocks.fetchThemes.mockResolvedValue([]);
    render(<ThemePrefsSync />);
    await waitFor(() => expect(mocks.setSavedTheme).toHaveBeenCalledWith(null));
    expect(mocks.setPreset).toHaveBeenCalledWith("beamfall");
  });

  it("keeps the cached theme when the saved themes cannot be read", async () => {
    mocks.fetchClientPrefs.mockResolvedValue([{ key: "theme.selected", value: "t1" }]);
    mocks.fetchThemes.mockRejectedValue(new Error("offline"));
    render(<ThemePrefsSync />);
    await waitFor(() => expect(mocks.fetchThemes).toHaveBeenCalled());
    expect(mocks.setPreset).not.toHaveBeenCalled();
    expect(mocks.setSavedTheme).not.toHaveBeenCalled();
  });

  it("falls back to the default preset when none or an unknown one is stored", async () => {
    mocks.fetchClientPrefs.mockResolvedValue([{ key: "theme.preset", value: "retired" }]);
    render(<ThemePrefsSync />);
    await waitFor(() => expect(mocks.setPreset).toHaveBeenCalledWith("beamfall"));
  });

  it("does nothing without a session or when the read fails", async () => {
    mocks.session = null;
    render(<ThemePrefsSync />);
    expect(mocks.fetchClientPrefs).not.toHaveBeenCalled();

    mocks.session = { profileID: "p2" };
    mocks.fetchClientPrefs.mockRejectedValue(new Error("offline"));
    render(<ThemePrefsSync />);
    await waitFor(() => expect(mocks.fetchClientPrefs).toHaveBeenCalled());
    expect(mocks.setPreset).not.toHaveBeenCalled();
  });

  it("drops a stale read when the preset changed while it was in flight", async () => {
    let resolve: (prefs: { key: string; value: string }[]) => void = () => {};
    mocks.fetchClientPrefs.mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );
    const view = render(<ThemePrefsSync />);
    mocks.preset = "moss";
    view.rerender(<ThemePrefsSync />);
    await act(async () => resolve([{ key: "theme.preset", value: "beamfall" }]));
    expect(mocks.setPreset).not.toHaveBeenCalled();
  });

  it("drops a stale read when the accent changed while it was in flight", async () => {
    let resolve: (prefs: { key: string; value: string }[]) => void = () => {};
    mocks.fetchClientPrefs.mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );
    const view = render(<ThemePrefsSync />);
    mocks.accent = "#9ecb9a";
    view.rerender(<ThemePrefsSync />);
    await act(async () => resolve([{ key: "theme.accent", value: "#ff7a3d" }]));
    expect(mocks.setAccent).not.toHaveBeenCalled();
  });
});
