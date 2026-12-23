import { fireEvent, render, screen, within } from "@testing-library/react";
import { beforeEach, expect, it } from "vitest";
import { readPosterSize } from "@/components/chrome/posterSize";
import { I18nProvider } from "@/lib/i18n";
import { PosterSizeSettings } from "./PosterSizeSettings";

beforeEach(() => localStorage.clear());

it("sets the phone size from a desktop and leaves the others alone (CORE-5010)", () => {
  render(
    <I18nProvider>
      <PosterSizeSettings />
    </I18nProvider>,
  );
  const phone = within(screen.getByRole("group", { name: "Phone" }));
  fireEvent.click(phone.getByRole("button", { name: "Small" }));
  expect(phone.getByRole("button", { name: "Small", pressed: true })).toBeTruthy();
  expect(readPosterSize("phone")).toBe("small");
  expect(readPosterSize("tablet")).toBe("large");
  expect(readPosterSize("desktop")).toBe("large");
});
