import * as React from "react";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { cn } from "@/lib/utils";

/** Tonal segmented control with a sliding cursor (transform only, skipped on reduced motion). */
export function SegmentedTabs({
  value,
  onValueChange,
  items,
  label,
  className,
  children,
}: {
  value: string;
  onValueChange: (v: string) => void;
  items: Array<{ value: string; label: string }>;
  label: string;
  className?: string;
  children?: React.ReactNode;
}) {
  const listRef = React.useRef<HTMLDivElement>(null);
  const [cursor, setCursor] = React.useState<{ x: number; w: number } | null>(null);

  React.useLayoutEffect(() => {
    const list = listRef.current;
    if (!list) return;
    const measure = () => {
      const el = list.querySelector<HTMLElement>(`[data-value="${CSS.escape(value)}"]`);
      if (el) setCursor({ x: el.offsetLeft, w: el.offsetWidth });
    };
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(list);
    return () => ro.disconnect();
  }, [value]);

  return (
    <Tabs value={value} onValueChange={onValueChange} className={cn("gap-0", className)}>
      <TabsList
        ref={listRef}
        aria-label={label}
        className="relative h-11 w-full rounded-full bg-secondary p-1 sm:w-fit md:h-10"
      >
        {cursor && (
          <span
            aria-hidden="true"
            className="absolute top-1 bottom-1 left-0 rounded-full bg-surface shadow-[0_1px_2px_rgb(27_38_54/0.08),0_4px_12px_-4px_rgb(27_38_54/0.12)] dark:bg-raised dark:shadow-[0_1px_2px_rgb(0_0_0/0.4)] transition-transform duration-[240ms] ease-[cubic-bezier(0.2,0,0,1)] motion-reduce:transition-none"
            style={{ width: cursor.w, transform: `translateX(${cursor.x}px)` }}
          />
        )}
        {items.map((it) => (
          <TabsTrigger
            key={it.value}
            value={it.value}
            data-value={it.value}
            className="relative z-10 h-full flex-1 rounded-full border-0 px-4 text-[13.5px] font-medium text-muted-foreground shadow-none data-[state=active]:bg-transparent data-[state=active]:text-foreground data-[state=active]:shadow-none sm:flex-none dark:data-[state=active]:border-transparent dark:data-[state=active]:bg-transparent"
          >
            {it.label}
          </TabsTrigger>
        ))}
      </TabsList>
      {children}
    </Tabs>
  );
}
