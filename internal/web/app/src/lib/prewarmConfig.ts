import { getJSON, putJSON } from "./api";

export type PrewarmMode = "off" | "metadata" | "transcode";

export interface PrewarmConfigInfo {
  mode: PrewarmMode;
  pluginModes: Record<string, PrewarmMode>;
  envOverride?: PrewarmMode;
}

export function fetchPrewarmConfig(signal?: AbortSignal): Promise<PrewarmConfigInfo> {
  return getJSON<PrewarmConfigInfo>("/api/console/prewarm-config", signal);
}

export function savePrewarmConfig(
  payload: Pick<PrewarmConfigInfo, "mode" | "pluginModes">,
  signal?: AbortSignal,
): Promise<PrewarmConfigInfo> {
  return putJSON<PrewarmConfigInfo>("/api/console/prewarm-config", payload, signal);
}
