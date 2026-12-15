import { cva } from "class-variance-authority";
import { CheckIcon, ChevronDownIcon, ChevronUpIcon } from "lucide-react";
import * as React from "react";

import { Select as SelectPrimitive } from "@/components/ui/astryx-primitives";
import { cn } from "@/lib/utils";

type SelectProps = Omit<
  React.ComponentProps<typeof SelectPrimitive.Root>,
  "defaultValue" | "multiple" | "onValueChange" | "value"
> & {
  defaultValue?: string;
  onValueChange?: (value: string) => void;
  value?: string;
};

const SelectFocusContext = React.createContext<React.RefObject<boolean> | null>(null);

function selectItems(children: React.ReactNode): { label: React.ReactNode; value: string }[] {
  const items: { label: React.ReactNode; value: string }[] = [];
  React.Children.forEach(children, (child) => {
    if (!React.isValidElement(child)) return;
    const props = child.props as { children?: React.ReactNode; value?: unknown };
    if (child.type === SelectItem && typeof props.value === "string") {
      items.push({ label: props.children, value: props.value });
      return;
    }
    items.push(...selectItems(props.children));
  });
  return items;
}

function Select({ children, items, onValueChange, ...props }: SelectProps) {
  const changed = React.useRef(false);

  return (
    <SelectPrimitive.Root<string>
      data-slot="select"
      items={items ?? selectItems(children)}
      onValueChange={(value) => {
        if (value === null) return;
        changed.current = true;
        onValueChange?.(value);
      }}
      {...props}
    >
      <SelectFocusContext value={changed}>{children}</SelectFocusContext>
    </SelectPrimitive.Root>
  );
}

const nativeSelectVariants = cva(
  "peer w-full appearance-none rounded-md border border-[color-mix(in_srgb,var(--text-primary)_10%,transparent)] bg-[color-mix(in_srgb,var(--text-primary)_4.5%,transparent)] py-0 text-sm leading-normal transition-[color,background-color,border-color] hover:border-[color-mix(in_srgb,var(--text-primary)_18%,transparent)] hover:bg-[color-mix(in_srgb,var(--text-primary)_6.5%,transparent)] focus-visible:border-ring focus-visible:bg-[color-mix(in_srgb,var(--text-primary)_6.5%,transparent)] contrast-more:border-[var(--border-control)] aria-invalid:border-destructive disabled:cursor-not-allowed disabled:opacity-50",
  {
    variants: {
      size: {
        default: "h-10 ps-3 pe-8",
        sm: "h-8 ps-2.5 pe-7",
      },
    },
    defaultVariants: {
      size: "default",
    },
  },
);

function NativeSelect({
  children,
  className,
  size,
  onChange,
  onClick,
  onValueChange,
  value,
  ...props
}: Omit<React.ComponentProps<"select">, "onChange" | "size" | "value"> & {
  onChange?: React.ChangeEventHandler<HTMLSelectElement>;
  onValueChange?: (value: string) => void;
  size?: "sm" | "default";
  value: string;
}) {
  const selectNode = (
    <SelectPrimitive.Root<string> open={false} value={value}>
      <SelectPrimitive.Trigger
        nativeButton={false}
        render={
          <select
            {...props}
            className={size ? cn(nativeSelectVariants({ size }), className) : className}
            value={value}
            onClick={(event) => {
              onClick?.(event);
              if (event.target instanceof HTMLOptionElement) {
                onValueChange?.(event.target.value);
              }
            }}
            onChange={(event) => {
              onChange?.(event);
              onValueChange?.(event.currentTarget.value);
            }}
          >
            {children}
          </select>
        }
      />
    </SelectPrimitive.Root>
  );

  if (!size) {
    return selectNode;
  }

  const isFullWidth = typeof className === "string" && /\bw-full\b/.test(className);
  return (
    <span className={cn("relative inline-flex max-w-full items-center", isFullWidth && "w-full")}>
      {selectNode}
      <ChevronDownIcon
        aria-hidden="true"
        className={cn(
          "pointer-events-none absolute size-4 text-[var(--text-muted)] opacity-70 peer-disabled:opacity-40",
          size === "sm" ? "end-2" : "end-2.5",
        )}
      />
    </span>
  );
}

function SelectGroup({ ...props }: React.ComponentProps<typeof SelectPrimitive.Group>) {
  return <SelectPrimitive.Group data-slot="select-group" {...props} />;
}

function SelectValue({ ...props }: React.ComponentProps<typeof SelectPrimitive.Value>) {
  return <SelectPrimitive.Value data-slot="select-value" {...props} />;
}

function SelectTrigger({
  className,
  size = "default",
  children,
  ...props
}: React.ComponentProps<typeof SelectPrimitive.Trigger> & {
  size?: "sm" | "default";
}) {
  return (
    <SelectPrimitive.Trigger
      data-slot="select-trigger"
      data-size={size}
      className={cn(
        "data-[placeholder]:text-muted-foreground [&_svg:not([class*='text-'])]:text-muted-foreground flex w-fit items-center justify-between gap-2 rounded-md border border-[color-mix(in_srgb,var(--text-primary)_10%,transparent)] bg-[color-mix(in_srgb,var(--text-primary)_4.5%,transparent)] px-3 py-2 text-sm whitespace-nowrap transition-[color,background-color,border-color] hover:border-[color-mix(in_srgb,var(--text-primary)_18%,transparent)] hover:bg-[color-mix(in_srgb,var(--text-primary)_6.5%,transparent)] focus-visible:border-ring focus-visible:bg-[color-mix(in_srgb,var(--text-primary)_6.5%,transparent)] contrast-more:border-[var(--border-control)] aria-invalid:border-destructive disabled:cursor-not-allowed disabled:opacity-50 data-[size=default]:h-10 data-[size=sm]:h-8 *:data-[slot=select-value]:line-clamp-1 *:data-[slot=select-value]:flex *:data-[slot=select-value]:items-center *:data-[slot=select-value]:gap-2 [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4",
        className,
      )}
      {...props}
    >
      {children}
      <SelectPrimitive.Icon render={<ChevronDownIcon className="size-4 opacity-50" />} />
    </SelectPrimitive.Trigger>
  );
}

