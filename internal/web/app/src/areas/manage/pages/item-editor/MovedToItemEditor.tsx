import { Navigate, useLocation, useSearchParams } from "react-router";
import { type ItemEditorTab, itemEditorPath } from "./paths";

// Pages that are now tabs of the Edit item page (CORE-5036), by old address.
export const MOVED_TO_ITEM_EDITOR: { path: string; tab: ItemEditorTab }[] = [
  { path: "artwork", tab: "artwork" },
  { path: "curation", tab: "versions" },
  { path: "entities", tab: "lookup" },
  { path: "field-locks", tab: "field-locks" },
  { path: "markers", tab: "markers" },
];

// The address of a page that is now a tab. It opens that tab with
// the item the old address named: ?media= on Markers, and ?open= with ?as= on
// Versions & links. The other pages never kept their item in the address.
export function MovedToItemEditor({ tab }: { tab: ItemEditorTab }) {
  const [params] = useSearchParams();
  const { hash } = useLocation();
  const id = (params.get("open") ?? params.get("media") ?? "").trim();
  const as = params.get("as") === "entity" ? "entity" : "media";
  return <Navigate to={`${itemEditorPath(id, tab, as)}${hash}`} replace />;
}
