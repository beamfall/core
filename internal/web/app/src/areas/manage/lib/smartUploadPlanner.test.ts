import { describe, expect, it, vi } from "vitest";
import {
  collectDroppedFiles,
  computeLocalSmartDestination,
  planMediaUploads,
} from "./smartUploadPlanner";

describe("smartUploadPlanner", () => {
  it("computes local smart destinations for movies, tv seasons, and direct folders", () => {
    expect(
      computeLocalSmartDestination("/media/films", "Inception (2010).mkv", "", "auto"),
    ).toEqual({
      destination: "/media/films/Inception (2010)",
      placementKind: "title-year",
    });

    expect(computeLocalSmartDestination("/media/films", "Dune.2021.1080p.mkv", "", "auto")).toEqual(
      {
        destination: "/media/films/Dune (2021)",
        placementKind: "title-year",
      },
    );

    expect(
      computeLocalSmartDestination(
        "/media/tv",
        "Severance.S02E03.mkv",
        "Severance/Season 02",
        "auto",
      ),
    ).toEqual({
      destination: "/media/tv/Severance/Season 02",
      placementKind: "sequence",
    });

    expect(
      computeLocalSmartDestination("/media/photos", "IMG_0042.jpg", "Summer/Trip", "auto"),
    ).toEqual({
      destination: "/media/photos/Summer/Trip",
      placementKind: "folder",
    });

    expect(
      computeLocalSmartDestination("/media/photos/2026", "clip.mp4", "Day1", "folder"),
    ).toEqual({
      destination: "/media/photos/2026/Day1",
      placementKind: "folder",
    });
  });

  it("collects nested files recursively via DataTransferItem.webkitGetAsEntry", async () => {
    const fileA = new File(["a"], "Show.S01E01.mkv", { type: "video/x-matroska" });
    const fileB = new File(["b"], "Show.S01E02.mkv", { type: "video/x-matroska" });

    const makeFileEntry = (f: File) => ({
      isFile: true,
      isDirectory: false,
      name: f.name,
      file: (cb: (file: File) => void) => cb(f),
      createReader: () => ({ readEntries: (cb: (e: never[]) => void) => cb([]) }),
    });

    let readSeasonCount = 0;
    const seasonEntry = {
      isFile: false,
      isDirectory: true,
      name: "Season 01",
      file: () => {},
      createReader: () => ({
        readEntries: (cb: (entries: unknown[]) => void) => {
          readSeasonCount++;
          cb(readSeasonCount === 1 ? [makeFileEntry(fileA), makeFileEntry(fileB)] : []);
        },
      }),
    };

    let readRootCount = 0;
    const showEntry = {
      isFile: false,
      isDirectory: true,
      name: "Show",
      file: () => {},
      createReader: () => ({
        readEntries: (cb: (entries: unknown[]) => void) => {
          readRootCount++;
          cb(readRootCount === 1 ? [seasonEntry] : []);
        },
      }),
    };

    const dt = {
      items: [{ webkitGetAsEntry: () => showEntry }],
      files: [],
    } as unknown as DataTransfer;

    const collected = await collectDroppedFiles(dt);
    expect(collected).toHaveLength(2);
    expect(collected[0]).toEqual({ file: fileA, relativeDir: "Show/Season 01" });
    expect(collected[1]).toEqual({ file: fileB, relativeDir: "Show/Season 01" });
  });

  it("calls POST /api/media/uploads/plan", async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          plans: [
            {
              clientID: "c1",
              fileName: "Inception (2010).mkv",
              relativeDir: "",
              destination: "/lib/Inception (2010)",
              placementKind: "title-year",
              conflict: true,
            },
          ],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      ),
    );
    vi.stubGlobal("fetch", fetchMock);

    const plans = await planMediaUploads("lib-1", "/lib", "auto", [
      { clientID: "c1", fileName: "Inception (2010).mkv", relativeDir: "" },
    ]);

    expect(plans).toHaveLength(1);
    expect(plans[0].conflict).toBe(true);
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/media/uploads/plan",
      expect.objectContaining({ method: "POST" }),
    );
    vi.unstubAllGlobals();
  });
});
