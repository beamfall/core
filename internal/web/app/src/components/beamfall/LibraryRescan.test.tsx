import "@testing-library/jest-dom/vitest";
import { act, cleanup, render, renderHook, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "@/lib/api";
import { fetchJobEvents, fetchJobs, scanLibrary } from "@/lib/graphql";
import type { JobInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import {
  adoptServerScans,
  RescanAllButton,
  RescanStatus,
  rescanState,
  resetRescansForTest,
  startRescan,
  useAnyRescanActive,
} from "./LibraryRescan";

vi.mock("@/lib/graphql", () => ({
  fetchJobEvents: vi.fn(),
  fetchJobs: vi.fn(),
  scanLibrary: vi.fn(),
}));

function job(status: string): JobInfo {
  return {
    id: "job-1",
    kind: "scan",
    status,
    progress: { current: 0, total: 0, unit: "" },
  };
}

// Lets pending reads settle and runs the timers due within ms.
async function advance(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

beforeEach(() => {
  vi.useFakeTimers();
  resetRescansForTest();
  vi.mocked(scanLibrary).mockReset().mockResolvedValue({ id: "job-1", status: "queued" });
  vi.mocked(fetchJobs)
    .mockReset()
    .mockResolvedValue([job("running")]);
  vi.mocked(fetchJobEvents).mockReset().mockResolvedValue([]);
});

afterEach(() => {
  cleanup();
  resetRescansForTest();
  vi.useRealTimers();
});

describe("library rescan tracker", () => {
  it("stops polling and claims nothing running once the jobs read is refused", async () => {
    const active = renderHook(() => useAnyRescanActive());
    await act(() => startRescan("library-1", ["/media"]));
    await advance(1500);
    expect(fetchJobs).toHaveBeenCalledTimes(1);
    expect(active.result.current).toBe(true);

    // The Console is locked, or the admin window lapsed.
    vi.mocked(fetchJobs).mockRejectedValue(new ApiError("admin session required", 403));
    await advance(1500);
    expect(fetchJobs).toHaveBeenCalledTimes(2);
    expect(active.result.current).toBe(false);

    await advance(60000);
    expect(fetchJobs).toHaveBeenCalledTimes(2);
  });

  it("catches up when a rescan control is shown again after unlock", async () => {
    await act(() => startRescan("library-1", ["/media"]));
    vi.mocked(fetchJobs).mockRejectedValue(new ApiError("admin session required", 403));
    await advance(1500);
    expect(fetchJobs).toHaveBeenCalledTimes(1);
    expect(rescanState("library-1").phase).toBe("scanning");

    // Unlocking remounts the gated page; the scan finished meanwhile.
    vi.mocked(fetchJobs).mockResolvedValue([job("succeeded")]);
    render(
      <I18nProvider>
        <RescanStatus libraryID="library-1" hasRoots />
      </I18nProvider>,
    );
    await advance(0);

    expect(fetchJobs).toHaveBeenCalledTimes(2);
    expect(screen.getByRole("status")).toHaveTextContent("Scan finished");
    // Polling stopped; only the shown card's slow look for scans started
    // elsewhere reads the jobs list, once per 15 s (CORE-1135).
    await advance(60000);
    expect(fetchJobs).toHaveBeenCalledTimes(6);
  });

  it("keeps retrying through a failure that is not a refusal", async () => {
    const active = renderHook(() => useAnyRescanActive());
    await act(() => startRescan("library-1", ["/media"]));
    vi.mocked(fetchJobs).mockRejectedValue(new Error("network down"));
    await advance(4500);

    expect(fetchJobs).toHaveBeenCalledTimes(3);
    expect(active.result.current).toBe(true);
  });

  it("reports a job that aged out of the list as unknown, not finished (CORE-2012)", async () => {
    render(
      <I18nProvider>
        <RescanStatus libraryID="library-1" hasRoots />
      </I18nProvider>,
    );
    await act(() => startRescan("library-1", ["/media"]));
    // The running job drops off the jobs list before it is seen finishing.
    vi.mocked(fetchJobs).mockResolvedValue([]);
    await advance(1500);

    expect(rescanState("library-1").phase).toBe("unknown");
    const status = screen.getByRole("status");
    expect(status).toHaveTextContent("Scan result unknown");
    expect(status).toHaveTextContent("scan again");
    expect(status).not.toHaveTextContent("Scan finished");
  });

  it("says how many files a finished scan checked (CORE-2012)", async () => {
    render(
      <I18nProvider>
        <RescanStatus libraryID="library-1" hasRoots />
      </I18nProvider>,
    );
    await act(() => startRescan("library-1", ["/media"]));
    vi.mocked(fetchJobs).mockResolvedValue([
      {
        ...job("completed"),
        progress: { current: 42, total: 42, unit: "files" },
      },
    ]);
    await advance(1500);

    const status = screen.getByRole("status");
    expect(status).toHaveTextContent("Scan finished");
    expect(status).toHaveTextContent("Checked 42 files.");
  });

  it("says what a finished scan added and what needs a match (CORE-2040)", async () => {
    render(
      <MemoryRouter>
        <I18nProvider>
          <RescanStatus libraryID="library-1" hasRoots />
        </I18nProvider>
      </MemoryRouter>,
    );
    await act(() => startRescan("library-1", ["/media"]));
    vi.mocked(fetchJobs).mockResolvedValue([
      {
        ...job("completed"),
        progress: { current: 1204, total: 1204, unit: "files" },
      },
    ]);
    vi.mocked(fetchJobEvents).mockResolvedValue([
      {
        id: "1",
        jobID: "job-1",
        occurredAt: "",
        type: "running",
        payload: '{"status":"running"}',
      },
      {
        id: "2",
        jobID: "job-1",
        occurredAt: "",
        type: "scan-summary",
        payload: '{"filesChecked":1204,"added":12,"changed":0,"missing":0,"unmatched":3}',
      },
    ]);
    await advance(1500);

    expect(fetchJobEvents).toHaveBeenCalledWith("job-1");
    const status = screen.getByRole("status");
    expect(status).toHaveTextContent("Checked 1,204 files. 12 added · 3 need a match");
    expect(status).not.toHaveTextContent("updated");
    expect(screen.getByRole("link", { name: "Fix unmatched items" })).toHaveAttribute(
      "href",
      "/manage/unmatched",
    );
  });
});

function serverScan(id: string, status: string, libraryID: string | null, kind = "scan"): JobInfo {
  return {
    id,
    kind,
    status,
    progress: { current: 3, total: 0, unit: "files" },
    target: libraryID ? { libraryID, libraryTitle: "Movies", root: "/media" } : null,
  };
}

function card(libraryID = "library-1") {
  return render(
    <I18nProvider>
      <MemoryRouter>
        <RescanStatus libraryID={libraryID} hasRoots />
      </MemoryRouter>
    </I18nProvider>,
  );
}

describe("scans this tab did not start (CORE-1135)", () => {
  it("shows Scanning on load for a scan another device started", async () => {
    vi.mocked(fetchJobs).mockResolvedValue([serverScan("other-1", "running", "library-1")]);
    card();
    await advance(0);

    expect(fetchJobs).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("status")).toHaveTextContent("Scanning");
    expect(rescanState("library-1").jobs.map((j) => j.id)).toEqual(["other-1"]);

    // The adopted scan is followed to its end like one started here.
    vi.mocked(fetchJobs).mockResolvedValue([serverScan("other-1", "completed", "library-1")]);
    await advance(1500);
    expect(rescanState("library-1").phase).toBe("done");
  });

  it("picks up a scan started elsewhere while the card is idle", async () => {
    vi.mocked(fetchJobs).mockResolvedValue([]);
    card();
    await advance(0);
    expect(screen.queryByRole("status")).toBeNull();

    vi.mocked(fetchJobs).mockResolvedValue([serverScan("other-1", "queued", "library-1")]);
    await advance(15000);
    expect(screen.getByRole("status")).toHaveTextContent("Scanning");
  });

  it("ignores other libraries, other job kinds, settled jobs and redacted targets", () => {
    const adopted = adoptServerScans([
      serverScan("a", "running", "library-2"),
      serverScan("b", "running", "library-1", "artwork-sweep"),
      serverScan("c", "completed", "library-1"),
      serverScan("d", "running", null),
    ]);

    expect(adopted).toBe(true);
    expect(rescanState("library-1").phase).toBe("idle");
    expect(rescanState("library-2").phase).toBe("scanning");
  });

  it("adds another device's folder scan to a rescan this tab is following", async () => {
    await act(() => startRescan("library-1", ["/media"]));
    vi.mocked(fetchJobs).mockResolvedValue([
      { ...serverScan("job-1", "running", "library-1") },
      serverScan("other-1", "running", "library-1"),
    ]);
    await advance(1500);

    expect(rescanState("library-1").jobs.map((j) => j.id)).toEqual(["job-1", "other-1"]);
    expect(rescanState("library-1").phase).toBe("scanning");
  });

  it("leaves a rescan that is still being queued to record its own jobs", () => {
    vi.mocked(scanLibrary).mockReturnValue(new Promise(() => {}));
    void startRescan("library-1", ["/media"]);

    expect(adoptServerScans([serverScan("other-1", "running", "library-1")])).toBe(false);
    expect(rescanState("library-1").phase).toBe("starting");
  });
});

describe("RescanAllButton disabled reason", () => {
  it("explains inline via aria-describedby when no libraries or folders exist", () => {
    const view = render(
      <I18nProvider>
        <RescanAllButton libraries={[]} />
      </I18nProvider>,
    );
    const btn = screen.getByRole("button", { name: "Rescan all libraries" });
    expect(btn).toBeDisabled();
    expect(btn).toHaveAccessibleDescription("Add a library first.");

    view.rerender(
      <I18nProvider>
        <RescanAllButton libraries={[{ id: "l1", roots: [] }]} />
      </I18nProvider>,
    );
    expect(btn).toBeDisabled();
    expect(btn).toHaveAccessibleDescription("Add a folder to this library before scanning.");

    view.rerender(
      <I18nProvider>
        <RescanAllButton libraries={[{ id: "l1", roots: ["/media"] }]} />
      </I18nProvider>,
    );
    expect(btn).toBeEnabled();
    expect(btn).not.toHaveAttribute("aria-describedby");
  });

  it("explains inline via aria-describedby while a scan is running", async () => {
    vi.mocked(scanLibrary).mockResolvedValue({ id: "job-1", status: "queued" });
    await act(() => startRescan("l1", ["/media"]));
    render(
      <I18nProvider>
        <RescanAllButton libraries={[{ id: "l1", roots: ["/media"] }]} />
      </I18nProvider>,
    );
    const btn = screen.getByRole("button", { name: "Scanning…" });
    expect(btn).toBeDisabled();
    expect(btn).toHaveAccessibleDescription(
      "A scan is running. Items appear as it brings them in.",
    );
  });
});
