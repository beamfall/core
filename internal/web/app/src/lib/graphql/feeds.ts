// Feed follow, feed home and catalogue operations (CORE-2957, ADR-0238):
// search the plugin's feed directory, follow a public feed with a download
// policy, list followed feeds with their health, refresh one, change its
// policy, and read its catalogue. The feed URL is secret-class: these
// selections never read it back (a search result carries the public address
// the person is about to follow, nothing more).

import { getExpectedProfile, graphql } from "@/lib/api";
import type {
  FeedCategory,
  FeedPreview,
  FeedSearchResult,
  FeedSubscription,
  FeedSuggestionGroup,
  FeedTrendingResult,
  FollowInfo,
  SubscriptionEntry,
  SubscriptionRefreshInfo,
} from "./types";

const FEED_SUBSCRIPTION_FIELDS =
  "id libraryID title followed downloadPolicy downloadLatestN healthStatus lastErrorClass failingSince nextPollAt lastPolledAt entryCount downloadedCount catalogBytes";

const SEARCH_FEEDS_QUERY =
  "query SearchFeeds($query: String!) { searchFeeds(query: $query) { title feedURL artworkURL description } }";
const TRENDING_FEEDS_QUERY =
  "query TrendingFeeds($region: String, $language: String) { trendingFeeds(region: $region, language: $language) { title feedURL artworkURL description source } }";
const FEED_CATEGORIES_QUERY =
  "query FeedCategories($language: String) { feedCategories(language: $language) { id label } }";
const CATEGORY_FEEDS_QUERY =
  "query CategoryFeeds($category: String!, $region: String, $language: String) { categoryFeeds(category: $category, region: $region, language: $language) { title feedURL artworkURL description source } }";
const FOLLOW_SUGGESTIONS_QUERY =
  "query FollowSuggestions($limit: Int) { followSuggestions(limit: $limit) { anchorTitle via items { subscriptionID title artworkURL source } } }";
const FEED_SUBSCRIPTIONS_QUERY = `query FeedSubscriptions($libraryID: String!) { subscriptions(libraryID: $libraryID) { ${FEED_SUBSCRIPTION_FIELDS} } }`;
const FEED_SUBSCRIPTION_IDS_QUERY =
  "query FeedSubscriptionIDs($libraryID: String!) { subscriptions(libraryID: $libraryID) { id } }";
const FOLLOW_FEED_MUTATION = `mutation FollowFeed($feedURL: String!, $libraryID: String, $downloadPolicy: String, $latestN: Int) { followFeed(feedURL: $feedURL, libraryID: $libraryID, downloadPolicy: $downloadPolicy, latestN: $latestN) { ${FEED_SUBSCRIPTION_FIELDS} } }`;
const LEGACY_PREVIEW_FEED_MUTATION =
  "mutation PreviewFeed($feedURL: String!, $libraryID: String, $entryID: String) { previewFeed(feedURL: $feedURL, libraryID: $libraryID, entryID: $entryID) { title mediaID entries { entryID title publishedAt durationSeconds } } }";
const PREVIEW_FEED_MUTATION =
  "mutation PreviewFeed($feedURL: String!, $libraryID: String, $entryID: String) { previewFeed(feedURL: $feedURL, libraryID: $libraryID, entryID: $entryID) { title author description entryCount mediaID entries { entryID title publishedAt durationSeconds } } }";
const REFRESH_SUBSCRIPTION_MUTATION = `mutation RefreshSubscription($id: String!) { refreshSubscription(id: $id) { id title healthStatus lastErrorClass failingSince nextPollAt } }`;
const SET_DOWNLOAD_POLICY_MUTATION = `mutation SetSubscriptionDownloadPolicy($id: String!, $downloadPolicy: String!, $latestN: Int, $confirmEverything: Boolean) { setSubscriptionDownloadPolicy(id: $id, downloadPolicy: $downloadPolicy, latestN: $latestN, confirmEverything: $confirmEverything) { ${FEED_SUBSCRIPTION_FIELDS} } }`;
const SET_FOLLOW_MUTATION =
  "mutation SetFollow($subscriptionID: String!, $on: Boolean!) { setFollow(subscriptionID: $subscriptionID, on: $on) { id title followed newEntryRoute newEntryNotifications } }";
