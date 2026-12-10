import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, describe, expect, it } from "vitest";
import { Menu } from "./astryx-primitives";
import { ActionTooltip, TooltipProvider } from "./tooltip";

afterEach(cleanup);

// The provider opens tooltips after a 250ms hover delay; the default 1000ms
// findBy/waitFor timeout is too tight when the gate saturates the CPU.
const SLOW = { timeout: 5000 };

describe("ActionTooltip", () => {
  function renderPlayButton() {
    render(
      <TooltipProvider>
        <ActionTooltip label="Play episode">
          <button type="button" aria-label="Play episode">
            Play
          </button>
        </ActionTooltip>
      </TooltipProvider>,
    );
    return screen.getByRole("button", { name: "Play episode" });
  }

  it("shows on hover, keeps aria-hidden on popup, and dismisses on Escape", async () => {
    const user = userEvent.setup();
    const btn = renderPlayButton();

    await user.hover(btn);
    const popup = await screen.findByText("Play episode", undefined, SLOW);
    expect(popup).toHaveAttribute("aria-hidden", "true");

    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByText("Play episode")).toBeNull(), SLOW);
  });

  // Focus gets its own render: a pointer leave arms the provider's 80ms close
  // timer, which closes a tooltip that focus opens inside that window. Testing
  // focus after unhover in the same render raced that timer (CORE-3971).
  it("shows on keyboard focus with aria-hidden on popup", async () => {
    const user = userEvent.setup();
    const btn = renderPlayButton();

    await user.tab();
    expect(btn).toHaveFocus();
    const popup = await screen.findByText("Play episode", undefined, SLOW);
    expect(popup).toHaveAttribute("aria-hidden", "true");
  });

  it("suppresses the tooltip when disabled is true", async () => {
    const user = userEvent.setup();
    render(
      <TooltipProvider>
        <ActionTooltip label="More actions" disabled>
          <button type="button" aria-label="More actions">
            More
          </button>
        </ActionTooltip>
      </TooltipProvider>,
    );

    await user.hover(screen.getByRole("button", { name: "More actions" }));
    expect(screen.queryByText("More actions")).toBeNull();
  });

  it("composes cleanly with Menu.Trigger and restores focus on Escape when disabled while open", async () => {
    const user = userEvent.setup();
    function MenuWithTooltip() {
      const [open, setOpen] = useState(false);
      return (
        <TooltipProvider>
          <Menu.Root open={open} onOpenChange={setOpen}>
            <ActionTooltip label="More actions" disabled={open}>
              <Menu.Trigger aria-label="More actions">...</Menu.Trigger>
            </ActionTooltip>
            <Menu.Portal>
              <Menu.Positioner>
                <Menu.Popup>
                  <Menu.Item>Add to list</Menu.Item>
                </Menu.Popup>
              </Menu.Positioner>
            </Menu.Portal>
          </Menu.Root>
        </TooltipProvider>
      );
    }

    render(<MenuWithTooltip />);

    const trigger = screen.getByRole("button", { name: "More actions" });
    await user.hover(trigger);
    expect(await screen.findByText("More actions", undefined, SLOW)).toBeInTheDocument();

    await user.click(trigger);
    expect(await screen.findByRole("menuitem", { name: "Add to list" }, SLOW)).toBeInTheDocument();
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    await waitFor(() => expect(screen.queryByText("More actions")).toBeNull(), SLOW);

    await user.keyboard("{Escape}");
    await waitFor(
      () => expect(screen.queryByRole("menuitem", { name: "Add to list" })).toBeNull(),
      SLOW,
    );
    expect(trigger).toHaveFocus();
  });
});
