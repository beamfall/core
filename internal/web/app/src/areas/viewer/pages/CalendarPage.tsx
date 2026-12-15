import { AppShell } from "@/components/chrome/AppShell";
import { PageContainer, PageHeader } from "@/components/layout";
import { useT } from "@/lib/i18n";
import { AirCalendar } from "../components/AirCalendar";
import { ViewerActions } from "../components/ViewerActions";

export function CalendarPage() {
  const t = useT();

  return (
    <AppShell actions={<ViewerActions />}>
      <PageContainer width="full">
        <PageHeader title={t("calendarTitle")} subtitle={t("calendarSubtitle")} />
        <AirCalendar />
      </PageContainer>
    </AppShell>
  );
}
