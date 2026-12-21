import { Pencil, Share2 } from "lucide-react";
import { useState } from "react";
import { Navigate, useParams } from "react-router";
import { AppShell } from "@/components/chrome/AppShell";
import { useExperienceLens } from "@/components/chrome/experienceLens";
import { WorkspaceHeading } from "@/components/layout/WorkspaceHeading";
import { Button } from "@/components/ui/button";
import { ActionTooltip } from "@/components/ui/tooltip";
import { displayString } from "@/lib/display";
import type { NavigationNode, Section } from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { requestManifestRefresh } from "@/lib/manifestRefresh";
import { findNodeBySlug, HOME_NODE_ID, nodePath, nodeSlug } from "@/lib/nodePath";
import { useSession } from "@/lib/session";
import { HomeEditor } from "../components/HomeEditor";
import { HomeFocusSwitcher } from "../components/HomeFocusSwitcher";
import { HomeMediaViewControl } from "../components/HomeMediaViewControl";
import { SectionSkeleton } from "../components/HydratedSection";
import { KaraokeLibraryView } from "../components/KaraokeLibraryView";
import { LayoutView } from "../components/LayoutView";
import { LibraryHeader } from "../components/LibraryPivots";
import { PosterSizeControl } from "../components/PosterSizeControl";
import type { SeeAllTarget } from "../components/SectionView";
import { SmartStationsShelf } from "../components/SmartStationsShelf";
import { ViewerActions } from "../components/ViewerActions";
import { isKaraokeLibrary } from "../lib/karaoke";
import { libraryOffersStations } from "../lib/radio";
import { type HomeLibrarySeeAllState, seeAllTargetFor } from "../lib/seeall";
import { LiveTvView } from "../live/LiveTvView";
import { isLiveLibrary } from "../live/liveGuide";
import { useRemoteShare } from "../player/useShareLink";

