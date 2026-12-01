import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fetchConsoleConfig, setConsoleConfig } from "@/lib/graphql";
import type { ConsoleConfigInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { PhotoMetadataSetting } from "./PhotoMetadataSetting";

// jsdom has no ResizeObserver; the Radix Switch (via react-use-size) needs one.
class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver ??= ResizeObserverStub as unknown as typeof ResizeObserver;

vi.mock("@/lib/graphql", () => ({
  fetchConsoleConfig: vi.fn(),
  setConsoleConfig: vi.fn(),
}));

function config(over: Partial<ConsoleConfigInfo>): ConsoleConfigInfo {
  return { plugins: [], ...over } as unknown as ConsoleConfigInfo;
}

function renderSetting() {
  return render(
    <I18nProvider>
      <PhotoMetadataSetting />
    </I18nProvider>,
  );
}

describe("PhotoMetadataSetting", () => {
  beforeEach(() => {
    vi.mocked(fetchConsoleConfig).mockReset();
    vi.mocked(setConsoleConfig).mockReset();
  });

  it("reads on when the server omits the field", async () => {
    vi.mocked(fetchConsoleConfig).mockResolvedValue(config({}));
    renderSetting();
    const toggle = await screen.findByRole("switch", { name: "Strip photo metadata" });
    expect(toggle).toBeChecked();
  });

  it("turns stripping off through setConsoleConfig", async () => {
    vi.mocked(fetchConsoleConfig).mockResolvedValue(config({ stripPhotoMetadata: true }));
    vi.mocked(setConsoleConfig).mockResolvedValue(config({ stripPhotoMetadata: false }));
    const user = userEvent.setup();
    renderSetting();
    await user.click(await screen.findByRole("switch", { name: "Strip photo metadata" }));
    expect(setConsoleConfig).toHaveBeenCalledWith({ stripPhotoMetadata: false });
    await waitFor(() =>
      expect(screen.getByRole("switch", { name: "Strip photo metadata" })).not.toBeChecked(),
    );
  });

  it("shows an error when the configuration cannot load", async () => {
    vi.mocked(fetchConsoleConfig).mockRejectedValue(new Error("down"));
    renderSetting();
    expect(await screen.findByText("Could not load server configuration.")).toBeInTheDocument();
  });
});
