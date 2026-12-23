import type { Meta, StoryObj } from "@storybook/react-vite";
import { Library } from "lucide-react";
import { Route, Routes } from "react-router";
import { expect, userEvent, within } from "storybook/test";
import { LiveSessions } from "@/areas/console/sections/Dashboard";
import { LibrariesPage } from "@/areas/manage/pages/LibrariesPage";
import { PluginSurfaceRenderer } from "@/areas/viewer/components/PluginSurfaceRenderer";
import { ViewerActions } from "@/areas/viewer/components/ViewerActions";
import { BrowsePage } from "@/areas/viewer/pages/BrowsePage";
import { PluginSurfacePage } from "@/areas/viewer/pages/PluginSurfacePage";
import { IconHeading } from "@/components/beamfall/workbench";
import { AppShell, ShellProvidedContext } from "@/components/chrome/AppShell";
import { ExperienceLensProvider } from "@/components/chrome/experienceLens";
import { PageContainer } from "@/components/layout";
import { WorkspaceHeading } from "@/components/layout/WorkspaceHeading";
import { RegisterProvider } from "@/lib/register";
import { STORY_PLUGIN_SURFACES } from "./fixtures";

export default {
  title: "Overview/Workspace",
  parameters: { layout: "fullscreen" },
} satisfies Meta;
type Story = StoryObj;

export const Home: Story = {
  render: () => (
    <RegisterProvider>
      <ExperienceLensProvider initialPlugins={[]}>
        <div className="-m-6">
          <AppShell actions={<ViewerActions />}>
            <ShellProvidedContext.Provider value={true}>
              <Routes>
                <Route path="/plugin/:pluginID/:surfaceID" element={<PluginSurfacePage />} />
                <Route path="/n/:nodeId" element={<BrowsePage />} />
                <Route path="*" element={<BrowsePage />} />
              </Routes>
            </ShellProvidedContext.Provider>
          </AppShell>
        </div>
      </ExperienceLensProvider>
    </RegisterProvider>
  ),
};
export const Libraries: Story = {
  globals: { register: "manage" },
  render: () => (
    <div className="manage-area">
      <IconHeading icon={Library} title="Libraries" />
      <LibrariesPage renameEnabled={false} />
    </div>
  ),
};
export const Activity: Story = {
  globals: { register: "console" },
  render: () => (
    <div className="console-area">
      <PageContainer>
        <WorkspaceHeading title="Activity" />
        <LiveSessions />
      </PageContainer>
    </div>
  ),
};

const workflow = STORY_PLUGIN_SURFACES.find(
  (s) => s.placement === "workflow" && !s.adminOnly && s.healthy,
);
if (!workflow) throw new Error("Workspace stories require an available workflow fixture");
export const PluginPage: Story = {
  ...Home,
  parameters: { initialEntries: [`/plugin/${workflow.pluginID}/${workflow.surfaceID}`] },
};
export const Plugin: Story = {
  render: () => (
    <PageContainer width="medium">
      <WorkspaceHeading title="Plugins" />
      <PluginSurfaceRenderer surface={workflow} query="" />
    </PageContainer>
  ),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await expect(canvas.getByRole("heading", { name: "Plugins" })).toBeVisible();
    await expect(canvas.getByRole("region", { name: /Discovery/i })).toBeVisible();
  },
};
export const Phone: Story = {
  ...Plugin,
  globals: { viewport: { value: "phone", isRotated: false }, theme: "light" },
};

export const KeyboardWorkflow: Story = {
  ...Plugin,
  globals: { dataState: "populated" },
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    const sync = await canvas.findByRole("button", { name: "Sync Catalog Now" });
    sync.focus();
    await userEvent.keyboard("{Enter}");
    const dismiss = await canvas.findByRole("button", { name: "Cancel" });
    await expect(dismiss).toHaveFocus();
    await expect(dismiss).toHaveAccessibleDescription(/immediate metadata sync/);
    await userEvent.keyboard("{Enter}");
    await expect(sync).toHaveFocus();
    const note = await canvas.findByRole("button", { name: "Pin Note" });
    note.focus();
    await userEvent.keyboard("{Enter}");
    const field = await canvas.findByRole("textbox", { name: /Editorial note/ });
    await expect(field).toHaveFocus();
    const cancel = canvas.getByRole("button", { name: "Cancel" });
    await userEvent.tab();
    await userEvent.tab();
    await expect(cancel).toHaveFocus();
    await userEvent.keyboard("{Enter}");
    await expect(field).not.toBeInTheDocument();
    await expect(canvas.getByRole("button", { name: "Pin Note" })).toHaveFocus();
  },
};