// Browse view, ported from the vanilla renderNavigation / selectEntry /
// renderLayout (app.js). Resolves a NavigationNode to its Layout and renders it
// scoped to the node's libraryID. The root ("/") binds to the first layout
// NavigationNode; "/n/:nodeId" binds to a named one.
// Only the "layout" view type is renderable. A "/n/:nodeId" that names no
// layout node (the manifest's "ambient" entry, which carries no Layout, or a
// library that is gone or hidden from this Profile) redirects to Home rather
// than drawing Home's shelves under another node's address.
export function BrowsePage() {
  const t = useT();
  const libraryShare = useRemoteShare(t("brand"));
  const displayLocale = useDisplayLocale();
  const { nodeId } = useParams();
  const { manifest, loading } = useSession();
  const { showModePill, plugins } = useExperienceLens();
  const [editingHome, setEditingHome] = useState(false);
  // The node whose Layout settled with nothing in it: an empty Library offers
  // no pivots into empty views (CORE-2322).
  const [emptyNode, setEmptyNode] = useState<string | null>(null);

  if (loading && !manifest) {
    return (
      <AppShell actions={<ViewerActions />}>
        <div aria-busy="true" className="flex flex-col gap-10">
          <span className="sr-only">{t("loading")}</span>
          <SectionSkeleton hero />
          <SectionSkeleton hero={false} />
        </div>
      </AppShell>
    );
  }

  const layoutNodes: NavigationNode[] = (manifest?.navigation || []).filter(
    (entry) => entry.view === "layout",
  );
  const landingNode = layoutNodes[0];
  const node = nodeId === undefined ? landingNode : findNodeBySlug(layoutNodes, nodeId);
  if (!node && landingNode) {
    return <Navigate to="/" replace />;
  }
  // An old link names the node by its raw ID; move it to the readable address
  // (CORE-2322).
  if (nodeId !== undefined && node && nodeId !== nodeSlug(node.id, node.libraryID)) {
    return <Navigate to={nodePath(node.id, "", node.libraryID)} replace />;
  }
  const home = node?.id === HOME_NODE_ID;
  const layout = (manifest?.layouts || []).find((l) => l.id === node?.layoutID) || null;
  const libraryID = node?.libraryID || "";
  // A karaoke Library's own address is its Songbook (CORE-3362), not a hub.
  const karaoke = isKaraokeLibrary(manifest, libraryID);
  // A live Library's own address is its lineup and guide (ADR-0244 D5, CORE-3778).
  const live = !karaoke && isLiveLibrary(manifest, plugins, libraryID);

  function buildSeeAll(section: Section, homeShelfLibraryID?: string): SeeAllTarget {
    if (home && homeShelfLibraryID) {
      const state: HomeLibrarySeeAllState = { libraryID: homeShelfLibraryID };
      return { href: `/seeall/${encodeURIComponent(section.id)}`, state };
    }
    return seeAllTargetFor({
      section,
      libraryID,
      entityID: "",
      returnTo: nodeId === undefined || !node ? "/" : nodePath(node.id, "", node.libraryID),
      home,
    });
  }

  return (
    <AppShell actions={<ViewerActions />}>
      {libraryShare.node}
      {node && libraryID ? (
        // A Library node leads with its name and the pivots between its views
        // (CORE-2437): these hubs are the Recommended pivot. An empty Library
        // offers no way into empty views (CORE-2322). Its shelves follow the
        // poster size, so the Library pivot's size control is here too (CORE-2893).
        <div className="pb-6">
          <LibraryHeader
            nodeID={node.id}
            libraryID={libraryID}
            heading={displayString(node.title, displayLocale)}
            aside={
              <>
                <ActionTooltip label={t("shareLibraryLink")}>
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    aria-label={t("shareLibraryLink")}
                    onClick={() => libraryShare.open(nodePath(node.id, "", libraryID))}
                  >
                    <Share2 aria-hidden />
                  </Button>
                </ActionTooltip>
                {!karaoke && !live && emptyNode !== node.id && (
                  <PosterSizeControl className="ml-auto" />
                )}
              </>
            }
            pivots={!live && (karaoke || emptyNode !== node.id)}
          />
        </div>
      ) : home && !editingHome ? null : (
        <h1 className="sr-only">{node ? displayString(node.title, displayLocale) : t("brand")}</h1>
      )}
      {home && !editingHome && (
        // Each Profile orders and hides its own Home shelves (CORE-1972).
        <div className="pb-5">
          <WorkspaceHeading
            compact
            title={displayString(node.title, displayLocale)}
            actions={
              <>
                {!showModePill && (
                  <HomeMediaViewControl
                    key={`media:${manifest?.profileID}`}
                    view={layout?.focus?.mediaView ?? "all"}
                  />
                )}
                {layout?.focus && layout.focus.modes.length > 0 && (
                  <HomeFocusSwitcher key={manifest?.profileID} focus={layout.focus} />
                )}
                <ActionTooltip label={t("homeEdit")}>
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    aria-label={t("homeEdit")}
                    title={t("homeEdit")}
                    onClick={() => setEditingHome(true)}
                  >
                    <Pencil aria-hidden />
                  </Button>
                </ActionTooltip>
              </>
            }
          />
        </div>
      )}
      {home && editingHome ? (
        <HomeEditor onSaved={requestManifestRefresh} onClose={() => setEditingHome(false)} />
      ) : karaoke ? (
        <KaraokeLibraryView libraryID={libraryID} />
      ) : live ? (
        <LiveTvView libraryID={libraryID} />
      ) : (
        <>
          {node &&
            libraryID &&
            emptyNode !== node.id &&
            libraryOffersStations(manifest, plugins, libraryID) && (
              <SmartStationsShelf libraryID={libraryID} />
            )}
          <LayoutView
            layout={layout}
            libraryID={libraryID}
            home={home}
            buildSeeAll={buildSeeAll}
            navigationID={node?.id || HOME_NODE_ID}
            onEmptyChange={(empty) => {
              const id = node?.id ?? null;
              setEmptyNode((current) => (empty ? id : current === id ? null : current));
            }}
          />
        </>
      )}
    </AppShell>
  );
}
