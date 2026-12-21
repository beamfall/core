import type { FeedSuggestionGroup, FeedTrendingResult, SourceItem } from "@/lib/graphql";

const filler = new Set(
  "the and for with from show podcast podcasts episode episodes daily this that about your part live new weekly season official".split(
    " ",
  ),
);
function words(text: string) {
  return new Set(
    (
      text
        .normalize("NFKD")
        .toLowerCase()
        .replace(/\p{M}/gu, "")
        .match(/[\p{L}\p{N}]+/gu) ?? []
    ).filter((word) => word.length >= 3 && !filler.has(word) && !/^\d+$/.test(word)),
  );
}

// Use only visible metadata already available in the viewer. Never turn a
// profile's interests into external directory queries.
export function discoveryPicks(
  chart: FeedTrendingResult[],
  groups: FeedSuggestionGroup[],
  follows: string[],
  history: SourceItem[],
  hidden: (id: string) => boolean,
) {
  const weights = new Map<string, number>();
  const known = new Set<string>();
  const normalize = (title: string) => title.trim().toLowerCase();
  const add = (text: string, weight: number) => {
    for (const word of words(text))
      weights.set(word, Math.min(8, (weights.get(word) ?? 0) + weight));
  };
  for (const title of [...follows, ...groups.map((group) => group.anchorTitle)]) {
    if (known.has(normalize(title))) continue;
    known.add(normalize(title));
    add(title, 4);
  }
  const listened = new Set<string>();
  for (const entry of history) {
    if (entry.locked || entry.mediaClass !== "audio") continue;
    const show = entry.container?.title;
    if (show) {
      known.add(normalize(show));
      listened.add(normalize(show));
      add(show, 3);
    }
    add(entry.title, 1);
  }
  for (const item of chart) if (hidden(item.feedURL)) add(item.title, -6);
  for (const group of groups)
    for (const item of group.items) if (hidden("sub:" + item.subscriptionID)) add(item.title, -6);

  const score = (title: string) => {
    let sum = 0;
    for (const word of words(title)) sum += weights.get(word) ?? 0;
    return sum;
  };
  const ranked = chart
    .filter((item) => !hidden(item.feedURL) && !known.has(normalize(item.title)))
    .map((item) => ({
      item,
      score: score(item.title) * 2 + score(item.description?.slice(0, 300) ?? ""),
    }))
    .filter((entry) => entry.score >= 3)
    .sort((a, b) => b.score - a.score)
    .slice(0, 6)
    .map((entry) => entry.item);
  const related = groups
    .map((group) => ({
      ...group,
      items: group.items
        .filter(
          (item) =>
            !hidden("sub:" + item.subscriptionID) &&
            !known.has(normalize(item.title)) &&
            score(item.title) >= 0,
        )
        .sort((a, b) => score(b.title) - score(a.title)),
      weight:
        (listened.has(normalize(group.anchorTitle)) ? 12 : 0) +
        score(group.anchorTitle) -
        group.items.filter((item) => hidden("sub:" + item.subscriptionID)).length * 4,
    }))
    .filter((group) => group.items.length)
    .sort((a, b) => b.weight - a.weight);
  return { ranked, related };
}