function SelectContent({
  className,
  children,
  ...props
}: React.ComponentProps<typeof SelectPrimitive.Popup>) {
  return (
    <SelectPrimitive.Portal>
      <SelectPrimitive.Positioner
        alignOffset={1}
        alignItemWithTrigger={false}
        sideOffset={4}
        className="relative z-50 max-h-(--available-height) min-w-(--anchor-width)"
      >
        <SelectPrimitive.Popup
          data-slot="select-content"
          className={cn(
            "bg-popover text-popover-foreground data-[open]:animate-in data-[closed]:animate-out data-[closed]:fade-out-0 data-[open]:fade-in-0 data-[closed]:zoom-out-95 data-[open]:zoom-in-95 data-[side=bottom]:slide-in-from-top-2 data-[side=left]:slide-in-from-right-2 data-[side=right]:slide-in-from-left-2 data-[side=top]:slide-in-from-bottom-2 max-h-(--available-height) min-w-[8rem] w-[calc(var(--anchor-width)+2px)] origin-(--transform-origin) overflow-x-hidden overflow-y-auto rounded-md border border-[color-mix(in_srgb,var(--text-primary)_8%,transparent)] contrast-more:border-[var(--border-strong)] shadow-[0_12px_32px_rgb(0_0_0/0.35)]",
            className,
          )}
          {...props}
        >
          <SelectScrollUpButton />
          <SelectPrimitive.List className="p-1">{children}</SelectPrimitive.List>
          <SelectScrollDownButton />
        </SelectPrimitive.Popup>
      </SelectPrimitive.Positioner>
    </SelectPrimitive.Portal>
  );
}

function SelectLabel({ className, ...props }: React.ComponentProps<typeof SelectPrimitive.Label>) {
  return (
    <SelectPrimitive.Label
      data-slot="select-label"
      className={cn("text-muted-foreground px-2 py-1.5 text-xs", className)}
      {...props}
    />
  );
}

function SelectItem({
  className,
  children,
  onFocus,
  ...props
}: React.ComponentProps<typeof SelectPrimitive.Item>) {
  const changed = React.useContext(SelectFocusContext);

  return (
    <SelectPrimitive.Item
      data-slot="select-item"
      className={cn(
        "focus:bg-accent focus:text-accent-foreground data-[highlighted]:bg-accent data-[highlighted]:text-accent-foreground [&_svg:not([class*='text-'])]:text-muted-foreground relative flex min-h-9 w-full cursor-default items-center gap-2 rounded-[var(--radius-control)] py-1.5 pe-8 ps-2.5 text-sm outline-hidden select-none data-[disabled]:pointer-events-none data-[disabled]:opacity-50 [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4 *:[span]:last:flex *:[span]:last:items-center *:[span]:last:gap-2",
        className,
      )}
      onFocus={(event) => {
        event.currentTarget.toggleAttribute("data-focus-visible", !changed?.current);
        onFocus?.(event);
      }}
      {...props}
    >
      <span className="absolute end-2 flex size-3.5 items-center justify-center">
        <SelectPrimitive.ItemIndicator>
          <CheckIcon className="size-4" />
        </SelectPrimitive.ItemIndicator>
      </span>
      <SelectPrimitive.ItemText>{children}</SelectPrimitive.ItemText>
    </SelectPrimitive.Item>
  );
}

function SelectSeparator({
  className,
  ...props
}: React.ComponentProps<typeof SelectPrimitive.Separator>) {
  return (
    <SelectPrimitive.Separator
      data-slot="select-separator"
      className={cn("bg-border pointer-events-none -mx-1 my-1 h-px", className)}
      {...props}
    />
  );
}

function SelectScrollUpButton({
  className,
  ...props
}: React.ComponentProps<typeof SelectPrimitive.ScrollUpArrow>) {
  return (
    <SelectPrimitive.ScrollUpArrow
      data-slot="select-scroll-up-button"
      className={cn("flex cursor-default items-center justify-center py-1", className)}
      {...props}
    >
      <ChevronUpIcon className="size-4" />
    </SelectPrimitive.ScrollUpArrow>
  );
}

function SelectScrollDownButton({
  className,
  ...props
}: React.ComponentProps<typeof SelectPrimitive.ScrollDownArrow>) {
  return (
    <SelectPrimitive.ScrollDownArrow
      data-slot="select-scroll-down-button"
      className={cn("flex cursor-default items-center justify-center py-1", className)}
      {...props}
    >
      <ChevronDownIcon className="size-4" />
    </SelectPrimitive.ScrollDownArrow>
  );
}

export {
  NativeSelect,
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectLabel,
  SelectScrollDownButton,
  SelectScrollUpButton,
  SelectSeparator,
  SelectTrigger,
  SelectValue,
};
