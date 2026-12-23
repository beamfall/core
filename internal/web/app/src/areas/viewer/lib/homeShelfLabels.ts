// Labels shared by the Customize Home editor, its Add shelf dialog and the shelf inspector.
export const HOME_FEEDS = [
  { kind: "continue-watching", label: "homeStudioFeedContinueWatching" },
  { kind: "next-up", label: "homeStudioFeedUpNext" },
  { kind: "continue-listening", label: "homeStudioFeedContinueListening" },
  { kind: "watchlist", label: "homeStudioFeedWatchlist" },
  { kind: "recently-added", label: "homeStudioFeedRecentlyAdded" },
  { kind: "most-played", label: "homeStudioFeedMostPlayed" },
  { kind: "favorites", label: "homeStudioFeedFavorites" },
  { kind: "random", label: "homeStudioFeedRandom" },
] as const;

export const HOME_SORTS = [
  { value: "added", label: "homeStudioSortAdded" },
  { value: "title", label: "homeStudioSortTitle" },
  { value: "year", label: "homeStudioSortYear" },
  { value: "rating", label: "homeStudioSortRating" },
  { value: "playCount", label: "homeStudioSortPlayCount" },
  { value: "lastPlayed", label: "homeStudioSortLastPlayed" },
  { value: "duration", label: "homeStudioSortDuration" },
  { value: "random", label: "homeStudioSortRandom" },
] as const;
