import "@testing-library/jest-dom/vitest";
import { render, screen, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { WatchPartyPanel } from "./WatchPartyPanel";
import type { WatchPartyState } from "./watchPartyStore";

// feature:watch-party-privacy
// ADR-0111: a participant is seen only by display name and presence, the host's
// authority is transport-only, and nothing outside the formation intersection
// is named. The web client asks the server for nothing more, and renders nothing
// more, than that.

const graphqlMock = vi.hoisted(() => vi.fn());
vi.mock("@/lib/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  graphql: graphqlMock,
}));

vi.mock("./watchPartyStore", () => ({
  inviteToParty: vi.fn(async () => true),
  issuePartyJoinCode: vi.fn(async () => null),
  joinWatchPartyWithCode: vi.fn(async () => null),
  normalizeWatchPartyCode: (raw: string) =>
    raw
      .toUpperCase()
      .replace(/[^A-Z0-9]/g, "")
      .slice(0, 6),
  revokePartyJoinCode: vi.fn(async () => true),
  endParty: vi.fn(async () => {}),
  decidePartyRequest: vi.fn(async () => true),
  clearWatchPartyNotice: vi.fn(),
  followLeadParty: vi.fn(async () => "m1"),
  useWatchPartyState: () => idle,
}));

const idle: WatchPartyState = {
  status: "idle",
  partyID: "",
  isHost: false,
  lead: false,
  leadOffer: null,
  joinCode: "",
  joinCodeExpiresAtMS: 0,
  timeline: null,
  members: [],
  invited: [],
  offsetMS: 0,
  error: "",
  errorDetail: "",
  notice: "",
  noticeName: "",
  requests: [],
};

beforeEach(() => graphqlMock.mockReset());

function membersSelection(query: string): string[] {
  return [...query.matchAll(/members \{([^}]*)\}/g)].map((m) => (m[1] ?? "").trim());
}

describe("watch party privacy (ADR-0111)", () => {
  it("asks the server for each participant's display name and presence only", async () => {
    const { createWatchParty, inviteToWatchParty } = await import("@/lib/graphql/watchparty");
    const info = { partyID: "p1", content: "m1", relaxed: false, members: [] };
    graphqlMock.mockResolvedValue({ createWatchParty: info, inviteToWatchParty: info });

    await createWatchParty({ content: "m1", relaxed: false, clockOffsetMS: 0, renderLatencyMS: 0 });
    await inviteToWatchParty("p1", "Guest");

    const queries = graphqlMock.mock.calls.map((call) => String(call[0]));
    expect(queries).toHaveLength(2);
    for (const query of queries) {
      expect(membersSelection(query)).toEqual(["displayName present"]);
      expect(query).not.toMatch(/profileID|libraries|history|device|watched|revealed/i);
    }
  });

  it("shows other participants by display name alone, with host controls limited to transport", () => {
    render(
      <I18nProvider>
        <WatchPartyPanel
          party={{
            ...idle,
            status: "active",
            partyID: "p1",
            isHost: true,
            members: ["Host", "Guest"],
            invited: ["Third"],
            requests: [{ id: "r1", from: "Guest", item: "m1", positionMS: 0, paused: false }],
          }}
          open
          onOpenChange={vi.fn()}
          onStart={vi.fn(async () => true)}
          onLeave={vi.fn(async () => {})}
        />
      </I18nProvider>,
    );

    const list = screen.getByText("Guest").closest("ul") as HTMLElement;
    expect(
      within(list)
        .getAllByRole("listitem")
        .map((li) => li.textContent),
    ).toEqual(["Host", "Guest", "Third (invited)"]);

    // Host authority: approve or decline a transport request, invite, leave and
    // end. No Reveal, Profile or administrative control is offered.
    const buttons = screen
      .getAllByRole("button")
      .map((b) => b.textContent?.trim() ?? b.getAttribute("aria-label"));
    expect(buttons).toEqual(
      expect.arrayContaining(["Approve", "Decline", "Invite", "Leave party", "End for everyone"]),
    );
    expect(buttons.join("|")).not.toMatch(/reveal|unlock|profile|remove|kick|admin/i);
  });
});
