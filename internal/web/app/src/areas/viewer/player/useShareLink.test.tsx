import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { graphql } from "@/lib/api";
import { I18nProvider } from "@/lib/i18n";
import { useRemoteShare, useShareLink } from "./useShareLink";

const LINK = "http://192.168.4.3:8800/web/watch/abc?t=42";

function Harness() {
  const { share, node } = useShareLink("Title");
  return (
    <>
      <button type="button" onClick={() => share(LINK)}>
        go
      </button>
      {node}
    </>
  );
}

function stubNav(share: unknown) {
  Object.defineProperty(navigator, "share", { value: share, configurable: true });
  Object.defineProperty(navigator, "clipboard", { value: undefined, configurable: true });
}

function setup() {
  render(
    <I18nProvider>
      <Harness />
    </I18nProvider>,
  );
  fireEvent.click(screen.getByText("go"));
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("useShareLink", () => {
  it("falls back to execCommand copy with a toast when the clipboard API is missing", async () => {
    stubNav(undefined);
    const exec = vi.fn(() => true);
    Object.defineProperty(document, "execCommand", { value: exec, configurable: true });
    setup();
    expect(await screen.findByText("Link copied")).toBeInTheDocument();
    expect(exec).toHaveBeenCalledWith("copy");
  });

  it("shows a manual-copy dialog with the link when every copy path fails", async () => {
    stubNav(undefined);
    Object.defineProperty(document, "execCommand", { value: () => false, configurable: true });
    setup();
    const input = await screen.findByDisplayValue(LINK);
    expect(input).toHaveAttribute("readonly");
    await waitFor(() => expect(screen.queryByText("Link copied")).not.toBeInTheDocument());
  });

  it("stays silent when the user cancels the share sheet", async () => {
    const share = vi.fn().mockRejectedValue(new DOMException("x", "AbortError"));
    stubNav(share);
    setup();
    await waitFor(() => expect(share).toHaveBeenCalled());
    expect(screen.queryByText("Link copied")).not.toBeInTheDocument();
    expect(screen.queryByDisplayValue(LINK)).not.toBeInTheDocument();
  });
});

vi.mock("@/lib/api", () => ({ graphql: vi.fn() }));

function RemoteHarness({ path }: { path: string }) {
  const remote = useRemoteShare("Sample");
  return (
    <>
      <button type="button" onClick={() => remote.open(path)}>
        Get link
      </button>
      {remote.node}
    </>
  );
}
it.each(["/watch/media-alpha?t=0", "/n/library-local"])(
  "shares %s with only the public origin",
  async (path) => {
    const share = vi.fn().mockResolvedValue(undefined);
    stubNav(share);
    vi.mocked(graphql).mockResolvedValue({
      connectionEndpoints: {
        endpoints: [{ kind: "self-hosted-relay", url: "https://relay.example" }],
      },
    });
    render(
      <I18nProvider>
        <RemoteHarness path={path} />
      </I18nProvider>,
    );
    fireEvent.click(screen.getByText("Get link"));
    const url = "https://relay.example/web" + path;
    expect(await screen.findByDisplayValue(url)).toBeInTheDocument();
    expect(screen.queryByText("Open in Beamfall") !== null).toBe(path.startsWith("/watch/"));
    fireEvent.click(screen.getByRole("button", { name: "Share" }));
    expect(share).toHaveBeenCalledWith({ title: "Sample", url });
  },
);
it("explains missing endpoints without sharing a LAN URL", async () => {
  const share = vi.fn();
  stubNav(share);
  vi.mocked(graphql).mockRejectedValue(new Error("offline"));
  render(
    <I18nProvider>
      <RemoteHarness path="/watch/media-alpha?t=20" />
    </I18nProvider>,
  );
  fireEvent.click(screen.getByText("Get link"));
  expect(await screen.findByText(/No public address/)).toBeInTheDocument();
  expect(share).not.toHaveBeenCalled();
});

it("keeps the share dialog inside the fullscreen player", async () => {
  const stage = document.createElement("div");
  document.body.append(stage);
  const original = Object.getOwnPropertyDescriptor(document, "fullscreenElement");
  Object.defineProperty(document, "fullscreenElement", { configurable: true, value: stage });
  try {
    vi.mocked(graphql).mockResolvedValue({
      connectionEndpoints: {
        endpoints: [{ kind: "self-hosted-relay", url: "https://relay.example" }],
      },
    });
    render(
      <I18nProvider>
        <RemoteHarness path="/watch/media-alpha?t=0" />
      </I18nProvider>,
      { container: stage },
    );
    fireEvent.click(screen.getByText("Get link"));
    expect(stage).toContainElement(
      await screen.findByDisplayValue("https://relay.example/web/watch/media-alpha?t=0"),
    );
  } finally {
    if (original) Object.defineProperty(document, "fullscreenElement", original);
    else Reflect.deleteProperty(document, "fullscreenElement");
    stage.remove();
  }
});
