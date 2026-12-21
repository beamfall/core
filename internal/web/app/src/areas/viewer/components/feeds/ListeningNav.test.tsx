import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";
import { expect, it } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { ListeningNav } from "./ListeningNav";

function Address() {
  const location = useLocation();
  return <output>{location.pathname + location.search}</output>;
}

it("keeps shortcuts inside listening pages and leaves typing, chords and dialogs alone", async () => {
  const { unmount } = render(
    <I18nProvider>
      <MemoryRouter>
        <ListeningNav nodeID="shows" libraryID="lib" />
        <input aria-label="Query" />
        <Address />
      </MemoryRouter>
    </I18nProvider>,
  );
  const key = (key: string) => fireEvent.keyDown(document.body, { key });
  for (const [shortcut, view] of [
    ["2", "discover"],
    ["3", "new"],
    ["4", "progress"],
    ["h", "history"],
    ["u", "queue"],
  ]) {
    key(shortcut);
    expect(screen.getByRole("status")).toHaveTextContent("/n/shows/feeds?listen=" + view);
  }
  fireEvent.keyDown(screen.getByLabelText("Query"), { key: "h" });
  fireEvent.keyDown(document.body, { key: "1", metaKey: true });
  expect(screen.getByRole("status")).toHaveTextContent("listen=queue");
  key("1");
  expect(screen.getByRole("status")).toHaveTextContent("/n/shows/all");
  key("?");
  const dialog = await screen.findByRole("dialog");
  fireEvent.keyDown(dialog, { key: "u" });
  expect(dialog).toHaveTextContent("New releases");
  unmount();
  expect(key("u")).toBe(true);
});
