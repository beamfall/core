import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fetchArtworkCandidates } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { ArtworkPanel } from "./ArtworkPanel";

vi.mock("@/lib/graphql", () => ({
  fetchArtworkCandidates: vi.fn(),
  pinArtworkCandidate: vi.fn(),
}));

describe("ArtworkPanel", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(fetchArtworkCandidates).mockResolvedValue([
      {
        id: "candidate-1",
        slot: "poster",
        previewURL: "/api/media/artwork-candidate/1",
        applied: false,
      },
    ]);
  });

  it("uses native layout semantics while retaining candidate actions", async () => {
    render(
      <I18nProvider>
        <MemoryRouter>
          <ArtworkPanel mediaID="media-1" />
        </MemoryRouter>
      </I18nProvider>,
    );
    // A chosen item loads at once; there is no separate Load button (CORE-4062).
    expect(screen.queryByRole("button", { name: "Load" })).toBeNull();

    expect(await screen.findAllByRole("button", { name: /Pin/ })).toHaveLength(3);
    expect(screen.queryByRole("grid")).not.toBeInTheDocument();
    expect(screen.queryByRole("gridcell")).not.toBeInTheDocument();
  });
});
