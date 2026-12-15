/**
 * Storybook-only bridge exposing Viewer remote/cast components to
 * `src/areas/slideshow/slideshow-and-remote.stories.tsx` without introducing a
 * direct cross-area import under `src/areas/`.
 */
export { PlayOnButton } from "@/areas/viewer/remote/PlayOnButton";
export { RemoteMessage, useRemoteReceiver } from "@/areas/viewer/remote/RemoteReceiver";
