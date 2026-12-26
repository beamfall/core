import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { LegacyPageWorkbenchBanner } from "./LegacyPageWorkbenchBanner";

describe("LegacyPageWorkbenchBanner", () => {
  it("points to the File Manager in the display language", () => {
    render(
      <I18nProvider initialLocale="fr">
        <LegacyPageWorkbenchBanner featureLabel="Gestion des étiquettes" />
      </I18nProvider>,
    );
    expect(
      screen.getByText(
        "Gestion des étiquettes se trouve maintenant dans le gestionnaire de fichiers de chaque bibliothèque.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByRole("link")).toHaveTextContent("Ouvrir le gestionnaire de fichiers");
  });
});
