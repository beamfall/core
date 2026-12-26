import type { BatchResultInfo } from "@/lib/graphql";
import type { StringKey } from "@/strings";

/** What an undo could not put back, as one message, or "" when all of it went back. */
export function undoProblems(result: BatchResultInfo, t: (key: StringKey) => string): string {
  if (!result.notRestored?.length) return "";
  const files = result.notRestored.map(({ path, reason }) => `${path} (${reason})`);
  return `${t("undoNotRestored")} ${files.join("; ")}`;
}
