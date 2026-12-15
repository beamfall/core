import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { Route, Routes } from "react-router";
import { expect, userEvent, waitFor, within } from "storybook/test";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { createBackdropSvgDataUri } from "@/storybook/fixtures";
import { PlayOnButton, RemoteMessage, useRemoteReceiver } from "@/storybook/viewerRemoteBridge";
import { AmbientRemotePage } from "./AmbientRemotePage";
import { SlideshowPage } from "./SlideshowPage";

const meta: Meta = {
  title: "Features/Remote, Cast & Slideshow",
  tags: ["autodocs"],
};

export default meta;

type Story = StoryObj;

const CAST_CARD_ART = createBackdropSvgDataUri(
  "The Meridian Protocol",
  "4K HDR10+ · Direct Play",
  "film-meridian",
);

function createAmbientSlideStreamResponse(): Response {
  const encoder = new TextEncoder();
  const payload = JSON.stringify({
    payload: {
      groupID: "grp-ambient-1",
      signal: "transition",
      slides: true,
      item: "photo-lofoten-dawn",
      intervalMS: 600_000,
      presentAtMS: Date.now(),
      paused: false,
      hidden: [],
    },
  });
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      controller.enqueue(encoder.encode(`event: group.sync\ndata: ${payload}\n\n`));
    },
  });
  return new Response(stream, {
    status: 200,
    headers: {
      "Content-Type": "text/event-stream",
      "Cache-Control": "no-cache",
    },
  });
}

export const PlayOnDevicePicker: Story = {
  render: () => (
    <div className="mx-auto flex max-w-3xl flex-col gap-6">
      <div className="relative min-h-[340px] rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-scrim p-6 text-on-scrim">
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div className="flex items-center gap-4">
            <img
              src={CAST_CARD_ART}
              alt="The Meridian Protocol"
              className="h-16 w-28 rounded-[var(--radius-control)] object-cover"
            />
            <div className="space-y-1">
              <h1 className="m-0 text-base font-semibold">The Meridian Protocol</h1>
              <p className="m-0 text-sm text-on-scrim/70">
                Resume at 49:00 on another signed-in device or controlled Player Display.
              </p>
            </div>
          </div>

          <div className="flex items-center gap-2">
            <PlayOnButton
              mediaID="film-meridian"
              title="The Meridian Protocol"
              positionSeconds={2940}
            />
            <PlayOnButton
              mediaID="film-meridian"
              title="The Meridian Protocol"
              positionSeconds={2940}
              iconOnly
            />
          </div>
        </div>
      </div>
    </div>
  ),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    const trigger = canvas.getAllByRole("button", {
      name: /Play The Meridian Protocol on another device/i,
    })[0];
    await userEvent.click(trigger);

    await waitFor(() => {
      expect(canvas.getByText("Living Room Apple TV")).toBeInTheDocument();
      expect(canvas.getByText("Living Room OLED")).toBeInTheDocument();
      expect(canvas.getByText("Studio Reference Monitor")).toBeInTheDocument();
      expect(canvas.getByText("Bedroom Projector")).toBeInTheDocument();
    });
  },
};

