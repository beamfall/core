import type { SourceItem } from "@/lib/graphql/types";
import { cardHeading } from "../lib/cardTitles";

export function programmeTitle(item: SourceItem) {
  const { heading } = cardHeading(item, true);
  if (item.mediaClass !== "video" || !item.container?.title.trim() || heading === item.title.trim())
    return { title: item.title };
  return { title: heading + " · " + item.title, heading, subtitle: item.title };
}
