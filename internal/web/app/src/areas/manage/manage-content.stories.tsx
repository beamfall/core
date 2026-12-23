import type { Meta, StoryObj } from "@storybook/react-vite";
import { Route, Routes } from "react-router";
import { expect, userEvent, waitFor, within } from "storybook/test";
import { createManageMockHandlers } from "@/storybook/mockManageOps";
import { CollectionsPage } from "./pages/CollectionsPage";
import { ItemEditorPage } from "./pages/item-editor/ItemEditorPage";
import { SongbookPage } from "./pages/SongbookPage";
import { TagsPage } from "./pages/TagsPage";
import { TrashPage } from "./pages/TrashPage";

const meta: Meta = {
  title: "Manage/Content & Metadata",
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

// The item and the tab live in the address, so each tab is its own story.
function itemEditorStory(address: string): Story {
  return {
    parameters: { initialEntries: [address] },
    render: () => (
      <Routes>
        <Route path="/manage/items" element={<ItemEditorPage />} />
        <Route path="/manage/items/:mediaID/:tab?" element={<ItemEditorPage />} />
      </Routes>
    ),
  };
}

export const ArtworkCandidatesView: Story = {
  ...itemEditorStory("/manage/items/film-meridian/artwork"),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByText("Poster")).toBeInTheDocument();
      expect(canvas.getByText("Backdrop")).toBeInTheDocument();
      expect(canvas.getByText("Thumbnail")).toBeInTheDocument();
    });

    const pinButtons = canvas.getAllByRole("button", { name: "Pin" });
    expect(pinButtons.length).toBeGreaterThan(0);
    await userEvent.click(pinButtons[0]);
  },
};

export const CollectionsView: Story = {
  render: () => <CollectionsPage />,
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    const collectionLink = await canvas.findByRole("button", { name: "Arctic & Orbital Cinema" });
    await userEvent.click(collectionLink);

    await waitFor(() => {
      expect(canvas.getByText(/Members/)).toBeInTheDocument();
      expect(canvas.getByRole("link", { name: /film-meridian/i })).toBeInTheDocument();
    });

    const smartTab = canvas.getByRole("tab", { name: "Smart" });
    await userEvent.click(smartTab);
    await waitFor(() => {
      expect(canvas.getByText("4K HDR Cinema")).toBeInTheDocument();
    });

    await userEvent.click(canvas.getByRole("tab", { name: "Collections" }));
    await waitFor(() => {
      expect(canvas.getByRole("button", { name: "Arctic & Orbital Cinema" })).toBeInTheDocument();
    });
  },
};

export const CurationView: Story = {
  ...itemEditorStory("/manage/items/film-meridian/versions"),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByRole("heading", { name: "The Meridian Protocol" })).toBeInTheDocument();
      expect(canvas.getByText("2160p HDR10+")).toBeInTheDocument();
      expect(canvas.getByText("The Meridian Protocol (Director's Workprint)")).toBeInTheDocument();
    });
  },
};

export const EntityLookupView: Story = {
  ...itemEditorStory("/manage/items/show-northern-array/lookup?as=entity"),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getAllByRole("heading", { name: "Northern Array" })).not.toHaveLength(0);
      expect(canvas.getByRole("button", { name: "show-northern-array" })).toBeInTheDocument();
    });
  },
};

export const FieldLocksView: Story = {
  ...itemEditorStory("/manage/items/film-meridian/field-locks"),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getAllByText("The Meridian Protocol").length).toBeGreaterThan(0);
      expect(canvas.getAllByText("Locked").length).toBeGreaterThan(0);
    });
  },
};

export const ItemMetadataView: Story = {
  ...itemEditorStory("/manage/items/film-meridian"),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getAllByDisplayValue("The Meridian Protocol").length).toBeGreaterThan(0);
      expect(canvas.getByText(/Meridian Saga/)).toBeInTheDocument();
    });
  },
};

export const MarkersView: Story = {
  ...itemEditorStory("/manage/items/film-meridian/markers"),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByText("Cold Open: Svalbard Listening Post")).toBeInTheDocument();
      expect(canvas.getByText("Opening Titles")).toBeInTheDocument();
      expect(canvas.getByText("Previously on Meridian (Draft Recap)")).toBeInTheDocument();
    });
  },
};

export const SongbookView: Story = {
  render: () => <SongbookPage />,
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByDisplayValue("Sodium Lamps")).toBeInTheDocument();
      expect(canvas.getByDisplayValue("Amber Wave")).toBeInTheDocument();
    });

    const missingToggle = canvas.getByRole("checkbox", { name: "Only songs missing a .cdg" });
    await userEvent.click(missingToggle);
    await waitFor(() => {
      expect(canvas.queryByDisplayValue("Amber Wave")).toBeNull();
      expect(canvas.getByDisplayValue("Bergen Night Ferry")).toBeInTheDocument();
    });
    await userEvent.click(missingToggle);
  },
};

export const TagsView: Story = {
  render: () => <TagsPage />,
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByText("Mastering & Format")).toBeInTheDocument();
      expect(canvas.getByText("4K HDR10+")).toBeInTheDocument();
      expect(canvas.getByText("Festival Selection")).toBeInTheDocument();
    });

    const targetInput = canvas.getByLabelText("Item to tag");
    await userEvent.type(targetInput, "film-meridian{Enter}");
    await waitFor(() => {
      expect(canvas.getByRole("button", { name: /Unassign.*4K HDR10\+/i })).toBeInTheDocument();
    });
  },
};

export const TrashView: Story = {
  render: () => <TrashPage />,
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByText("The Meridian Protocol (Cam Workprint)")).toBeInTheDocument();
      expect(canvas.getByRole("link", { name: "Harbor of Glass" })).toBeInTheDocument();
    });
  },
};
