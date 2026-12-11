import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { fetchMediaFieldLocks, fetchMediaMetadata } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { FieldLocksPage } from "./FieldLocksPage";

vi.mock("@/lib/graphql", () => ({
  fetchMediaFieldLocks: vi.fn(),
  fetchMediaMetadata: vi.fn(),
  setMediaFieldLock: vi.fn(),
}));

vi.mock("@/components/beamfall/EntityPicker", () => ({
  EntityPicker: ({ id, onChange }: { id: string; onChange: (value: string) => void }) => (
    <button type="button" id={id} onClick={() => onChange("media-7f3a")}>
      Pick media
    </button>
  ),
}));

afterEach(cleanup);

describe("FieldLocksPage recovery", () => {
  it("offers Try again when the locks fail to load (CORE-0060)", async () => {
    vi.mocked(fetchMediaFieldLocks)
      .mockRejectedValueOnce(new Error("down"))
      .mockResolvedValue([{ field: "title", locked: true }]);
    vi.mocked(fetchMediaMetadata).mockResolvedValue({ title: "Opening" } as never);
    const user = userEvent.setup();
    render(
      <I18nProvider>
        <MemoryRouter>
          <FieldLocksPage />
        </MemoryRouter>
      </I18nProvider>,
    );
    await user.click(screen.getByRole("button", { name: "Media ID" }));
    expect(await screen.findByText("Could not load field locks.")).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() =>
      expect(screen.queryByText("Could not load field locks.")).not.toBeInTheDocument(),
    );
    expect(vi.mocked(fetchMediaFieldLocks).mock.calls.length).toBeGreaterThanOrEqual(2);
  });
});
