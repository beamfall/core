import type { Meta, StoryObj } from "@storybook/react-vite";
import { PlatformGallery } from "./PlatformGallery";

const meta: Meta<typeof PlatformGallery> = {
  title: "Portal / Platform Gallery",
  component: PlatformGallery,
  tags: ["autodocs"],
};

export default meta;

type Story = StoryObj<typeof PlatformGallery>;

export const AllSurfaces: Story = {
  render: () => <PlatformGallery initialPlatform="all" />,
};

export const WebSurfaces: Story = {
  render: () => <PlatformGallery initialPlatform="web" />,
};

export const AppleSurfaces: Story = {
  render: () => <PlatformGallery initialPlatform="apple" />,
};

export const AndroidSurfaces: Story = {
  render: () => <PlatformGallery initialPlatform="android" />,
};