export const RemoteReceiverToast: Story = {
  render: () => {
    const remote = useRemoteReceiver("prof-russell");
    const [lastDispatched, setLastDispatched] = useState("Waiting for remote command");
    const [seq, setSeq] = useState(1);

    const dispatchDisplayMessage = (text: string) => {
      const nextId = `evt-story-${seq}`;
      setSeq((n) => n + 1);
      setLastDispatched(`Dispatched "${text}"`);
      remote.onEvent(
        new MessageEvent("session.control", {
          lastEventId: nextId,
          data: JSON.stringify({
            kind: "session.control",
            aggregateID: "my-sess-1",
            occurredAt: new Date().toISOString(),
            payload: {
              command: "display-message",
              text,
            },
          }),
        }),
      );
    };

    return (
      <div className="mx-auto flex max-w-3xl flex-col gap-5">
        <div className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-6">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="space-y-1">
              <h1 className="m-0 text-base font-semibold">Remote Receiver (SSE Control)</h1>
              <p className="m-0 text-sm text-[var(--text-muted)]">
                Receives <code>session.control</code> events targeted to the current session.
              </p>
            </div>
            <Badge variant="secondary" role="status">
              {lastDispatched}
            </Badge>
          </div>

          <div className="mt-4 flex flex-wrap gap-2">
            <Button
              size="sm"
              onClick={() => dispatchDisplayMessage("Dinner is ready — pausing in 2 minutes")}
            >
              Simulate remote toast
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() =>
                dispatchDisplayMessage("Switched Living Room OLED to Ambient Slideshow")
              }
            >
              Send Ambient notice
            </Button>
          </div>
        </div>

        <div className="relative min-h-[140px] overflow-hidden rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-scrim p-6 text-on-scrim [transform:translateZ(0)]">
          <p className="m-0 text-sm text-on-scrim/70">
            Viewer Stage Overlay (RemoteMessage renders when a peer device sends a notice)
          </p>
          <RemoteMessage message={remote.message} onDismiss={remote.dismissMessage} />
        </div>
      </div>
    );
  },
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await userEvent.click(canvas.getByRole("button", { name: "Simulate remote toast" }));
    await waitFor(() => {
      expect(canvas.getByText("Dinner is ready — pausing in 2 minutes")).toBeInTheDocument();
    });
  },
};

export const AmbientRemoteControl: Story = {
  parameters: {
    initialEntries: ["/ambient-remote"],
    mockHandlers: {
      "/api/events": () => createAmbientSlideStreamResponse(),
    },
  },
  render: () => (
    <div className="mx-auto max-w-lg rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
      <Routes>
        <Route path="/ambient-remote" element={<AmbientRemotePage />} />
        <Route path="/view/*" element={<p role="status">Opened photo in viewer</p>} />
      </Routes>
    </div>
  ),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByText("Lofoten Harbour at Dawn")).toBeInTheDocument();
    });

    const skipButton = canvas.getByRole("button", { name: "Skip" });
    await userEvent.click(skipButton);
    await waitFor(() => {
      expect(skipButton).toBeEnabled();
    });
  },
};

export const AmbientRemoteWaiting: Story = {
  parameters: {
    initialEntries: ["/ambient-remote"],
  },
  render: () => (
    <div className="mx-auto max-w-lg rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
      <Routes>
        <Route path="/ambient-remote" element={<AmbientRemotePage />} />
      </Routes>
    </div>
  ),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(
        canvas.getByText("Start a slideshow on a TV in an Ambient Group and it appears here."),
      ).toBeInTheDocument();
    });
  },
};

export const SlideshowPhotoStage: Story = {
  parameters: {
    register: "cinema",
    initialEntries: ["/slideshow?source=all-items&library=lib-photos"],
  },
  render: () => (
    <div className="relative h-[680px] overflow-hidden rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-scrim [transform:translateZ(0)]">
      <Routes>
        <Route path="/slideshow" element={<SlideshowPage />} />
        <Route path="*" element={<p role="status">Closed slideshow</p>} />
      </Routes>
    </div>
  ),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByRole("img", { name: "Lofoten Harbour at Dawn" })).toBeInTheDocument();
      expect(canvas.getByText("Reine, Lofoten Islands")).toBeInTheDocument();
    });

    const nextButton = canvas.getByRole("button", { name: "Next slide" });
    await userEvent.click(nextButton);

    await waitFor(() => {
      expect(canvas.getByRole("img", { name: "Bergen Rain Reflections" })).toBeInTheDocument();
      expect(canvas.getByRole("img", { name: "Timber Pier Study" })).toBeInTheDocument();
    });
  },
};

export const SlideshowSetupDialog: Story = {
  parameters: {
    register: "cinema",
    initialEntries: ["/slideshow"],
  },
  render: () => (
    <div className="relative h-[760px] overflow-hidden rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-scrim [transform:translateZ(0)]">
      <Routes>
        <Route path="/slideshow" element={<SlideshowPage />} />
        <Route path="*" element={<p role="status">Closed slideshow</p>} />
      </Routes>
    </div>
  ),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByRole("dialog", { name: "Slideshow settings" })).toBeInTheDocument();
    });
  },
};
