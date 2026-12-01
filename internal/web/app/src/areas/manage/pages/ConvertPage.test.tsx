import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { fetchConvertJobs } from "../lib/powertools";
import { ConvertPage } from "./ConvertPage";

vi.mock("../lib/powertools", async () => {
  const actual = await vi.importActual<typeof import("../lib/powertools")>("../lib/powertools");
  return { ...actual, fetchConvertJobs: vi.fn() };
});

beforeEach(() => vi.clearAllMocks());

function renderPage() {
  return render(
    <I18nProvider>
      <ConvertPage />
    </I18nProvider>,
  );
}

describe("ConvertPage", () => {
  it("renders the empty queue and offers no enqueue control", async () => {
    vi.mocked(fetchConvertJobs).mockResolvedValue([]);
    renderPage();
    expect(await screen.findByText("Conversion queue")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Convert" })).not.toBeInTheDocument();
  });

  it("lists convert jobs in the queue catalog state", async () => {
    vi.mocked(fetchConvertJobs).mockResolvedValue([
      {
        id: "job-convert-1",
        kind: "convert-managed-file",
        status: "running",
        progress: { current: 1, total: 4, unit: "files" },
      },
    ]);
    renderPage();
    expect(await screen.findByText("job-convert-1")).toBeInTheDocument();
  });
});
