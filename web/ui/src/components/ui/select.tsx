import * as React from "react";
import * as DM from "@radix-ui/react-dropdown-menu";
import { CheckIcon, ChevronDown } from "lucide-react";
import { cn } from "@/lib/utils";

// Select is the panel's own dropdown picker, built on the same Radix
// dropdown menu (and its theme) as the account menu, so it never falls back
// to the browser's native <select> look.

export interface SelectOption {
  value: string;
  label: React.ReactNode;
  hint?: React.ReactNode; // second line, e.g. the path
  disabled?: boolean;
}

export function Select({
  value,
  onValueChange,
  options,
  placeholder = "请选择",
  disabled,
  className,
  empty,
  footer,
  "aria-label": ariaLabel,
}: {
  value: string;
  onValueChange: (v: string) => void;
  options: SelectOption[];
  placeholder?: React.ReactNode;
  disabled?: boolean;
  className?: string;
  empty?: React.ReactNode; // shown in the menu when there are no options
  footer?: React.ReactNode; // extra items under the options (e.g. an add action)
  "aria-label"?: string;
}) {
  const cur = options.find((o) => o.value === value);
  return (
    <DM.Root modal={false}>
      <DM.Trigger
        disabled={disabled}
        aria-label={ariaLabel}
        className={cn(
          "border-input bg-background data-[state=open]:ring-ring/50 focus-visible:ring-ring/50 flex h-9 w-48 cursor-pointer items-center justify-between gap-2 rounded-md border px-3 text-left text-sm shadow-xs outline-none focus-visible:ring-[3px] disabled:cursor-not-allowed disabled:opacity-50 data-[state=open]:ring-[3px]",
          className,
        )}
      >
        <span className={cn("min-w-0 truncate", !cur && "text-muted-foreground")}>{cur ? cur.label : placeholder}</span>
        <ChevronDown className="text-muted-foreground size-4 shrink-0" />
      </DM.Trigger>
      <DM.Portal>
        <DM.Content
          align="end"
          sideOffset={4}
          className="bg-popover text-popover-foreground z-50 max-h-80 min-w-[var(--radix-dropdown-menu-trigger-width)] overflow-y-auto rounded-md border p-1 shadow-md"
        >
          <DM.RadioGroup value={value} onValueChange={onValueChange}>
            {options.map((o) => (
              <DM.RadioItem
                key={o.value}
                value={o.value}
                disabled={o.disabled}
                className="focus:bg-accent relative flex cursor-pointer items-start gap-2 rounded-sm py-1.5 pr-2 pl-7 text-sm outline-none select-none data-[disabled]:pointer-events-none data-[disabled]:opacity-50"
              >
                <span className="absolute top-2 left-2 flex size-3.5 items-center justify-center">
                  <DM.ItemIndicator>
                    <CheckIcon className="size-3.5" />
                  </DM.ItemIndicator>
                </span>
                <span className="grid min-w-0">
                  <span className="truncate">{o.label}</span>
                  {o.hint && <span className="text-muted-foreground truncate font-mono text-xs">{o.hint}</span>}
                </span>
              </DM.RadioItem>
            ))}
          </DM.RadioGroup>
          {options.length === 0 && empty && <div className="text-muted-foreground px-2 py-1.5 text-sm">{empty}</div>}
          {footer && (
            <>
              <DM.Separator className="bg-border -mx-1 my-1 h-px" />
              {footer}
            </>
          )}
        </DM.Content>
      </DM.Portal>
    </DM.Root>
  );
}

// SelectAction is an item for Select's footer.
export function SelectAction({ className, ...props }: React.ComponentProps<typeof DM.Item>) {
  return (
    <DM.Item
      className={cn(
        "focus:bg-accent relative flex cursor-pointer items-center gap-2 rounded-sm px-2 py-1.5 text-sm outline-none select-none [&_svg]:text-muted-foreground [&_svg]:size-4",
        className,
      )}
      {...props}
    />
  );
}
