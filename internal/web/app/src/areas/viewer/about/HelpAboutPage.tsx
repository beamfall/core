import { ExternalLink } from "lucide-react";
import { type ReactNode, useEffect, useState } from "react";
import { Link } from "react-router";
import { isHttpsURL } from "@/components/beamfall/MetadataAttributionText";
import { AppShell } from "@/components/chrome/AppShell";
import {
  type Credit,
  type CreditKind,
  creditsOfKind,
  fetchServerVersion,
  HELP_URL,
} from "@/lib/about";
import { useT } from "@/lib/i18n";
import { useSession } from "@/lib/session";
import type { StringKey } from "@/strings";
import { ViewerActions } from "../components/ViewerActions";

const CREDIT_GROUPS: { kind: CreditKind; heading: StringKey }[] = [
  { kind: "software", heading: "aboutCreditsSoftware" },
  { kind: "data", heading: "aboutCreditsData" },
];

function AboutSection({ heading, children }: { heading: StringKey; children: ReactNode }) {
  const t = useT();
  return (
    <section className="flex flex-col gap-2 rounded-lg border bg-card p-4">
      <h2 className="text-base font-semibold">{t(heading)}</h2>
      {children}
    </section>
  );
}

function CreditItem({ credit }: { credit: Credit }) {
  const t = useT();
  return (
    <li className="flex flex-col">
      <span>
        {isHttpsURL(credit.url) ? (
          <a
            className="inline-flex min-h-[24px] items-center underline underline-offset-2"
            href={credit.url}
            target="_blank"
            rel="noopener noreferrer"
          >
            {credit.name}
          </a>
        ) : (
          credit.name
        )}
        {credit.license && <span className="text-muted-foreground"> · {credit.license}</span>}
      </span>
      {credit.note && <span className="text-xs text-muted-foreground">{t(credit.note)}</span>}
    </li>
  );
}

// Help & About (CORE-2015): the server's version, the help site, how to report
// a problem with a redacted diagnostics bundle, and the open-source and
// third-party data credits, listed from CREDITS.
export function HelpAboutPage() {
  const t = useT();
  const { session } = useSession();
  const [version, setVersion] = useState<string | null>(null);
  const canOpenConsole = session?.profile === "adult";

  useEffect(() => {
    const controller = new AbortController();
    void fetchServerVersion(controller.signal).then((v) => {
      if (!controller.signal.aborted) setVersion(v);
    });
    return () => controller.abort();
  }, []);

  return (
    <AppShell actions={<ViewerActions />}>
      <div className="mx-auto flex max-w-3xl flex-col gap-4">
        <h1 className="bf-page-title">{t("helpAboutTitle")}</h1>
        <AboutSection heading="aboutVersionHeading">
          <p>
            {t("aboutServerVersion", {
              version: version === null ? "…" : version || t("updateVersionUnknown"),
            })}
          </p>
          <p className="text-sm text-muted-foreground">{t("aboutWebVersionMatches")}</p>
        </AboutSection>
        <AboutSection heading="aboutHelpHeading">
          <p className="text-sm text-muted-foreground">{t("aboutHelpLead")}</p>
          <a
            className="inline-flex items-center gap-1.5 self-start underline underline-offset-2"
            href={HELP_URL}
            target="_blank"
            rel="noopener noreferrer"
          >
            {t("aboutHelpLink")}
            <ExternalLink className="size-3.5" aria-hidden />
          </a>
        </AboutSection>
        <AboutSection heading="aboutReportHeading">
          <p className="text-sm text-muted-foreground">{t("aboutReportLead")}</p>
          {canOpenConsole ? (
            <Link className="self-start underline underline-offset-2" to="/console/logs">
              {t("aboutReportConsoleLink")}
            </Link>
          ) : (
            <p className="text-sm text-muted-foreground">{t("aboutReportAskAdult")}</p>
          )}
        </AboutSection>
        <AboutSection heading="aboutCreditsHeading">
          <p className="text-sm text-muted-foreground">{t("aboutCreditsLead")}</p>
          {CREDIT_GROUPS.map(({ kind, heading }) => {
            const credits = creditsOfKind(kind);
            if (credits.length === 0) return null;
            return (
              <div key={kind} className="flex flex-col gap-1">
                <h3 className="text-sm font-medium">{t(heading)}</h3>
                <ul className="flex flex-col gap-1 text-sm">
                  {credits.map((credit) => (
                    <CreditItem key={credit.name} credit={credit} />
                  ))}
                </ul>
              </div>
            );
          })}
        </AboutSection>
      </div>
    </AppShell>
  );
}
