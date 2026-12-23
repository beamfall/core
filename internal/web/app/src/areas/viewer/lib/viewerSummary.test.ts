import { describe, expect, it, vi } from "vitest";
import type { SourceItem } from "@/lib/graphql/types";
import type { useT } from "@/lib/i18n";
import { viewerSummary } from "./cardState";

const t = vi.fn((key: string, params?: Record<string, unknown>) =>
  params ? `${key}:${Object.values(params).join(",")}` : key,
) as unknown as ReturnType<typeof useT>;

function item(summary: string, positionSeconds = 600, durationSeconds = 32520): SourceItem {
  return {
    id: "m1",
    kind: "media",
    title: "Item",
    summary,
    engagement: { positionSeconds, durationSeconds },
  } as SourceItem;
}

describe("viewerSummary", () => {
  it("restates the server's time left in the viewer's words", () => {
    expect(viewerSummary(item("532 min left"), t)).toBe("cardHoursLeft:8,52");
  });

  it("keeps a summary that only looks like it, or is about something else", () => {
    expect(viewerSummary(item("12 min left"), t)).toBe("12 min left");
    expect(viewerSummary(item("A long journey."), t)).toBe("A long journey.");
    expect(viewerSummary(item("542 min left", 0), t)).toBe("542 min left");
  });
});