const SET_FOLLOW_NEW_ENTRY_ROUTE_MUTATION =
  "mutation SetFollowNewEntryRoute($subscriptionID: String!, $route: String!) { setFollowNewEntryRoute(subscriptionID: $subscriptionID, route: $route) { id title followed newEntryRoute newEntryNotifications } }";
const SUBSCRIPTION_FOLLOW_QUERY =
  "query SubscriptionFollow($subscriptionID: String!) { subscriptionFollow(subscriptionID: $subscriptionID) { id title followed newEntryRoute newEntryNotifications } }";
const SUBSCRIPTION_ENTRIES_QUERY =
  "query SubscriptionEntries($subscriptionID: String!) { subscriptionEntries(subscriptionID: $subscriptionID) { mediaID title publishedAt feedPosition enclosureLength downloadState availability played } }";
const QUEUE_NEXT_MUTATION =
  'mutation QueueNext($mediaIDs: [String!]!, $expectedProfileID: String) { queueAddMany(mediaIDs: $mediaIDs, placement: "next", expectedProfileID: $expectedProfileID) { currentEntryID } }';
const QUEUE_ADD_POSITION_MUTATION =
  "mutation QueueAddAt($mediaID: String!, $position: Int, $expectedProfileID: String) { queueAdd(mediaID: $mediaID, position: $position, expectedProfileID: $expectedProfileID) { id } }";
const QUEUE_ADD_MANY_END_MUTATION =
  'mutation QueueAddManyEnd($mediaIDs: [String!]!, $expectedProfileID: String) { queueAddMany(mediaIDs: $mediaIDs, placement: "end", expectedProfileID: $expectedProfileID) { currentEntryID entries { id mediaID } } }';

/** Search the activated plugins' feed directories. Adult Profile or manager device. */
export async function searchFeeds(query: string): Promise<FeedSearchResult[]> {
  const data = await graphql<{ searchFeeds: FeedSearchResult[] | null }>(SEARCH_FEEDS_QUERY, {
    query,
  });
  return data.searchFeeds ?? [];
}

/** Popular feeds from the directories the operator enabled (CORE-3554); an
 * empty list when none is. Region and language are two-letter codes taken from
 * the display locale, the only thing the server forwards. */
export async function fetchTrendingFeeds(
  region?: string,
  language?: string,
): Promise<FeedTrendingResult[]> {
  const data = await graphql<{ trendingFeeds: FeedTrendingResult[] | null }>(TRENDING_FEEDS_QUERY, {
    region,
    language,
  });
  return data.trendingFeeds ?? [];
}

/** Directory categories the server can browse (CORE-2966); empty when no
 * directory is configured. Labels follow the two-letter language. */
export async function fetchFeedCategories(language?: string): Promise<FeedCategory[]> {
  const data = await graphql<{ feedCategories: FeedCategory[] | null }>(FEED_CATEGORIES_QUERY, {
    language,
  });
  return data.feedCategories ?? [];
}

/** Feeds in one directory category: the keyed index when the operator added a
 * key, otherwise a directory search for the category. */
export async function fetchCategoryFeeds(
  category: string,
  region?: string,
  language?: string,
): Promise<FeedTrendingResult[]> {
  const data = await graphql<{ categoryFeeds: FeedTrendingResult[] | null }>(CATEGORY_FEEDS_QUERY, {
    category,
    region,
    language,
  });
  return data.categoryFeeds ?? [];
}

/** Feeds already on this server related to ones the Profile follows, grouped
 * by followed feed. Built from on-box data only. */
export async function fetchFollowSuggestions(limit?: number): Promise<FeedSuggestionGroup[]> {
  const data = await graphql<{ followSuggestions: FeedSuggestionGroup[] | null }>(
    FOLLOW_SUGGESTIONS_QUERY,
    { limit },
  );
  return data.followSuggestions ?? [];
}

