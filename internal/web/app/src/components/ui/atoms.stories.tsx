import type { Meta, StoryObj } from "@storybook/react-vite";
import { Check, Film, Play, Plus, Search, Settings, Trash2 } from "lucide-react";
import { useState } from "react";
import { expect, userEvent, within } from "storybook/test";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "./alert-dialog";
import { Badge } from "./badge";
import { Button } from "./button";
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "./card";
import { Checkbox } from "./checkbox";
import { ConfirmButton } from "./confirm-button";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "./dialog";
import { Input } from "./input";
import { Label } from "./label";
import { Segmented } from "./segmented";
import { NativeSelect } from "./select";
import { Separator } from "./separator";
import { Skeleton } from "./skeleton";
import { Switch } from "./switch";
import {
  Table,
  TableBody,
  TableCaption,
  TableCell,
  TableFooter,
  TableHead,
  TableHeader,
  TableRow,
} from "./table";
import { Tabs } from "./tabs";
import { Textarea } from "./textarea";
import { ActionTooltip } from "./tooltip";
import { Tree } from "./tree";

const meta: Meta = {
  title: "Tier 1 / Primitives",
  tags: ["autodocs"],
};

export default meta;

type Story = StoryObj;

const BUTTON_VARIANTS = [
  "default",
  "destructive",
  "outline",
  "danger",
  "secondary",
  "ghost",
  "link",
] as const;

const BUTTON_SIZES = ["default", "sm", "lg"] as const;

export const Buttons: Story = {
  render: () => (
    <div className="flex flex-col gap-6">
      <section className="flex flex-col gap-3">
        <h2 className="text-sm font-medium text-[var(--text-muted)]">Variants</h2>
        <div className="flex flex-wrap items-center gap-3">
          {BUTTON_VARIANTS.map((variant) => (
            <Button key={variant} variant={variant}>
              {variant}
            </Button>
          ))}
        </div>
      </section>

      <section className="flex flex-col gap-3">
        <h2 className="text-sm font-medium text-[var(--text-muted)]">Sizes & Icon Buttons</h2>
        <div className="flex flex-wrap items-center gap-3">
          {BUTTON_SIZES.map((size) => (
            <Button key={size} size={size}>
              <Play />
              Size: {size}
            </Button>
          ))}
          <Button size="icon" aria-label="Settings">
            <Settings />
          </Button>
          <Button size="icon-sm" variant="outline" aria-label="Add item">
            <Plus />
          </Button>
        </div>
      </section>

      <section className="flex flex-col gap-3">
        <h2 className="text-sm font-medium text-[var(--text-muted)]">Disabled State</h2>
        <div className="flex flex-wrap items-center gap-3">
          {BUTTON_VARIANTS.map((variant) => (
            <Button key={variant} variant={variant} disabled>
              {variant}
            </Button>
          ))}
        </div>
      </section>
    </div>
  ),
};

export const Inputs: Story = {
  render: () => {
    const [query, setQuery] = useState("Blade Runner");
    return (
      <div className="grid max-w-md gap-4">
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="story-input-default">Default</Label>
          <Input
            id="story-input-default"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Search library..."
          />
        </div>

        <div className="flex flex-col gap-1.5">
          <Label htmlFor="story-input-search">Search type with placeholder</Label>
          <div className="relative flex items-center">
            <Search className="pointer-events-none absolute start-3 size-4 text-[var(--text-muted)]" />
            <Input
              id="story-input-search"
              type="search"
              className="ps-9"
              placeholder="Filter titles, actors, or tags"
            />
          </div>
        </div>

        <div className="flex flex-col gap-1.5">
          <Label htmlFor="story-input-invalid">Invalid (aria-invalid)</Label>
          <Input id="story-input-invalid" defaultValue="invalid/path" aria-invalid="true" />
        </div>

        <div className="flex flex-col gap-1.5">
          <Label htmlFor="story-input-disabled">Disabled</Label>
          <Input id="story-input-disabled" defaultValue="Read-only host token" disabled />
        </div>
      </div>
    );
  },
};

