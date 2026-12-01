import { lazyRoute } from "@/lib/lazyRoute";

// The live player pulls in hls.js, so it stays a separate chunk like the
// on-demand player (CORE-3778).
export const LazyLivePlayerPage = lazyRoute(() =>
  import("./LivePlayerPage").then((m) => ({ default: m.LivePlayerPage })),
);
