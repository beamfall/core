import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { CREDITS, type Credit, creditsOfKind, fetchServerVersion, HELP_URL } from "@/lib/about";
import { I18nProvider } from "@/lib/i18n";
import { HelpAboutPage } from "./HelpAboutPage";

vi.mock("@/components/chrome/AppShell", () => ({
  AppShell: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("../components/ViewerActions", () => ({ ViewerActions: () => null }));
const session = vi.hoisted(() => ({ profile: "adult" }));
vi.mock("@/lib/session", () => ({ useSession: () => ({ session }) }));
vi.mock("@/lib/about", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/about")>()),
  fetchServerVersion: vi.fn(async () => "1.4.2"),
}));

function renderPage() {
  return render(
    <I18nProvider>
      <MemoryRouter>
        <HelpAboutPage />
      </MemoryRouter>
    </I18nProvider>,
  );
}

afterEach(() => {
  cleanup();
  session.profile = "adult";
});

describe("HelpAboutPage (CORE-2015)", () => {
  it("shows the server version, the help site and the report path", async () => {
    renderPage();
    expect(await screen.findByText("Beamfall server 1.4.2")).toBeInTheDocument();
    expect(fetchServerVersion).toHaveBeenCalled();
    const help = screen.getByRole("link", { name: /Open the Beamfall help site/ });
    expect(help).toHaveAttribute("href", HELP_URL);
    expect(help).toHaveAttribute("rel", "noopener noreferrer");
    expect(screen.getByRole("link", { name: /log bundle from server settings/ })).toHaveAttribute(
      "href",
      "/console/logs",
    );
  });

  it("sends a child Profile to an adult instead of the Console", async () => {
    session.profile = "child";
    renderPage();
    await screen.findByText("Beamfall server 1.4.2");
    expect(screen.queryByRole("link", { name: /from server settings/ })).toBeNull();
    expect(screen.getByText(/Ask an adult on this server/)).toBeInTheDocument();
  });

  it("lists every credit from CREDITS as a link to its site", async () => {
    renderPage();
    await screen.findByText("Beamfall server 1.4.2");
    for (const credit of CREDITS) {
      expect(screen.getByRole("link", { name: credit.name })).toHaveAttribute("href", credit.url);
    }
  });

  it("groups credits by kind, so a data source needs only a list entry", () => {
    const list: Credit[] = [
      { kind: "software", name: "A", url: "https://a.example" },
      { kind: "data", name: "B", url: "https://b.example" },
      { kind: "software", name: "C", url: "https://c.example" },
    ];
    expect(creditsOfKind("software", list).map((c) => c.name)).toEqual(["A", "C"]);
    expect(creditsOfKind("data", list).map((c) => c.name)).toEqual(["B"]);
  });
});