/** The followed feeds of one Library, with health and catalogue counts. */
export async function fetchFeedSubscriptions(libraryID: string): Promise<FeedSubscription[]> {
  const data = await graphql<{ subscriptions: FeedSubscription[] | null }>(
    FEED_SUBSCRIPTIONS_QUERY,
    { libraryID },
  );
  return data.subscriptions ?? [];
}

/** Whether a Library has any followed feed: the cheap probe behind the
 * library's Following pivot. */
export async function libraryHasFeedSubscriptions(libraryID: string): Promise<boolean> {
  const data = await graphql<{ subscriptions: { id: string }[] | null }>(
    FEED_SUBSCRIPTION_IDS_QUERY,
    { libraryID },
  );
  return (data.subscriptions?.length ?? 0) > 0;
}

/** Follow a public feed. The server defaults the policy to latest. */
export async function followFeed(
  feedURL: string,
  options: { libraryID?: string; downloadPolicy?: string; latestN?: number } = {},
): Promise<FeedSubscription> {
  const data = await graphql<{ followFeed: FeedSubscription }>(FOLLOW_FEED_MUTATION, {
    feedURL,
    libraryID: options.libraryID ?? null,
    downloadPolicy: options.downloadPolicy ?? null,
    latestN: options.latestN ?? null,
  });
  return data.followFeed;
}

/** List a feed's recent entries without following it; with entryID, also get the
 * Media that entry plays as. Nothing is stored in the library (CORE-3672). */
export async function previewFeed(
  feedURL: string,
  options: { libraryID?: string; entryID?: string } = {},
): Promise<FeedPreview> {
  const variables = {
    feedURL,
    libraryID: options.libraryID ?? null,
    entryID: options.entryID ?? null,
  };
  const read = async (query: string) =>
    (await graphql<{ previewFeed: FeedPreview }>(query, variables)).previewFeed;
  // Playback registers a stream. Never repeat this mutation to probe capabilities.
  if (options.entryID) return read(LEGACY_PREVIEW_FEED_MUTATION);
  try {
    return await read(PREVIEW_FEED_MUTATION);
  } catch (error) {
    if (
      !(error instanceof Error) ||
      !/undeclared field "(author|description|entryCount)" selected on "previewfeed"/i.test(
        error.message,
      )
    )
      throw error;
    return read(LEGACY_PREVIEW_FEED_MUTATION);
  }
}

/** Ask for a poll now. The server refuses with THROTTLED inside five minutes
 * of the last one. */
export async function refreshSubscription(id: string): Promise<SubscriptionRefreshInfo> {
  const data = await graphql<{ refreshSubscription: SubscriptionRefreshInfo }>(
    REFRESH_SUBSCRIPTION_MUTATION,
    { id },
  );
  return data.refreshSubscription;
}

/** Change a Subscription's download policy. `everything` needs
 * confirmEverything, sent only after the person saw the catalogue size. */
export async function setSubscriptionDownloadPolicy(
  id: string,
  downloadPolicy: string,
  options: { latestN?: number; confirmEverything?: boolean } = {},
): Promise<FeedSubscription> {
  const data = await graphql<{ setSubscriptionDownloadPolicy: FeedSubscription }>(
    SET_DOWNLOAD_POLICY_MUTATION,
    {
      id,
      downloadPolicy,
      latestN: options.latestN ?? null,
      confirmEverything: options.confirmEverything ?? null,
    },
  );
  return data.setSubscriptionDownloadPolicy;
}

/** A Subscription's catalogue, every entry whether downloaded or not. */
export async function fetchSubscriptionEntries(
  subscriptionID: string,
): Promise<SubscriptionEntry[]> {
  const data = await graphql<{ subscriptionEntries: SubscriptionEntry[] | null }>(
    SUBSCRIPTION_ENTRIES_QUERY,
    { subscriptionID },
  );
  return data.subscriptionEntries ?? [];
}

/** Where new entries of a followed feed go for the calling Profile: new
 * (listed only), queue-end or queue-front (CORE-2958). */
export async function setFollowNewEntryRoute(
  subscriptionID: string,
  route: string,
): Promise<FollowInfo> {
  const data = await graphql<{ setFollowNewEntryRoute: FollowInfo }>(
    SET_FOLLOW_NEW_ENTRY_ROUTE_MUTATION,
    { subscriptionID, route },
  );
  return data.setFollowNewEntryRoute;
}

