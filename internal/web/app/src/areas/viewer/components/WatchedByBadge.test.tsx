import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import type { HouseholdViewerActivity } from "../lib/householdActivity";
import { WatchedByBadge } from "./WatchedByBadge";

function renderBadge(viewers: HouseholdViewerActivity[]) {
  return render(
    <I18nProvider>
      <WatchedByBadge viewers={viewers} />
    </I18nProvider>,
  );
}

describe("WatchedByBadge", () => {
  it("renders nothing when viewers is empty", () => {
    const { container } = renderBadge([]);
    expect(container.firstChild).toBeNull();
  });

  it("renders ProfileAvatar chips, summary, and favorite/rating cues", () => {
    const { container } = renderBadge([
      {
        profileID: "p-alex",
        displayName: "Alex",
        avatar: "fox.0",
        pictureURL: "/api/profiles/picture/p-alex?v=2-1",
        watched: true,
        favorited: true,
        rating: 9,
        lastActivityAt: "2026-12-15T18:00:00Z",
      },
      {
        profileID: "p-sam",
        displayName: "Sam",
        avatar: "owl.2",
        watched: true,
        favorited: false,
        rating: 0,
        lastActivityAt: "2026-12-14T18:00:00Z",
      },
    ]);

    expect(screen.getByTestId("watched-by-badge")).toBeInTheDocument();
    expect(screen.getByText("Watched by Alex, Sam")).toBeInTheDocument();
    expect(screen.getByLabelText("Favorited by household member")).toBeInTheDocument();
    expect(screen.getByLabelText("Rated by household member")).toBeInTheDocument();

    const avatars = container.querySelectorAll('[data-slot="profile-avatar"]');
    expect(avatars).toHaveLength(2);
    const img = container.querySelector("img.bf-avatar-picture");
    expect(img).toHaveAttribute("src", "/api/profiles/picture/p-alex?v=2-1");
    expect(screen.getByTitle("Alex")).toBeInTheDocument();
    expect(screen.getByTitle("Sam")).toBeInTheDocument();
  });

  it("formats 3+ viewers with +N overflow", () => {
    const { container } = renderBadge([
      {
        profileID: "p1",
        displayName: "Alex",
        watched: true,
        favorited: false,
        rating: 0,
        lastActivityAt: "2026-12-15T18:00:00Z",
      },
      {
        profileID: "p2",
        displayName: "Sam",
        watched: true,
        favorited: false,
        rating: 0,
        lastActivityAt: "2026-12-14T18:00:00Z",
      },
      {
        profileID: "p3",
        displayName: "Mia",
        watched: true,
        favorited: false,
        rating: 0,
        lastActivityAt: "2026-12-13T18:00:00Z",
      },
      {
        profileID: "p4",
        displayName: "Elena",
        watched: true,
        favorited: false,
        rating: 0,
        lastActivityAt: "2026-12-12T18:00:00Z",
      },
    ]);

    expect(screen.getByText("Watched by Alex, Sam +2")).toBeInTheDocument();
    expect(container.querySelectorAll('[data-slot="profile-avatar"]')).toHaveLength(3);
    expect(screen.queryByLabelText("Favorited by household member")).toBeNull();
    expect(screen.queryByLabelText("Rated by household member")).toBeNull();
  });
});
