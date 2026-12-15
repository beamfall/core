import type { Meta, StoryObj } from "@storybook/react-vite";
import { RequestsView } from "@/areas/viewer/pages/RequestsPage";
import type { LibraryRequestInfo, LibraryRequestSearchResult } from "@/lib/libraryRequests";
import { createPosterSvgDataUri } from "@/storybook/fixtures";
import type { StoryMockHandler } from "@/storybook/mockApi";

const MATRIX_POSTER = createPosterSvgDataUri("The Matrix", "Film · 1999", "req-matrix");
const SEVERANCE_POSTER = createPosterSvgDataUri("Severance", "TV · 2022", "req-severance");
const DUNE_POSTER = createPosterSvgDataUri("Dune: Part Two", "Film · 2024", "req-dune");

const SAMPLE_REQUESTS: LibraryRequestInfo[] = [
  {
    id: "libreq-1",
    profileID: "profile-alex",
    profileName: "Alex",
    mediaType: "movie",
    externalID: "603",
    title: "The Matrix",
    year: 1999,
    posterURL: MATRIX_POSTER,
    overview: "A computer hacker learns about the true nature of reality.",
    seasons: [],
    status: "pending",
    inLibrary: false,
    createdAt: "2026-12-15T10:00:00Z",
    updatedAt: "2026-12-15T10:00:00Z",
  },
  {
    id: "libreq-2",
    profileID: "profile-sam",
    profileName: "Sam",
    mediaType: "tv",
    externalID: "95396",
    title: "Severance",
    year: 2022,
    posterURL: SEVERANCE_POSTER,
    overview: "Employees undergo a surgical procedure to separate work and personal memories.",
    seasons: [1, 2],
    status: "available",
    inLibrary: true,
    localEntityID: "show-severance",
    createdAt: "2026-12-14T16:30:00Z",
    updatedAt: "2026-12-15T08:00:00Z",
  },
];

const SAMPLE_SEARCH_RESULTS: LibraryRequestSearchResult[] = [
  {
    tmdbID: 693134,
    mediaType: "movie",
    externalID: "693134",
    title: "Dune: Part Two",
    year: 2024,
    posterURL: DUNE_POSTER,
    overview: "Paul Atreides unites with Chani and the Fremen while seeking revenge.",
    inLibrary: false,
  },
  {
    tmdbID: 603,
    mediaType: "movie",
    externalID: "603",
    title: "The Matrix",
    year: 1999,
    posterURL: MATRIX_POSTER,
    overview: "A computer hacker learns about the true nature of reality.",
    inLibrary: false,
    requestID: "libreq-1",
    requestStatus: "pending",
  },
  {
    tmdbID: 95396,
    mediaType: "tv",
    externalID: "95396",
    title: "Severance",
    year: 2022,
    posterURL: SEVERANCE_POSTER,
    overview: "Employees undergo a surgical procedure to separate work and personal memories.",
    inLibrary: true,
    localEntityID: "show-severance",
    requestID: "libreq-2",
    requestStatus: "available",
  },
];

function createRequestHandlers(options: {
  enabled: boolean;
  searchSupported: boolean;
}): Record<string, StoryMockHandler> {
  let requests = [...SAMPLE_REQUESTS];
  return {
    "/api/library-requests/status": () => ({
      enabled: options.enabled,
      searchSupported: options.searchSupported,
    }),
    "/api/library-requests": ({ method, body }) => {
      if (method === "GET") {
        return { requests };
      }
      if (method === "POST") {
        const input = (body ?? {}) as Record<string, unknown>;
        const created: LibraryRequestInfo = {
          id: `libreq-${requests.length + 1}`,
          profileID: "profile-alex",
          profileName: "Alex",
          mediaType: input.mediaType === "tv" ? "tv" : "movie",
          externalID: String(input.externalID ?? "0"),
          title: String(input.title ?? "Untitled"),
          year: Number(input.year ?? 0),
          posterURL: String(input.posterURL ?? ""),
          overview: String(input.overview ?? ""),
          seasons: [],
          status: "pending",
          inLibrary: false,
          createdAt: "2026-12-15T12:00:00Z",
          updatedAt: "2026-12-15T12:00:00Z",
        };
        requests = [created, ...requests];
        return { request: created, created: true };
      }
      return undefined;
    },
    "/api/library-requests/search": () => ({
      results: SAMPLE_SEARCH_RESULTS,
    }),
    "*": ({ url, method }) => {
      if (method === "DELETE" && url.includes("/api/library-requests/")) {
        const id = url.split("/api/library-requests/")[1] ?? "";
        requests = requests.filter((r) => r.id !== id);
        return { deleted: true };
      }
      return undefined;
    },
  };
}

const meta: Meta<typeof RequestsView> = {
  title: "Viewer/Library Requests",
  component: RequestsView,
  tags: ["autodocs"],
  parameters: {
    register: "viewer",
    initialEntries: ["/requests?q=dune"],
    mockHandlers: createRequestHandlers({ enabled: true, searchSupported: true }),
  },
};

export default meta;

type Story = StoryObj<typeof RequestsView>;

export const SearchAndRequests: Story = {};

export const ManualQueueOnly: Story = {
  parameters: {
    initialEntries: ["/requests"],
    mockHandlers: createRequestHandlers({ enabled: true, searchSupported: false }),
  },
};

export const DisabledState: Story = {
  parameters: {
    initialEntries: ["/requests"],
    mockHandlers: createRequestHandlers({ enabled: false, searchSupported: false }),
  },
};
