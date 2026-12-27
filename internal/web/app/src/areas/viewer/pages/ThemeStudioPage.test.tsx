import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import {
  deleteTheme,
  fetchServerDefaultTheme,
  fetchThemes,
  saveTheme,
  setClientPref,
} from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { RegisterProvider } from "@/lib/register";
import { ThemeStudioPage } from "./ThemeStudioPage";

vi.mock("@/components/chrome/AppShell", () => ({
  AppShell: ({ children }: { children: ReactNode }) => <main>{children}</main>,
}));
vi.mock("@/lib/graphql", () => ({
  fetchThemes: vi.fn(),
  fetchServerDefaultTheme: vi.fn(),
  saveTheme: vi.fn(),
  deleteTheme: vi.fn(),
  setClientPref: vi.fn(),
}));

beforeEach(() => {
  window.localStorage.clear();
  vi.mocked(fetchServerDefaultTheme).mockResolvedValue({ document: "", accentColor: "" });
  vi.mocked(setClientPref).mockResolvedValue({ key: "theme.preset" });
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

it("renders bfp plugin skins read-only and applies immediately via theme.preset", async () => {
  vi.mocked(fetchThemes).mockResolvedValue([
    {
      themeID: "bfp:demo.pack:sunset",
      document: JSON.stringify({
        schema_version: 3,
        name: "Sunset",
        color_overrides: {
          dark: {
            "bg-root": "#101018",
            "bg-surface": "#181824",
            text: "#f4f4ff",
            accent: "#ff8c42",
          },
        },
      }),
      selected: false,
      createdAt: "",
      updatedAt: "",
      repairs: [],
    },
  ]);

  render(
    <I18nProvider>
      <RegisterProvider>
        <MemoryRouter>
          <ThemeStudioPage />
        </MemoryRouter>
      </RegisterProvider>
    </I18nProvider>,
  );

  expect(await screen.findByText(/provided by an installed plugin/i)).toBeVisible();
  expect(screen.queryByRole("button", { name: /save theme/i })).toBeNull();
  expect(screen.queryByRole("button", { name: /delete/i })).toBeNull();
  expect(screen.queryByLabelText(/name/i)).toBeNull();
  expect(screen.getAllByText(/plugin skin/i).length).toBeGreaterThanOrEqual(1);

  fireEvent.click(screen.getByRole("button", { name: /apply skin/i }));
  await waitFor(() => {
    expect(setClientPref).toHaveBeenNthCalledWith(1, "theme.preset", "bfp:demo.pack:sunset");
    expect(setClientPref).toHaveBeenNthCalledWith(2, "theme.selected", "");
    expect(document.documentElement.style.getPropertyValue("--theme-dark-bg-root")).toBe("#101018");
  });
  expect(saveTheme).not.toHaveBeenCalled();
  expect(deleteTheme).not.toHaveBeenCalled();
});
