import "@testing-library/jest-dom/vitest";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { StrictMode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "@/lib/api";
import { I18nProvider } from "@/lib/i18n";
import { FirstLibraryError } from "./orchestrate";
import { SetupWizard } from "./SetupWizard";

const mocks = vi.hoisted(() => ({
  bootstrapResume: vi.fn(),
  bootstrapSetup: vi.fn(),
  browseServerFolders: vi.fn(),
  createFirstLibrary: vi.fn(),
  fetchJobs: vi.fn(),
  fetchPlugins: vi.fn(),
}));

vi.mock("@/lib/graphql", async () => {
  const actual = await vi.importActual<typeof import("@/lib/graphql")>("@/lib/graphql");
  return {
    ...actual,
    browseServerFolders: mocks.browseServerFolders,
    fetchJobs: mocks.fetchJobs,
    fetchPlugins: mocks.fetchPlugins,
  };
});

vi.mock("./orchestrate", async () => {
  const actual = await vi.importActual<typeof import("./orchestrate")>("./orchestrate");
  return {
    ...actual,
    bootstrapResume: mocks.bootstrapResume,
    bootstrapSetup: mocks.bootstrapSetup,
    createFirstLibrary: mocks.createFirstLibrary,
  };
});

beforeEach(() => {
  mocks.fetchPlugins.mockResolvedValue([]);
});

function renderSetupWizard() {
  return render(
    <StrictMode>
      <I18nProvider>
        <SetupWizard />
      </I18nProvider>
    </StrictMode>,
  );
}

describe("SetupWizard folder picker", () => {
  beforeEach(() => {
    mocks.bootstrapResume.mockResolvedValue({
      alreadyBootstrapped: true,
      state: { complete: false, pluginsActivated: true },
    });
    mocks.fetchPlugins.mockResolvedValue([]);
    mocks.browseServerFolders.mockResolvedValue({
      name: "Server roots",
      path: "/",
      kind: "folder",
      children: [{ name: "Media", path: "/Volumes/Media", kind: "folder" }],
    });
  });

  afterEach(() => {
    cleanup();
    vi.useRealTimers();
    vi.clearAllMocks();
  });

  it("leaves live-source plugins out of the folder step (CORE-3984)", async () => {
    mocks.fetchPlugins.mockResolvedValue([
      { id: "music", displayName: "Music", active: true },
      { id: "livetv", displayName: "Live TV", active: true, capabilities: ["live-source"] },
    ]);
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    expect(await screen.findByRole("radio", { name: /Music/ })).toBeInTheDocument();
    expect(screen.queryByRole("radio", { name: /Live TV/ })).not.toBeInTheDocument();
  });

  it("shows no empty-plugins message while the plugin list loads, only when it is empty (CORE-3469)", async () => {
    let resolvePlugins: (list: unknown[]) => void = () => {};
    mocks.fetchPlugins.mockReturnValue(
      new Promise((resolve) => {
        resolvePlugins = resolve;
      }),
    );
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    expect(screen.queryByText("No plugins are installed.")).not.toBeInTheDocument();
    resolvePlugins([]);
    expect(await screen.findByText("No plugins are installed.")).toBeInTheDocument();
  });

  it("fills the root path from the server folder picker", async () => {
    const user = userEvent.setup();
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    await user.click(screen.getByRole("button", { name: "Browse…" }));
    await waitFor(() => {
      expect(mocks.browseServerFolders).toHaveBeenCalledWith(undefined);
    });
    expect(screen.getByText("Media")).toBeInTheDocument();
    await user.click(await screen.findByRole("button", { name: "Use this folder" }));

    await waitFor(() => {
      expect(screen.getByLabelText("Root folder")).toHaveValue("/");
    });
  });

  it("moves focus into the picker and returns it to Browse on Escape", async () => {
    const user = userEvent.setup();
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    await user.click(screen.getByRole("button", { name: "Browse…" }));
    await waitFor(() => expect(screen.getByRole("button", { name: /Media/ })).toHaveFocus());

    await user.keyboard("{Escape}");
    expect(screen.queryByRole("button", { name: "Use this folder" })).not.toBeInTheDocument();
    await waitFor(() => expect(screen.getByRole("button", { name: "Browse…" })).toHaveFocus());
  });

  it("opens at the top when the typed path can't be read, and says so", async () => {
    mocks.browseServerFolders.mockRejectedValueOnce(new Error("permission denied"));
    const user = userEvent.setup();
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    await user.type(screen.getByLabelText("Root folder"), "/srv/locked");
    await user.click(screen.getByRole("button", { name: "Browse…" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't open /srv/locked");
    expect(mocks.browseServerFolders).toHaveBeenNthCalledWith(1, "/srv/locked");
    expect(mocks.browseServerFolders).toHaveBeenNthCalledWith(2, undefined);
    expect(screen.getByText("Media")).toBeInTheDocument();
  });

  it("explains a picker that can't open at all instead of doing nothing", async () => {
    mocks.browseServerFolders.mockRejectedValue(new Error("permission denied"));
    const user = userEvent.setup();
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    await user.click(screen.getByRole("button", { name: "Browse…" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't read that folder.");
  });

  it("lets the owner skip the first Library and leave setup (CORE-4048)", async () => {
    const user = userEvent.setup();
    const assign = vi.fn();
    vi.stubGlobal("location", { ...window.location, assign });
    try {
      renderSetupWizard();
      await screen.findByRole("heading", { name: "Create your first Library" });
      await user.click(screen.getByRole("button", { name: /^Skip, add a Library later/ }));

      expect(assign).toHaveBeenCalled();
      expect(mocks.createFirstLibrary).not.toHaveBeenCalled();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("puts the caret in an empty root field when Continue is pressed", async () => {
    const user = userEvent.setup();
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Type the folder's path");
    const root = screen.getByLabelText("Root folder");
    await waitFor(() => expect(root).toHaveFocus());
    expect(root).toHaveAttribute("aria-invalid", "true");
  });
});

const FIRST_PARTY_PLUGINS = [
  { id: "filmtv", displayName: "Film & TV" },
  { id: "music", displayName: "Music" },
  { id: "photos", displayName: "Photos" },
  { id: "karaoke", displayName: "Karaoke" },
];

describe("SetupWizard first scan", () => {
  beforeEach(() => {
    mocks.bootstrapResume.mockResolvedValue({
      alreadyBootstrapped: true,
      state: { complete: false, pluginsActivated: true },
    });
    mocks.fetchPlugins.mockResolvedValue(FIRST_PARTY_PLUGINS);
    mocks.createFirstLibrary.mockResolvedValue({
      libraryID: "lib1",
      scanJobID: "job-scan-1",
      scanStatus: "queued",
    });
    mocks.fetchJobs.mockResolvedValue([
      {
        id: "job-scan-1",
        kind: "scan",
        status: "running",
        progress: { current: 214, total: 500, unit: "files", message: "Scanning" },
      },
    ]);
  });

  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("starts the first scan and ends on live scan progress", async () => {
    const user = userEvent.setup();
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    await user.type(screen.getByLabelText("Root folder"), "/media/films");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    await screen.findByRole("heading", { name: "Your library is filling up" });
    expect(mocks.createFirstLibrary).toHaveBeenCalledWith({
      title: "Films",
      pluginID: "filmtv",
      familyScope: "films",
      rootPath: "/media/films",
      progress: { rootsSet: false },
    });
    expect(await screen.findByText("214/500 files - Scanning")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Browse what's ready" })).toBeInTheDocument();
  });

  it("offers every media type the server's plugins provide (CORE-1156)", async () => {
    const user = userEvent.setup();
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    for (const name of ["Films", "TV Shows", "Music", "Photos", "Karaoke"]) {
      expect(await screen.findByRole("radio", { name })).toBeInTheDocument();
    }
    await user.click(screen.getByRole("radio", { name: "Photos" }));
    await user.type(screen.getByLabelText("Root folder"), "/media/photos");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    await waitFor(() => {
      expect(mocks.createFirstLibrary).toHaveBeenCalledWith(
        expect.objectContaining({ title: "Photos", pluginID: "photos", familyScope: null }),
      );
    });
  });

  it("ends on the scan with Browse what's ready and no migration offer (CORE-1605)", async () => {
    const user = userEvent.setup();
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    await user.type(screen.getByLabelText("Root folder"), "/media/films");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    await screen.findByRole("heading", { name: "Your library is filling up" });
    expect(screen.getByText("Step 3 of 3")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Browse what's ready" })).toBeInTheDocument();
    expect(screen.queryByText("Bring your library with you")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Choose a source" })).not.toBeInTheDocument();
  });

  it("says the library is ready once the first scan completes (CORE-1605)", async () => {
    mocks.fetchJobs.mockResolvedValue([{ id: "job-scan-1", kind: "scan", status: "completed" }]);
    const user = userEvent.setup();
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    await user.type(screen.getByLabelText("Root folder"), "/media/films");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(
      await screen.findByRole("heading", { name: "Your library is ready" }),
    ).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Your library is filling up" })).toBeNull();
  });

  it("says a stopped scan can be run again from the Console", async () => {
    mocks.fetchJobs.mockResolvedValue([{ id: "job-scan-1", kind: "scan", status: "failed" }]);
    const user = userEvent.setup();
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    await user.type(screen.getByLabelText("Root folder"), "/media/films");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(await screen.findByRole("heading", { name: "The scan stopped" })).toBeInTheDocument();
    expect(screen.getByText(/The scan stopped before it finished/)).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Your library is filling up" })).toBeNull();
  });

  it("shows the server error and retains partial Library progress for retry", async () => {
    mocks.createFirstLibrary
      .mockRejectedValueOnce(
        new FirstLibraryError(new Error("root is not readable"), {
          libraryID: "lib1",
          rootsSet: false,
        }),
      )
      .mockResolvedValueOnce({
        libraryID: "lib1",
        scanJobID: "job-scan-1",
        scanStatus: "queued",
      });
    const user = userEvent.setup();
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    await user.type(screen.getByLabelText("Root folder"), "/media/films");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("root is not readable");
    expect(screen.getByRole("heading", { name: "Create your first Library" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(mocks.createFirstLibrary).toHaveBeenNthCalledWith(
      2,
      expect.objectContaining({ progress: { libraryID: "lib1", rootsSet: false } }),
    );
    expect(
      await screen.findByRole("heading", { name: "Your library is filling up" }),
    ).toBeInTheDocument();
  });

  it("resumes a rootless Library without creating another one", async () => {
    mocks.bootstrapResume.mockResolvedValue({
      alreadyBootstrapped: true,
      state: { complete: false, pluginsActivated: true },
      firstLibraryProgress: { libraryID: "lib-existing", rootsSet: false },
    });
    const user = userEvent.setup();
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    await user.type(screen.getByLabelText("Root folder"), "/media/films");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(mocks.createFirstLibrary).toHaveBeenCalledWith(
      expect.objectContaining({
        progress: { libraryID: "lib-existing", rootsSet: false },
      }),
    );
  });

  it("keeps the folder editable and hides the field name when only the scan fails (CORE-1598)", async () => {
    mocks.createFirstLibrary.mockRejectedValueOnce(
      new FirstLibraryError(
        new ApiError("scanLibrary unavailable", 200),
        { libraryID: "lib1", rootsSet: true, rootPath: "/media/films" },
        true,
      ),
    );
    const user = userEvent.setup();
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    await user.type(screen.getByLabelText("Root folder"), "/media/films");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("The Library is created, but its first scan didn't start.");
    expect(document.body).not.toHaveTextContent("scanLibrary");
    expect(screen.getByLabelText("Root folder")).toBeEnabled();
    expect(screen.getByRole("button", { name: /^Browse/ })).toBeEnabled();
    await user.click(screen.getByRole("button", { name: "Continue" }));
    expect(mocks.createFirstLibrary).toHaveBeenNthCalledWith(
      2,
      expect.objectContaining({
        rootPath: "/media/films",
        progress: { libraryID: "lib1", rootsSet: true, rootPath: "/media/films" },
      }),
    );
  });

  it("names a missing folder inline and updates nothing until the path is fixed (CORE-1598)", async () => {
    mocks.createFirstLibrary
      .mockRejectedValueOnce(
        new FirstLibraryError(
          new ApiError("The folder /media/flims doesn't exist on the server.", 200),
          { rootsSet: false },
        ),
      )
      .mockResolvedValueOnce({ libraryID: "lib1", scanJobID: "job-scan-1", scanStatus: "queued" });
    const user = userEvent.setup();
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    const root = screen.getByLabelText("Root folder");
    await user.type(root, "/media/flims");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "The folder /media/flims doesn't exist on the server. Check the path, or choose the folder with Browse.",
    );
    expect(root).toBeEnabled();
    expect(root).toHaveAttribute("aria-invalid", "true");
    await waitFor(() => expect(root).toHaveFocus());

    await user.clear(root);
    await user.type(root, "/media/films");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(mocks.createFirstLibrary).toHaveBeenNthCalledWith(
      2,
      expect.objectContaining({ rootPath: "/media/films", progress: { rootsSet: false } }),
    );
    expect(
      await screen.findByRole("heading", { name: "Your library is filling up" }),
    ).toBeInTheDocument();
  });

  it("shows plain copy, not a GraphQL field name, for an internal failure (CORE-1598)", async () => {
    mocks.createFirstLibrary.mockRejectedValueOnce(
      new FirstLibraryError(new ApiError("createLibrary unavailable", 200), { rootsSet: false }),
    );
    const user = userEvent.setup();
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    await user.type(screen.getByLabelText("Root folder"), "/media/films");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "The server couldn't set up that folder.",
    );
    expect(document.body).not.toHaveTextContent("createLibrary");
  });

  it("names library type radios by their visible labels (CORE-1610)", async () => {
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    const group = screen.getByRole("group", { name: "Library type" });
    expect(group).toBeInTheDocument();
    expect(await screen.findByRole("radio", { name: "Films" })).toBeInTheDocument();
    expect(screen.getByRole("radio", { name: "TV Shows" })).toBeInTheDocument();
    expect(screen.queryByRole("radio", { name: /filmtv/ })).not.toBeInTheDocument();
  });

  it("surfaces scan polling failures through the existing setup error", async () => {
    mocks.fetchJobs.mockRejectedValue(new Error("offline"));
    const user = userEvent.setup();
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    await user.type(screen.getByLabelText("Root folder"), "/media/films");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Lost contact with the server");
    expect(mocks.fetchJobs).toHaveBeenCalledTimes(1);
  });

  it("clears a polling connectivity error after a successful empty response", async () => {
    mocks.fetchJobs.mockRejectedValueOnce(new Error("offline")).mockResolvedValue([]);
    const user = userEvent.setup();
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    await user.type(screen.getByLabelText("Root folder"), "/media/films");
    await user.click(screen.getByRole("button", { name: "Continue" }));
    expect(await screen.findByRole("alert")).not.toBeEmptyDOMElement();

    await waitFor(() => expect(mocks.fetchJobs).toHaveBeenCalledTimes(2), { timeout: 2_500 });
    await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());
  });

  it("does not overlap scan polling requests", async () => {
    let resolveJobs: ((jobs: unknown[]) => void) | undefined;
    mocks.fetchJobs.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveJobs = resolve;
        }),
    );
    const user = userEvent.setup();
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Create your first Library" });
    await user.type(screen.getByLabelText("Root folder"), "/media/films");
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
    try {
      await user.click(screen.getByRole("button", { name: "Continue" }));
      await screen.findByRole("heading", { name: "Your library is filling up" });
      expect(mocks.fetchJobs).toHaveBeenCalledTimes(1);
      await act(async () => vi.advanceTimersByTimeAsync(2_100));
      expect(mocks.fetchJobs).toHaveBeenCalledTimes(1);

      await act(async () => resolveJobs?.([]));
      expect(mocks.fetchJobs).toHaveBeenCalledTimes(1);
      await act(async () => vi.advanceTimersByTimeAsync(1_900));
      expect(mocks.fetchJobs).toHaveBeenCalledTimes(2);
    } finally {
      cleanup();
      vi.useRealTimers();
    }
  });
});

describe("SetupWizard setup URL", () => {
  beforeEach(() => {
    mocks.bootstrapResume.mockResolvedValue({
      alreadyBootstrapped: false,
      state: null,
    });
  });

  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
    vi.restoreAllMocks();
    window.history.replaceState(null, "", "/web/setup");
  });

  it("consumes the credential before network work and cannot resurrect it through history", async () => {
    const canary = "URL-TOKEN-CANARY";
    window.history.replaceState({ safe: true }, "", "/web/before-setup");
    window.history.pushState({ token: canary }, "", `/web/setup?keep=1&token=${canary}#start`);
    mocks.bootstrapResume.mockImplementation(async () => {
      expect(window.location.href).not.toContain(canary);
      expect(window.location.search).toBe("?keep=1");
      expect(window.location.hash).toBe("#start");
      expect(window.history.state).toBeNull();
      return { alreadyBootstrapped: false, state: null };
    });

    renderSetupWizard();

    expect(await screen.findByLabelText("Setup token")).toHaveValue(canary);
    expect(window.location.href).not.toContain(canary);

    window.history.back();
    await waitFor(() => expect(window.location.pathname).toBe("/web/before-setup"));
    expect(window.location.href).not.toContain(canary);

    window.history.forward();
    await waitFor(() => expect(window.location.pathname).toBe("/web/setup"));
    expect(window.location.href).not.toContain(canary);
    expect(window.history.state).toBeNull();
  });

  it("clears the credential after a failed bootstrap without rendering the canary", async () => {
    const canary = "FAILED-SETUP-TOKEN-CANARY";
    const user = userEvent.setup();
    const consoleDebug = vi.spyOn(console, "debug").mockImplementation(() => undefined);
    const consoleError = vi.spyOn(console, "error").mockImplementation(() => undefined);
    const consoleInfo = vi.spyOn(console, "info").mockImplementation(() => undefined);
    const consoleLog = vi.spyOn(console, "log").mockImplementation(() => undefined);
    const consoleWarn = vi.spyOn(console, "warn").mockImplementation(() => undefined);
    window.history.replaceState({ token: canary }, "", `/web/setup?token=${canary}`);
    mocks.bootstrapSetup.mockRejectedValue(new Error(canary));

    const view = renderSetupWizard();

    await user.click(await screen.findByRole("button", { name: "Continue" }));
    await user.type(screen.getByLabelText("Admin password"), "correct horse battery staple");
    await user.type(screen.getByLabelText("Confirm password"), "correct horse battery staple");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "The server couldn't finish this step.",
    );
    expect(view.container.textContent).not.toContain(canary);
    expect(window.location.href).not.toContain(canary);
    expect(JSON.stringify(window.history.state)).not.toContain(canary);
    expect(JSON.stringify(window.localStorage)).not.toContain(canary);
    expect(JSON.stringify(window.sessionStorage)).not.toContain(canary);
    expect(
      [consoleDebug, consoleError, consoleInfo, consoleLog, consoleWarn]
        .flatMap((spy) => spy.mock.calls)
        .flat()
        .join(" "),
    ).not.toContain(canary);

    await user.click(screen.getByRole("button", { name: "Back" }));
    expect(screen.getByLabelText("Setup token")).toHaveValue("");
  });

  it("asks for the token again instead of posting an empty one after a failed attempt", async () => {
    const user = userEvent.setup();
    window.history.replaceState(null, "", "/web/setup?token=ONE-USE-TOKEN");
    mocks.bootstrapSetup.mockRejectedValue(new ApiError("POST /api/setup failed", 429));

    renderSetupWizard();

    await user.click(await screen.findByRole("button", { name: "Continue" }));
    await user.type(screen.getByLabelText("Admin password"), "correct horse battery staple");
    await user.type(screen.getByLabelText("Confirm password"), "correct horse battery staple");
    await user.click(screen.getByRole("button", { name: "Continue" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Too many attempts.");

    await user.click(screen.getByRole("button", { name: "Continue" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Paste it again");
    await waitFor(() => expect(screen.getByLabelText("Setup token")).toHaveFocus());
    expect(mocks.bootstrapSetup).toHaveBeenCalledTimes(1);
  });

  it("rejects a blank password, focuses the field, then goes on to the folder", async () => {
    const user = userEvent.setup();
    mocks.bootstrapSetup.mockResolvedValue(undefined);
    window.history.replaceState(null, "", "/web/setup?token=TOKEN");

    renderSetupWizard();

    await user.click(await screen.findByRole("button", { name: "Continue" }));
    const password = screen.getByLabelText("Admin password");
    await user.type(password, "   ");
    await user.type(screen.getByLabelText("Confirm password"), "   ");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Enter an admin password.");
    await waitFor(() => expect(password).toHaveFocus());
    expect(password).toHaveAttribute("aria-invalid", "true");

    await user.clear(password);
    await user.type(password, "hunter22");
    await user.clear(screen.getByLabelText("Confirm password"));
    await user.type(screen.getByLabelText("Confirm password"), "hunter22");
    await user.click(screen.getByRole("button", { name: "Continue" }));
    expect(
      await screen.findByRole("heading", { name: "Create your first Library" }),
    ).toBeInTheDocument();
  });

  it("clears the credential after a successful bootstrap", async () => {
    const canary = "SUCCESSFUL-SETUP-TOKEN-CANARY";
    const user = userEvent.setup();
    window.history.replaceState(null, "", `/web/setup?token=${canary}`);
    mocks.bootstrapSetup.mockResolvedValue(undefined);
    mocks.fetchPlugins.mockResolvedValue([]);

    const view = renderSetupWizard();

    await user.click(await screen.findByRole("button", { name: "Continue" }));
    await user.type(screen.getByLabelText("Admin password"), "correct horse battery staple");
    await user.type(screen.getByLabelText("Confirm password"), "correct horse battery staple");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(
      await screen.findByRole("heading", { name: "Create your first Library" }),
    ).toBeInTheDocument();
    expect(mocks.bootstrapSetup).toHaveBeenCalledWith(
      expect.objectContaining({
        token: canary,
      }),
    );
    expect(window.location.href).not.toContain(canary);
    expect(JSON.stringify(window.localStorage)).not.toContain(canary);
    expect(JSON.stringify(window.sessionStorage)).not.toContain(canary);
    expect(view.container.textContent).not.toContain(canary);

    view.unmount();
    renderSetupWizard();
    expect(await screen.findByLabelText("Setup token")).toHaveValue("");
  });

  it("does not restore a consumed credential after unmount and remount", async () => {
    const canary = "UNMOUNTED-TOKEN-CANARY";
    window.history.replaceState(null, "", `/web/setup?token=${canary}`);

    const first = renderSetupWizard();
    expect(await screen.findByLabelText("Setup token")).toHaveValue(canary);
    first.unmount();

    renderSetupWizard();
    expect(await screen.findByLabelText("Setup token")).toHaveValue("");
    expect(window.location.href).not.toContain(canary);
  });
});

describe("SetupWizard pending claim (CORE-5300)", () => {
  beforeEach(() => {
    window.history.replaceState(null, "", "/web/setup");
    mocks.fetchPlugins.mockResolvedValue([]);
  });

  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("requires a token even when the setup probe reports it as optional", async () => {
    const user = userEvent.setup();
    mocks.bootstrapResume.mockResolvedValue({
      alreadyBootstrapped: false,
      state: null,
      tokenRequired: false,
    });
    mocks.bootstrapSetup.mockResolvedValue(undefined);
    renderSetupWizard();

    const token = await screen.findByLabelText("Setup token");
    await user.click(screen.getByRole("button", { name: "Continue" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Paste the setup token from the server's startup output to continue.",
    );
    expect(screen.queryByLabelText("Admin password")).not.toBeInTheDocument();
    expect(mocks.bootstrapSetup).not.toHaveBeenCalled();
    await user.type(token, "setup-token");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    await user.type(screen.getByLabelText("Admin password"), "correct horse battery staple");
    await user.type(screen.getByLabelText("Confirm password"), "correct horse battery staple");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(
      await screen.findByRole("heading", { name: "Create your first Library" }),
    ).toBeInTheDocument();
    expect(mocks.bootstrapSetup).toHaveBeenCalledWith(
      expect.objectContaining({ token: "setup-token", securityMode: "home" }),
    );
  });

  it("reaches the first scan after only a password, an owner name and a folder (CORE-1605)", async () => {
    const user = userEvent.setup();
    mocks.bootstrapResume.mockResolvedValue({
      alreadyBootstrapped: false,
      state: null,
      tokenRequired: false,
    });
    mocks.bootstrapSetup.mockResolvedValue(undefined);
    mocks.fetchPlugins.mockResolvedValue(FIRST_PARTY_PLUGINS);
    mocks.createFirstLibrary.mockResolvedValue({
      libraryID: "lib1",
      scanJobID: "job-scan-1",
      scanStatus: "queued",
    });
    mocks.fetchJobs.mockResolvedValue([{ id: "job-scan-1", kind: "scan", status: "running" }]);
    renderSetupWizard();

    await user.type(await screen.findByLabelText("Setup token"), "setup-token");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    await user.type(await screen.findByLabelText("Admin password"), "correct horse battery staple");
    await user.type(screen.getByLabelText("Confirm password"), "correct horse battery staple");
    const owner = screen.getByLabelText("Owner profile name");
    await user.clear(owner);
    await user.type(owner, "Sam");
    expect(screen.getByText("Step 1 of 3")).toBeInTheDocument();
    expect(screen.queryByRole("radio")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(
      await screen.findByRole("heading", { name: "Create your first Library" }),
    ).toBeInTheDocument();
    expect(screen.getByText("Step 2 of 3")).toBeInTheDocument();
    expect(mocks.bootstrapSetup).toHaveBeenCalledWith(
      expect.objectContaining({ profileName: "Sam", securityMode: "home" }),
    );
    expect(screen.queryByRole("switch")).not.toBeInTheDocument();
    await user.type(screen.getByLabelText("Root folder"), "/media/films");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(
      await screen.findByRole("heading", { name: "Your library is filling up" }),
    ).toBeInTheDocument();
    expect(mocks.createFirstLibrary).toHaveBeenCalledWith(
      expect.objectContaining({ pluginID: "filmtv", rootPath: "/media/films" }),
    );
  });

  it("keeps the token step when the server requires the token", async () => {
    mocks.bootstrapResume.mockResolvedValue({
      alreadyBootstrapped: false,
      state: null,
      tokenRequired: true,
    });
    renderSetupWizard();

    expect(
      await screen.findByRole("heading", { name: "Unlock with the setup token" }),
    ).toBeInTheDocument();
    expect(screen.getByLabelText("Setup token")).toHaveValue("");
  });
});

describe("SetupWizard resume (CORE-1604, CORE-1605)", () => {
  beforeEach(() => {
    mocks.bootstrapResume.mockResolvedValue({
      alreadyBootstrapped: true,
      state: { complete: false, pluginsActivated: true },
    });
    mocks.fetchPlugins.mockResolvedValue(FIRST_PARTY_PLUGINS);
  });

  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("resumes at First library offering every installed plugin's types", async () => {
    renderSetupWizard();

    expect(
      await screen.findByRole("heading", { name: "Create your first Library" }),
    ).toBeInTheDocument();
    expect(screen.getByText("Step 2 of 3")).toBeInTheDocument();
    for (const name of ["Films", "Music", "Photos"]) {
      expect(await screen.findByRole("radio", { name })).toBeInTheDocument();
    }
  });
});

describe("SetupWizard first-run steps (CORE-1601, CORE-1610, CORE-1600)", () => {
  beforeEach(() => {
    window.history.replaceState(null, "", "/web/setup");
    mocks.fetchPlugins.mockResolvedValue([]);
    mocks.bootstrapResume.mockResolvedValue({
      alreadyBootstrapped: false,
      state: null,
      tokenRequired: false,
    });
  });

  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("counts steps from the admin password, not the token", async () => {
    mocks.bootstrapResume.mockResolvedValue({
      alreadyBootstrapped: false,
      state: null,
      tokenRequired: true,
    });
    renderSetupWizard();

    await screen.findByRole("heading", { name: "Unlock with the setup token" });
    expect(screen.queryByText(/^Step \d+ of/)).not.toBeInTheDocument();
  });

  it("offers the LAN address on the token step when the server reports one", async () => {
    mocks.bootstrapResume.mockResolvedValue({
      alreadyBootstrapped: false,
      state: null,
      tokenRequired: true,
      lanUrls: ["http://192.168.1.10:8800/web/setup"],
    });
    renderSetupWizard();

    const link = await screen.findByRole("link", {
      name: "On the same network as the server? Open http://192.168.1.10:8800/web/setup to reach setup.",
    });
    expect(link).toHaveAttribute("href", "http://192.168.1.10:8800/web/setup");
  });

  it("shows the 8-character rule, refuses a shorter password and toggles visibility", async () => {
    const user = userEvent.setup();
    renderSetupWizard();

    await user.type(await screen.findByLabelText("Setup token"), "setup-token");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    const password = await screen.findByLabelText("Admin password");
    expect(screen.getByText("Step 1 of 3")).toBeInTheDocument();
    expect(password).toHaveAccessibleDescription("At least 8 characters.");
    await user.type(password, "seven77");
    await user.type(screen.getByLabelText("Confirm password"), "seven77");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Admin password must be at least 8 characters.",
    );
    expect(password).toHaveAttribute("aria-invalid", "true");
    expect(mocks.bootstrapSetup).not.toHaveBeenCalled();

    const toggle = screen.getByRole("button", { name: "Show password" });
    expect(password).toHaveAttribute("type", "password");
    await user.click(toggle);
    expect(password).toHaveAttribute("type", "text");
    expect(screen.getByLabelText("Confirm password")).toHaveAttribute("type", "text");
    expect(screen.getByRole("button", { name: "Hide password" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
  });

  it("returns to the password step when the server refuses a short password", async () => {
    mocks.bootstrapSetup.mockRejectedValueOnce(
      new ApiError("Admin password must be at least 8 characters.", 400),
    );
    const user = userEvent.setup();
    renderSetupWizard();

    await user.type(await screen.findByLabelText("Setup token"), "setup-token");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    await user.type(await screen.findByLabelText("Admin password"), "correct horse battery staple");
    await user.type(screen.getByLabelText("Confirm password"), "correct horse battery staple");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Admin password must be at least 8 characters.",
    );
    expect(screen.getByRole("heading", { name: "Create the owner account" })).toBeInTheDocument();
  });
});

describe("SetupWizard French catalog (CORE-1310)", () => {
  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("opens a fresh server's token step in French", async () => {
    mocks.bootstrapResume.mockResolvedValue({ alreadyBootstrapped: false, state: null });
    render(
      <I18nProvider initialLocale="fr">
        <SetupWizard />
      </I18nProvider>,
    );

    expect(
      await screen.findByRole("heading", {
        level: 1,
        name: "Déverrouiller avec le jeton de configuration",
      }),
    ).toBeInTheDocument();
    expect(screen.getByRole("textbox", { name: "Jeton de configuration" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Continuer" })).toBeInTheDocument();
  });
});