export const NativeSelects: Story = {
  render: () => {
    const [defaultVal, setDefaultVal] = useState("movies");
    const [smallVal, setSmallVal] = useState("en");
    return (
      <div className="grid max-w-md gap-4">
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="story-select-default">Default size</Label>
          <NativeSelect
            id="story-select-default"
            size="default"
            value={defaultVal}
            onValueChange={setDefaultVal}
          >
            <option value="movies">Movies</option>
            <option value="shows">TV Shows</option>
            <option value="music">Music</option>
          </NativeSelect>
        </div>

        <div className="flex flex-col gap-1.5">
          <Label htmlFor="story-select-sm">Small size</Label>
          <NativeSelect id="story-select-sm" size="sm" value={smallVal} onValueChange={setSmallVal}>
            <option value="en">English</option>
            <option value="es">Spanish</option>
            <option value="ja">Japanese</option>
          </NativeSelect>
        </div>

        <div className="flex flex-col gap-1.5">
          <Label htmlFor="story-select-invalid">Invalid</Label>
          <NativeSelect
            id="story-select-invalid"
            size="default"
            value=""
            onValueChange={() => {}}
            aria-invalid="true"
          >
            <option value="">Choose a library...</option>
            <option value="movies">Movies</option>
          </NativeSelect>
        </div>

        <div className="flex flex-col gap-1.5">
          <Label htmlFor="story-select-disabled">Disabled</Label>
          <NativeSelect
            id="story-select-disabled"
            size="default"
            value="locked"
            onValueChange={() => {}}
            disabled
          >
            <option value="locked">Managed by server</option>
          </NativeSelect>
        </div>
      </div>
    );
  },
};

export const Badges: Story = {
  render: () => (
    <div className="flex flex-wrap items-center gap-3">
      <Badge variant="default">Default</Badge>
      <Badge variant="secondary">Secondary</Badge>
      <Badge variant="destructive">Destructive</Badge>
      <Badge variant="outline">Outline</Badge>
      <Badge variant="default">
        <Check />
        Direct Play
      </Badge>
      <Badge variant="outline">
        <Film />
        4K HDR
      </Badge>
    </div>
  ),
};

export const Cards: Story = {
  render: () => (
    <div className="max-w-md">
      <Card>
        <CardHeader>
          <CardTitle>Cinema Library</CardTitle>
          <CardDescription>Indexed 1,420 titles across 2 mounted volumes.</CardDescription>
          <CardAction>
            <Badge variant="secondary">Synced</Badge>
          </CardAction>
        </CardHeader>
        <CardContent>
          <p className="m-0 text-sm text-[var(--text-secondary)]">
            Automatic chapter detection and thumbnail extraction are active for newly added media.
          </p>
        </CardContent>
        <CardFooter className="justify-end gap-2">
          <Button variant="outline" size="sm">
            Scan now
          </Button>
          <Button size="sm">Open library</Button>
        </CardFooter>
      </Card>
    </div>
  ),
};

