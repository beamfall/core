import { useCallback, useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { EntityPicker } from "@/components/beamfall/EntityPicker";
import {
  EmptyLine,
  ErrorLine,
  ManageSection,
  ManageTable,
  StatusBadge,
  TableSkeletonRows,
} from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { fetchEntity } from "@/lib/graphql";
import type { EntityInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { itemEditorPath } from "./paths";

function humanizeField(name: string): string {
  return name.replace(/([a-z])([A-Z])/g, "$1 $2");
}

interface LookupPanelProps {
  // The chosen subject when it is an Entity, which the panel then shows. Empty
  // for a Media item or no item.
  entityID: string;
  // Shows a search of the panel's own, so an Entity can be looked up by name or
  // raw ID while a Media item stays chosen.
  search: boolean;
}

// Lookup tab (ADR-0007 §3): open an Entity by ID and review its declared
// fields (server-stringified values — generic, plugin-named, never domain
// schema). `kind` is a plugin display discriminant.
export function LookupPanel({ entityID: chosenID, search }: LookupPanelProps) {
  const t = useT();
  const [entityID, setEntityID] = useState(chosenID);
  const [entity, setEntity] = useState<EntityInfo | null>(null);
  const [loaded, setLoaded] = useState(false);
  const [loading, setLoading] = useState(false);
  const [copied, setCopied] = useState(false);
  const [error, setError] = useState("");
  // Only the newest load may land, so a slow earlier pick cannot replace it.
  const loadSeq = useRef(0);
  const copyTimerRef = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(copyTimerRef.current), []);

  const onLoad = useCallback(
    async (id: string) => {
      const seq = ++loadSeq.current;
      setError("");
      setCopied(false);
      setEntityID(id);
      setLoading(Boolean(id));
      if (!id) {
        setEntity(null);
        setLoaded(false);
        return;
      }
      try {
        const result = await fetchEntity(id);
        if (seq !== loadSeq.current) return;
        setEntity(result);
        setLoaded(true);
      } catch (err) {
        if (seq !== loadSeq.current) return;
        setEntity(null);
        setLoaded(false);
        setError(err instanceof Error && err.message ? err.message : t("curationUnavailable"));
      } finally {
        if (seq === loadSeq.current) setLoading(false);
      }
    },
    [t],
  );

  useEffect(() => {
    void onLoad(chosenID);
    return () => {
      loadSeq.current++;
    };
  }, [chosenID, onLoad]);

  return (
    <ManageSection>
      {search && (
        <div className="mb-4 min-w-0 space-y-1">
          <Label htmlFor="entity-id">{t("tagTargetEntity")}</Label>
          <EntityPicker
            id="entity-id"
            kind="entity"
            value={entityID}
            onChange={(id) => void onLoad(id.trim())}
          />
        </div>
      )}

      {loading ? (
        <ManageTable>
          <TableBody>
            <TableSkeletonRows columns={2} rows={3} />
          </TableBody>
        </ManageTable>
      ) : !loaded ? (
        !error && <EmptyLine message={t("manageSelectEntityPrompt")} />
      ) : !entity ? (
        <EmptyLine message={t("curationNotFound")} />
      ) : (
        <div className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex min-w-0 flex-wrap items-center gap-2">
              <h3 className="break-words text-sm font-semibold text-[var(--text-primary)]">
                {entity.title}
              </h3>
              <StatusBadge state="neutral">{entity.kind}</StatusBadge>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => {
                  void navigator.clipboard
                    ?.writeText(entity.id)
                    .then(() => {
                      setCopied(true);
                      window.clearTimeout(copyTimerRef.current);
                      copyTimerRef.current = window.setTimeout(() => setCopied(false), 2000);
                    })
                    .catch(() => {});
                }}
              >
                {copied ? t("backupKeyCopied") : entity.id}
              </Button>
              <Button asChild variant="outline" size="sm">
                <Link to={itemEditorPath(entity.id, "versions", "entity")}>
                  {t("curationOpen")}
                </Link>
              </Button>
            </div>
          </div>
          {entity.fields.length === 0 ? (
            <EmptyLine message={t("none")} />
          ) : (
            <ManageTable>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("bulkEditFieldName")}</TableHead>
                  <TableHead>{t("bulkEditFieldValue")}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {entity.fields.map((field) => (
                  <TableRow key={field.name}>
                    <TableCell className="manage-cell-primary">
                      {humanizeField(field.name)}
                    </TableCell>
                    <TableCell className="text-[var(--text-muted)]">{field.value}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </ManageTable>
          )}
        </div>
      )}
      <ErrorLine message={error} />
    </ManageSection>
  );
}
