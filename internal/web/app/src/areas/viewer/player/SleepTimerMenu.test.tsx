import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { SleepTimerMenu } from "./ListeningControls";
import type { SleepTimer } from "./listening";

// feature:audiobooks-playback (sleep timer row)
describe("SleepTimerMenu row", () => {
  it.each<[string, SleepTimer | null, number | null, string, string]>([
    ["off", null, null, "Sleep timer: Off", "Off"],
    [
      "end of item, length unknown",
      { kind: "item" },
      null,
      "Sleep timer: When this item ends",
      "When this item ends",
    ],
    [
      "end of chapter, not measured yet",
      { kind: "chapter", end: 60 },
      null,
      "Sleep timer: When this chapter ends",
      "When this chapter ends",
    ],
    ["end of item, counting down", { kind: "item" }, 90, "Sleep timer: 1:30 left", "1:30"],
  ])("names what it shows: %s", (_state, sleep, remaining, name, shown) => {
    render(
      <I18nProvider>
        <SleepTimerMenu
          container={{ current: null }}
          sleep={sleep}
          sleepRemaining={remaining}
          canSleepAtChapter
          onSleep={vi.fn()}
        />
      </I18nProvider>,
    );
    expect(screen.getByRole("button", { name })).toHaveTextContent(shown);
  });
});
