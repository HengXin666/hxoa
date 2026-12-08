// Marks a value that just changed with one soft highlight that fades out; nothing on first render, no fade with reduced motion.
import * as React from "react";
import { cn } from "@/lib/utils";

const HOLD = 1500;

export default function Flash({ value, className, children }: { value: unknown; className?: string; children: React.ReactNode }) {
  const key = JSON.stringify(value);
  const prev = React.useRef(key);
  const [on, setOn] = React.useState(false);
  React.useEffect(() => {
    if (prev.current === key) return;
    prev.current = key;
    setOn(true);
    const t = setTimeout(() => setOn(false), HOLD);
    return () => clearTimeout(t);
  }, [key]);
  return (
    <span
      data-flash={on || undefined}
      className={cn("-mx-1 rounded px-1 motion-safe:transition-colors motion-safe:duration-1000", on ? "bg-sky-500/15" : "bg-transparent", className)}
    >
      {children}
    </span>
  );
}
