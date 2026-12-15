import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { expect, userEvent, waitFor, within } from "storybook/test";
import { Button } from "@/components/ui/button";
import { useT } from "@/lib/i18n";
import { STORY_LIBRARIES, STORY_SUBSCRIPTIONS } from "@/storybook/fixtures";
import { createManageMockHandlers } from "@/storybook/mockManageOps";
import { AddFeedDialog } from "./pages/AddFeedDialog";
import { BackupExportPage } from "./pages/BackupExportPage";
import { ConvertPage } from "./pages/ConvertPage";
import { EditFeedDialog } from "./pages/EditFeedDialog";
import { OperationsPage } from "./pages/OperationsPage";
import { ProfilePage } from "./pages/ProfilePage";
import { ProfileSettings } from "./pages/ProfileSettings";
import { SubscriptionsPage } from "./pages/SubscriptionsPage";
import { UploadPage } from "./pages/UploadPage";

const meta: Meta = {
  title: "Manage/Operations & Tools",
  tags: ["autodocs"],
  parameters: {
    register: "manage",
    mockHandlers: createManageMockHandlers(),
  },
  decorators: [
    (Story) => (
      <div className="manage-area mx-auto max-w-5xl space-y-6">
        <Story />
      </div>
    ),
  ],
};

export default meta;

type Story = StoryObj;

export const BackupExportView: Story = {
  render: () => <BackupExportPage />,
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByRole("button", { name: "Show backup key" })).toBeInTheDocument();
    });

    const destInput = canvas.getByLabelText("Destination");
    await userEvent.type(destInput, "/media/backups");
    await userEvent.click(canvas.getByRole("button", { name: "Load history" }));

    await waitFor(() => {
      expect(canvas.getAllByText("bak-20261214").length).toBeGreaterThan(1);
    });

    const rows = canvas.getAllByText("bak-20261214");
    await userEvent.click(rows[rows.length - 1]);
    await waitFor(() => {
      expect(canvas.getByText("/media/backups/bak-20261214/set.bbk")).toBeInTheDocument();
    });

    await userEvent.click(canvas.getByRole("button", { name: "Generate export" }));
    await waitFor(() => {
      expect(canvas.getByText(/beamfall\.export\/v2/)).toBeInTheDocument();
    });
  },
};

export const ConvertQueueView: Story = {
  render: () => <ConvertPage />,
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByText("job-convert-101")).toBeInTheDocument();
      expect(canvas.getByText("job-convert-102")).toBeInTheDocument();
      expect(canvas.getByText("job-convert-103")).toBeInTheDocument();
    });
  },
};

export const OperationsView: Story = {
  render: () => <OperationsPage />,
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByText("Orphaned")).toBeInTheDocument();
      expect(canvas.getAllByText("Lossless Audio").length).toBeGreaterThan(0);
    });
  },
};

export const ProfilePickerView: Story = {
  render: () => <ProfilePage onSwitch={async () => {}} error="" />,
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByRole("button", { name: /Russell/ })).toHaveAttribute(
        "aria-current",
        "true",
      );
      expect(canvas.getByRole("button", { name: /Elena/ })).toBeInTheDocument();
      expect(canvas.getByRole("button", { name: /Living Room Kids/ })).toBeInTheDocument();
    });
  },
};

function ProfileSettingsHarness() {
  const [saving, setSaving] = useState(false);
  return <ProfileSettings saving={saving} setSaving={setSaving} />;
}

export const ProfileSettingsView: Story = {
  render: () => <ProfileSettingsHarness />,
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    const toggle = await canvas.findByRole("button", { name: "Open settings" });
    await userEvent.click(toggle);

    await waitFor(() => {
      expect(canvas.getByLabelText("Profile")).toBeInTheDocument();
      expect(
        canvas.getByLabelText("Preferred subtitle languages for your current profile"),
      ).toHaveValue("en, fr");
    });
  },
};

export const SubscriptionsView: Story = {
  render: () => <SubscriptionsPage />,
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByText("Nordic Tape Dispatches")).toBeInTheDocument();
      expect(canvas.getByText("Orbital Telemetry Dispatch")).toBeInTheDocument();
      expect(canvas.getByText("Household feed settings")).toBeInTheDocument();
      expect(canvas.getByText("Seed from a folder")).toBeInTheDocument();
    });
  },
};

function AddFeedDialogHarness() {
  const t = useT();
  const [open, setOpen] = useState(true);
  const libraries = STORY_LIBRARIES.map((lib) => ({ id: lib.id, title: lib.title }));
  return (
    <div>
      <Button type="button" variant="outline" onClick={() => setOpen(true)}>
        {t("feedsManageAdd")}
      </Button>
      {open && (
        <AddFeedDialog
          libraries={libraries}
          defaultPolicy="latest"
          defaultLatestN={3}
          onClose={() => setOpen(false)}
          onAdded={() => {}}
        />
      )}
    </div>
  );
}

export const AddFeedDialogView: Story = {
  render: () => <AddFeedDialogHarness />,
  play: async () => {
    const body = within(document.body);
    await waitFor(() => {
      expect(body.getByRole("dialog", { name: "Add a feed" })).toBeInTheDocument();
      expect(body.getByLabelText("Feed URL")).toBeInTheDocument();
    });
  },
};

function EditFeedDialogHarness() {
  const t = useT();
  const [open, setOpen] = useState(true);
  return (
    <div>
      <Button type="button" variant="outline" onClick={() => setOpen(true)}>
        {t("feedsManageEdit")}
      </Button>
      {open && (
        <EditFeedDialog
          subscription={STORY_SUBSCRIPTIONS[0]}
          onClose={() => setOpen(false)}
          onSave={async () => true}
        />
      )}
    </div>
  );
}

export const EditFeedDialogView: Story = {
  render: () => <EditFeedDialogHarness />,
  play: async () => {
    const body = within(document.body);
    await waitFor(() => {
      expect(
        body.getByRole("dialog", { name: /Edit.*Nordic Tape Dispatches/ }),
      ).toBeInTheDocument();
      expect(body.getByLabelText("How many")).toBeInTheDocument();
    });
  },
};

export const UploadView: Story = {
  render: () => <UploadPage />,
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByRole("combobox", { name: "Library" })).toBeInTheDocument();
    });

    const fileInput = canvasElement.querySelector('input[type="file"]') as HTMLInputElement | null;
    expect(fileInput).not.toBeNull();
    const demoFile = new File(["beamfall-demo-media"], "The.Meridian.Protocol.2026.2160p.mkv", {
      type: "video/x-matroska",
    });
    await userEvent.upload(fileInput!, demoFile);

    await waitFor(() => {
      expect(
        canvas.getByTestId("upload-row-The.Meridian.Protocol.2026.2160p.mkv"),
      ).toBeInTheDocument();
      expect(
        canvas.getByLabelText("Folder The.Meridian.Protocol.2026.2160p.mkv"),
      ).toBeInTheDocument();
    });
  },
};