/** The calling Profile's follow state and new-entry route for one feed it can
 * see; viewer-safe, unlike the manager-only subscriptions list (CORE-2959). */
export async function fetchSubscriptionFollow(subscriptionID: string): Promise<FollowInfo> {
  const data = await graphql<{ subscriptionFollow: FollowInfo }>(SUBSCRIPTION_FOLLOW_QUERY, {
    subscriptionID,
  });
  return data.subscriptionFollow;
}

/** Follow or unfollow an existing Subscription for the calling Profile (CORE-3248). */
export async function setFollow(subscriptionID: string, on: boolean): Promise<FollowInfo> {
  const data = await graphql<{ setFollow: FollowInfo }>(SET_FOLLOW_MUTATION, {
    subscriptionID,
    on,
  });
  return data.setFollow;
}

function resolvedExpectedProfile(expectedProfileID?: string): string | undefined {
  return expectedProfileID ?? getExpectedProfile?.();
}

/** Put one Media right after the current item of the Profile's play queue (CORE-3250, CORE-2845). */
export async function queuePlayNextMedia(
  mediaID: string,
  position?: number,
  expectedProfileID?: string,
  signal?: AbortSignal,
): Promise<void> {
  const profile = resolvedExpectedProfile(expectedProfileID);
  if (position !== undefined) {
    const vars = profile
      ? { mediaID, position, expectedProfileID: profile }
      : { mediaID, position };
    await (signal !== undefined
      ? graphql<{ queueAdd: unknown }>(QUEUE_ADD_POSITION_MUTATION, vars, signal)
      : graphql<{ queueAdd: unknown }>(QUEUE_ADD_POSITION_MUTATION, vars));
    return;
  }
  const vars = profile
    ? { mediaIDs: [mediaID], expectedProfileID: profile }
    : { mediaIDs: [mediaID] };
  await (signal !== undefined
    ? graphql<{ queueAddMany: unknown }>(QUEUE_NEXT_MUTATION, vars, signal)
    : graphql<{ queueAddMany: unknown }>(QUEUE_NEXT_MUTATION, vars));
}

/** Add one Media to the tail (or a specific position) of the Profile's play queue (CORE-2845). */
export async function queueAddMedia(
  mediaID: string,
  position?: number,
  expectedProfileID?: string,
  signal?: AbortSignal,
): Promise<void> {
  const profile = resolvedExpectedProfile(expectedProfileID);
  const variables: Record<string, unknown> = { mediaID };
  if (position !== undefined) variables.position = position;
  if (profile) variables.expectedProfileID = profile;
  await (signal !== undefined
    ? graphql<{ queueAdd: unknown }>(QUEUE_ADD_POSITION_MUTATION, variables, signal)
    : graphql<{ queueAdd: unknown }>(QUEUE_ADD_POSITION_MUTATION, variables));
}

/** Append an ordered batch of Media IDs to the tail of the Profile's play queue (CORE-2845). */
export async function queueAddManyEnd(
  mediaIDs: readonly string[],
  expectedProfileID?: string,
  signal?: AbortSignal,
): Promise<{ currentEntryID?: string | null; entries?: { id: string; mediaID: string }[] }> {
  if (mediaIDs.length === 0) return {};
  const profile = resolvedExpectedProfile(expectedProfileID);
  const variables = profile
    ? { mediaIDs: [...mediaIDs], expectedProfileID: profile }
    : { mediaIDs: [...mediaIDs] };
  const data = await (signal !== undefined
    ? graphql<{
        queueAddMany: {
          currentEntryID?: string | null;
          entries?: { id: string; mediaID: string }[];
        };
      }>(QUEUE_ADD_MANY_END_MUTATION, variables, signal)
    : graphql<{
        queueAddMany: {
          currentEntryID?: string | null;
          entries?: { id: string; mediaID: string }[];
        };
      }>(QUEUE_ADD_MANY_END_MUTATION, variables));
  return data.queueAddMany ?? {};
}
