// Top nav: tabs show their labels while every label fits, otherwise all collapse to icons with tooltips
import * as React from "react";
import { Button as HxButton } from "@hx/ui/ui/button";
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from "@hx/ui/ui/tooltip";
import { cn } from "@/lib/utils";

export type HeadTabItem = {
  id: string;
  label: string;
  icon: React.ReactNode;
  active: boolean;
  onSelect: () => void;
  extra?: React.ReactNode;
};

export default function HeadNav({ items }: { items: HeadTabItem[] }) {
  const navRef = React.useRef<HTMLElement>(null);
  const probeRef = React.useRef<HTMLDivElement>(null);
  const [compact, setCompact] = React.useState(false);

  // The probe is an invisible copy with labels, so its width never depends on the compact state and the switch cannot flap
  React.useLayoutEffect(() => {
    const nav = navRef.current;
    const probe = probeRef.current;
    if (!nav || !probe) return;
    const fit = () => setCompact(probe.offsetWidth > nav.clientWidth);
    fit();
    const ro = new ResizeObserver(fit);
    ro.observe(nav);
    ro.observe(probe);
    return () => ro.disconnect();
  }, []);

  return (
    <TooltipProvider delayDuration={200}>
      <nav ref={navRef} aria-label="主导航" className="scrollbar-none relative flex min-w-0 flex-1 items-center gap-1 overflow-x-auto sm:ml-4">
        {items.map((it) => (
          <HeadTab key={it.id} item={it} compact={compact} />
        ))}
        <div aria-hidden inert className="pointer-events-none invisible absolute top-0 left-0 h-0 w-0 overflow-hidden">
          <div ref={probeRef} className="flex w-max items-center gap-1">
            {items.map((it) => (
              <TabButton key={it.id} item={it} compact={false} />
            ))}
          </div>
        </div>
      </nav>
    </TooltipProvider>
  );
}

function HeadTab({ item, compact }: { item: HeadTabItem; compact: boolean }) {
  if (!compact) return <TabButton item={item} compact={false} />;
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <TabButton item={item} compact />
      </TooltipTrigger>
      <TooltipContent side="bottom" sideOffset={4}>
        {item.label}
      </TooltipContent>
    </Tooltip>
  );
}

const TabButton = React.forwardRef<HTMLButtonElement, { item: HeadTabItem; compact: boolean } & React.ComponentProps<"button">>(function TabButton(
  { item, compact, className, onClick, ...rest },
  ref,
) {
  return (
    <HxButton
      ref={ref}
      variant="ghost"
      size="sm"
      {...rest}
      onClick={(e) => {
        onClick?.(e);
        item.onSelect();
      }}
      aria-label={compact ? item.label : undefined}
      aria-current={item.active ? "page" : undefined}
      className={cn("shrink-0 gap-1.5 px-2.5 font-normal", item.active ? "bg-muted text-foreground font-medium" : "text-muted-foreground", className)}
    >
      {item.icon}
      {!compact && <span>{item.label}</span>}
      {item.extra}
    </HxButton>
  );
});
