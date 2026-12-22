import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { useT } from "@/lib/i18n";
import type { VideoClick } from "../lib/libraryWatch";

/** What a click on a video does in this Library (CORE-4977). */
export function VideoClickSelect({
  value,
  onChange,
}: {
  value: VideoClick;
  onChange: (value: VideoClick) => void;
}) {
  const t = useT();
  return (
    <Select value={value} onValueChange={(next) => onChange(next as VideoClick)}>
      <SelectTrigger size="sm" aria-label={t("libraryVideoClickLabel")}>
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        <SelectItem value="details">{t("libraryVideoClickDetails")}</SelectItem>
        <SelectItem value="play">{t("libraryVideoClickPlay")}</SelectItem>
      </SelectContent>
    </Select>
  );
}