export const CheckboxesAndSwitches: Story = {
  render: () => {
    const [checked, setChecked] = useState(true);
    const [unchecked, setUnchecked] = useState(false);
    const [switched, setSwitched] = useState(true);
    const [switchedOff, setSwitchedOff] = useState(false);

    return (
      <div className="flex flex-col gap-6">
        <section className="flex flex-col gap-3">
          <h2 className="text-sm font-medium text-[var(--text-muted)]">Checkbox States</h2>
          <div className="flex flex-wrap items-center gap-6">
            <div className="flex items-center gap-2">
              <Checkbox
                id="cb-checked"
                checked={checked}
                onCheckedChange={(v) => setChecked(v === true)}
              />
              <Label htmlFor="cb-checked">Checked</Label>
            </div>
            <div className="flex items-center gap-2">
              <Checkbox
                id="cb-unchecked"
                checked={unchecked}
                onCheckedChange={(v) => setUnchecked(v === true)}
              />
              <Label htmlFor="cb-unchecked">Unchecked</Label>
            </div>
            <div className="flex items-center gap-2">
              <Checkbox id="cb-invalid" aria-invalid="true" />
              <Label htmlFor="cb-invalid">Invalid</Label>
            </div>
            <div className="flex items-center gap-2">
              <Checkbox id="cb-disabled" checked disabled />
              <Label htmlFor="cb-disabled">Disabled</Label>
            </div>
          </div>
        </section>

        <section className="flex flex-col gap-3">
          <h2 className="text-sm font-medium text-[var(--text-muted)]">Switch States</h2>
          <div className="flex flex-wrap items-center gap-6">
            <div className="flex items-center gap-2">
              <Switch id="sw-on" checked={switched} onCheckedChange={setSwitched} />
              <Label htmlFor="sw-on">Enabled</Label>
            </div>
            <div className="flex items-center gap-2">
              <Switch id="sw-off" checked={switchedOff} onCheckedChange={setSwitchedOff} />
              <Label htmlFor="sw-off">Disabled state (off)</Label>
            </div>
            <div className="flex items-center gap-2">
              <Switch id="sw-disabled" checked disabled />
              <Label htmlFor="sw-disabled">Locked on</Label>
            </div>
            <div className="flex items-center gap-2">
              <Switch id="sw-disabled-off" disabled />
              <Label htmlFor="sw-disabled-off">Locked off</Label>
            </div>
          </div>
        </section>
      </div>
    );
  },
};

export const TabsExample: Story = {
  render: () => {
    const [tab, setTab] = useState("overview");
    return (
      <div className="max-w-lg">
        <Tabs.Root
          value={tab}
          onValueChange={(value) => setTab(String(value))}
          className="space-y-4"
        >
          <Tabs.List
            aria-label="Media details"
            className="inline-flex gap-1 rounded-[var(--radius-field)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-1"
          >
            {["overview", "streams", "subtitles"].map((value) => (
              <Tabs.Tab
                key={value}
                value={value}
                className="rounded-[var(--radius-control)] px-3 py-1.5 text-sm font-medium capitalize text-[var(--text-muted)] transition-colors data-[selected]:bg-[var(--bg-raised)] data-[selected]:text-[var(--text-primary)]"
              >
                {value}
              </Tabs.Tab>
            ))}
          </Tabs.List>
          <Tabs.Panel value="overview">
            <Card>
              <CardContent className="text-sm text-[var(--text-secondary)]">
                Overview panel: title metadata, runtime, and cast summary.
              </CardContent>
            </Card>
          </Tabs.Panel>
          <Tabs.Panel value="streams">
            <Card>
              <CardContent className="text-sm text-[var(--text-secondary)]">
                Streams panel: HEVC 10-bit video and Dolby Atmos audio tracks.
              </CardContent>
            </Card>
          </Tabs.Panel>
          <Tabs.Panel value="subtitles">
            <Card>
              <CardContent className="text-sm text-[var(--text-secondary)]">
                Subtitles panel: English SDH (SRT) and Japanese (ASS).
              </CardContent>
            </Card>
          </Tabs.Panel>
        </Tabs.Root>
      </div>
    );
  },
};

export const Dialogs: Story = {
  render: () => {
    const [open, setOpen] = useState(false);
    const [alertOpen, setAlertOpen] = useState(false);
    const [deleted, setDeleted] = useState(false);

    return (
      <div className="flex flex-wrap items-center gap-4">
        <Dialog open={open} onOpenChange={setOpen}>
          <DialogTrigger asChild>
            <Button variant="outline">Open Dialog</Button>
          </DialogTrigger>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>Edit Collection</DialogTitle>
              <DialogDescription>
                Update the title and visibility for this household collection.
              </DialogDescription>
            </DialogHeader>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="dialog-collection-name">Collection name</Label>
              <Input id="dialog-collection-name" defaultValue="Saturday Matinee" />
            </div>
            <DialogFooter>
              <DialogClose render={<Button variant="outline">Cancel</Button>} />
              <Button onClick={() => setOpen(false)}>Save changes</Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>

        <AlertDialog open={alertOpen} onOpenChange={setAlertOpen}>
          <AlertDialogTrigger asChild>
            <Button variant="danger">
              <Trash2 />
              Open AlertDialog
            </Button>
          </AlertDialogTrigger>
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>Delete collection?</AlertDialogTitle>
              <AlertDialogDescription>
                This removes the collection grouping. Underlying media files on disk are kept.
              </AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <AlertDialogCancel>Cancel</AlertDialogCancel>
              <AlertDialogAction
                className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
                onClick={() => setDeleted(true)}
              >
                Delete
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>

        {deleted && (
          <Badge variant="secondary" role="status">
            Collection deleted
          </Badge>
        )}
      </div>
    );
  },
};

