import { cn } from "@/lib/utils";

// RangeChips is a small segmented picker.
export function RangeChips<T extends string>({ value, items, onChange }: { value: T; items: { key: T; label: string }[]; onChange: (v: T) => void }) {
  return (
    <div className="bg-muted inline-flex w-fit rounded-md p-0.5 text-xs">
      {items.map((i) => (
        <button
          key={i.key}
          onClick={() => onChange(i.key)}
          className={cn("cursor-pointer rounded px-2 py-1 transition-colors", value === i.key ? "bg-background text-foreground shadow-sm" : "text-muted-foreground hover:text-foreground")}
        >
          {i.label}
        </button>
      ))}
    </div>
  );
}
