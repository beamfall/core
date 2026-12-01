import { Link } from "react-router";
import { EmptyState } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { useT } from "@/lib/i18n";
import { Section } from "../Section";

// Layout & Navigation (ADR-0071). The server has no override editor yet, so the
// destination says so plainly and offers the one related control that does
// exist — per-Profile Library access — instead of another feature's page
// (CORE-0059; it previously redirected to Optional features).
export function LayoutNavigation() {
  const t = useT();
  return (
    <Section heading="navLayoutNavigation" lead="consoleLayoutLead">
      <div className="space-y-3" data-setting="console.layout.unavailable">
        <EmptyState message="consoleLayoutUnavailable" />
        <Button asChild size="sm">
          <Link to="/console/schedules">{t("consoleLayoutOpenAccess")}</Link>
        </Button>
      </div>
    </Section>
  );
}