export const Skeletons: Story = {
  render: () => (
    <div className="flex max-w-sm flex-col gap-4">
      <div className="flex items-center gap-3">
        <Skeleton className="size-12 rounded-full" />
        <div className="flex flex-1 flex-col gap-2">
          <Skeleton className="h-4 w-3/4" />
          <Skeleton className="h-3 w-1/2" />
        </div>
      </div>
      <Skeleton className="h-36 w-full rounded-[var(--radius-surface)]" />
    </div>
  ),
};

type ScopeOption = "all" | "active" | "archived";

interface SegmentedControlsArgs {
  label: string;
  initialScope: ScopeOption;
  disabled: boolean;
}

export const SegmentedControls: StoryObj<SegmentedControlsArgs> = {
  args: {
    label: "Item scope",
    initialScope: "all",
    disabled: false,
  },
  argTypes: {
    label: { control: "text", description: "Accessible group label" },
    initialScope: {
      control: "inline-radio",
      options: ["all", "active", "archived"],
      description: "Initial selected segment",
    },
    disabled: { control: "boolean", description: "Disable interactive group" },
  },
  render: (args) => {
    const [scope, setScope] = useState<ScopeOption>(args.initialScope);
    return (
      <div className="flex flex-col items-start gap-4">
        <Segmented
          label={args.label}
          value={scope}
          disabled={args.disabled}
          options={[
            { value: "all", label: "All" },
            { value: "active", label: "Active" },
            { value: "archived", label: "Archived" },
          ]}
          onChange={setScope}
        />
        <Badge variant="secondary" role="status">
          Selected scope: {scope}
        </Badge>
        <Segmented
          label="Disabled scope"
          value="all"
          disabled
          options={[
            { value: "all", label: "All" },
            { value: "active", label: "Active" },
          ]}
          onChange={() => {}}
        />
      </div>
    );
  },
  play: async ({ canvasElement, args }) => {
    const canvas = within(canvasElement);
    const group = canvas.getByRole("group", { name: args.label });
    const allBtn = within(group).getByRole("button", { name: "All" });
    const activeBtn = within(group).getByRole("button", { name: "Active" });

    await expect(allBtn).toHaveAttribute("aria-pressed", "true");
    await userEvent.click(activeBtn);
    await expect(activeBtn).toHaveAttribute("aria-pressed", "true");
    await expect(allBtn).toHaveAttribute("aria-pressed", "false");
    await expect(canvas.getByRole("status")).toHaveTextContent("Selected scope: active");
  },
};

interface ConfirmButtonsArgs {
  labelText: string;
  variant: "destructive" | "outline" | "secondary" | "default" | "ghost";
  size: "default" | "sm";
  disabled: boolean;
  bodyText: string;
}

