import { AppShell } from "@/components/chrome/AppShell";
import { PageContainer, PageHeader } from "@/components/layout";
import { useT } from "@/lib/i18n";
import { ProfileFeed } from "../components/ProfileFeed";
import { ViewerActions } from "../components/ViewerActions";

// The acting Profile's favorited Media, newest first (CORE-1635).
export function FavoritesPage() {
  const t = useT();
  return (
    <AppShell actions={<ViewerActions />}>
      <PageContainer width="full">
        <PageHeader title={t("favoritesTitle")} />
        <ProfileFeed kind="favorites" empty={t("favoritesEmpty")} />
      </PageContainer>
    </AppShell>
  );
}