export const ConfirmButtons: StoryObj<ConfirmButtonsArgs> = {
  args: {
    labelText: "Delete item",
    variant: "destructive",
    size: "default",
    disabled: false,
    bodyText: "This removes the selected item permanently.",
  },
  argTypes: {
    labelText: { control: "text", description: "Trigger and confirm action label" },
    variant: {
      control: "select",
      options: ["destructive", "outline", "secondary", "default", "ghost"],
    },
    size: { control: "inline-radio", options: ["default", "sm"] },
    disabled: { control: "boolean" },
    bodyText: { control: "text", description: "Confirmation dialog body copy" },
  },
  render: (args) => {
    const [confirmed, setConfirmed] = useState(0);
    return (
      <div className="flex flex-wrap items-center gap-4">
        <ConfirmButton
          variant={args.variant}
          size={args.size}
          disabled={args.disabled}
          label={
            <>
              <Trash2 />
              {args.labelText}
            </>
          }
          confirm="deviceRevokeAllConfirm"
          onConfirm={async () => {
            setConfirmed((c) => c + 1);
          }}
        >
          {args.bodyText}
        </ConfirmButton>
        {confirmed > 0 && (
          <Badge variant="secondary" role="status">
            Confirmed {confirmed} time(s)
          </Badge>
        )}
      </div>
    );
  },
  play: async ({ canvasElement, args }) => {
    const canvas = within(canvasElement);
    const body = within(canvasElement.ownerDocument.body);

    const trigger = canvas.getByRole("button", { name: new RegExp(args.labelText, "i") });
    await userEvent.click(trigger);

    const dialog = await body.findByRole("alertdialog");
    await expect(dialog).toBeInTheDocument();

    const confirmAction = within(dialog).getByRole("button", {
      name: new RegExp(args.labelText, "i"),
    });
    await userEvent.click(confirmAction);

    const status = await canvas.findByRole("status");
    await expect(status).toHaveTextContent("Confirmed 1 time(s)");
  },
};

export const Textareas: Story = {
  render: () => {
    const [notes, setNotes] = useState(
      "Director's cut with lossless DTS-HD Master Audio and commentary track.",
    );
    return (
      <div className="grid max-w-md gap-4">
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="story-textarea-default">Collection description</Label>
          <Textarea
            id="story-textarea-default"
            value={notes}
            onChange={(e) => setNotes(e.target.value)}
            placeholder="Describe this collection..."
          />
        </div>

        <div className="flex flex-col gap-1.5">
          <Label htmlFor="story-textarea-invalid">Invalid (aria-invalid)</Label>
          <Textarea
            id="story-textarea-invalid"
            defaultValue="Unsupported token"
            aria-invalid="true"
          />
        </div>

        <div className="flex flex-col gap-1.5">
          <Label htmlFor="story-textarea-disabled">Disabled</Label>
          <Textarea
            id="story-textarea-disabled"
            defaultValue="Managed automatically by server plugin."
            disabled
          />
        </div>
      </div>
    );
  },
};

export const Labels: Story = {
  render: () => (
    <div className="grid max-w-sm gap-4">
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="story-label-field">Library title</Label>
        <Input id="story-label-field" defaultValue="4K Cinema" />
      </div>

      <div className="flex flex-col gap-1.5">
        <Label htmlFor="story-label-icon">
          <Film className="size-3.5 text-[var(--text-muted)]" aria-hidden />
          Media profile
        </Label>
        <Input id="story-label-icon" defaultValue="Living Room TV" />
      </div>

      <div className="group flex flex-col gap-1.5" data-disabled="true">
        <Label htmlFor="story-label-disabled">Locked server field</Label>
        <Input id="story-label-disabled" defaultValue="Read-only" disabled />
      </div>
    </div>
  ),
};

export const Separators: Story = {
  render: () => (
    <div className="max-w-md space-y-4">
      <div>
        <h2 className="m-0 text-sm font-medium text-[var(--text-primary)]">
          Beamfall Media Server
        </h2>
        <p className="mb-0 mt-1 text-dense text-[var(--text-muted)]">
          Local-first streaming with hardware transcoding.
        </p>
      </div>
      <Separator />
      <div className="flex h-5 items-center gap-3 text-dense text-[var(--text-secondary)]">
        <span>Viewer</span>
        <Separator orientation="vertical" />
        <span>Manage</span>
        <Separator orientation="vertical" />
        <span>Console</span>
      </div>
      <Separator decorative={false} />
      <p className="m-0 text-xs text-[var(--text-muted)]">
        Semantic separator above exposes role=&quot;separator&quot; to assistive tech.
      </p>
    </div>
  ),
};

export const Tables: Story = {
  render: () => (
    <div className="max-w-2xl">
      <Table aria-label="Library storage breakdown">
        <TableCaption>Indexed media volumes on this server.</TableCaption>
        <TableHeader>
          <TableRow>
            <TableHead>Library</TableHead>
            <TableHead>Mount Path</TableHead>
            <TableHead>Status</TableHead>
            <TableHead className="text-end">Items</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          <TableRow>
            <TableCell className="font-medium">Movies</TableCell>
            <TableCell className="font-mono text-xs">/media/movies</TableCell>
            <TableCell>
              <Badge variant="secondary">Ready</Badge>
            </TableCell>
            <TableCell className="text-end">842</TableCell>
          </TableRow>
          <TableRow data-state="selected">
            <TableCell className="font-medium">TV Shows</TableCell>
            <TableCell className="font-mono text-xs">/media/shows</TableCell>
            <TableCell>
              <Badge variant="default">Scanning</Badge>
            </TableCell>
            <TableCell className="text-end">3,190</TableCell>
          </TableRow>
          <TableRow>
            <TableCell className="font-medium">Music</TableCell>
            <TableCell className="font-mono text-xs">/media/music</TableCell>
            <TableCell>
              <Badge variant="outline">Idle</Badge>
            </TableCell>
            <TableCell className="text-end">12,480</TableCell>
          </TableRow>
        </TableBody>
        <TableFooter>
          <TableRow>
            <TableCell colSpan={3}>Total indexed items</TableCell>
            <TableCell className="text-end">16,512</TableCell>
          </TableRow>
        </TableFooter>
      </Table>
    </div>
  ),
};

export const Tooltips: Story = {
  render: () => (
    <div className="flex flex-wrap items-center gap-3 py-4">
      <ActionTooltip label="Play item" side="top">
        <Button size="icon" variant="outline" aria-label="Play item">
          <Play />
        </Button>
      </ActionTooltip>
      <ActionTooltip label="Add to collection" side="bottom">
        <Button size="icon" variant="outline" aria-label="Add to collection">
          <Plus />
        </Button>
      </ActionTooltip>
      <ActionTooltip label="Server settings" side="right">
        <Button size="icon" variant="outline" aria-label="Server settings">
          <Settings />
        </Button>
      </ActionTooltip>
      <ActionTooltip label="Remove item" side="left">
        <Button size="icon" variant="danger" aria-label="Remove item">
          <Trash2 />
        </Button>
      </ActionTooltip>
    </div>
  ),
};

export const Trees: Story = {
  render: () => (
    <div className="max-w-sm rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-3">
      <Tree.Root aria-label="Media folders" className="flex flex-col gap-1 text-sm">
        <Tree.Item
          aria-level={1}
          aria-expanded={true}
          className="rounded-[var(--radius-control)] px-2 py-1.5 font-medium text-[var(--text-primary)] outline-none hover:bg-[var(--bg-raised)] focus-visible:ring-2 focus-visible:ring-[var(--focus-ring)]"
        >
          /media
        </Tree.Item>
        <Tree.Item
          aria-level={2}
          aria-expanded={true}
          className="rounded-[var(--radius-control)] py-1.5 pe-2 ps-6 text-[var(--text-secondary)] outline-none hover:bg-[var(--bg-raised)] focus-visible:ring-2 focus-visible:ring-[var(--focus-ring)]"
        >
          movies
        </Tree.Item>
        <Tree.Item
          aria-level={3}
          className="rounded-[var(--radius-control)] py-1.5 pe-2 ps-10 text-[var(--text-muted)] outline-none hover:bg-[var(--bg-raised)] focus-visible:ring-2 focus-visible:ring-[var(--focus-ring)]"
        >
          4k-hdr
        </Tree.Item>
        <Tree.Item
          aria-level={2}
          className="rounded-[var(--radius-control)] py-1.5 pe-2 ps-6 text-[var(--text-secondary)] outline-none hover:bg-[var(--bg-raised)] focus-visible:ring-2 focus-visible:ring-[var(--focus-ring)]"
        >
          shows
        </Tree.Item>
      </Tree.Root>
    </div>
  ),
};
