"use client";

import * as Primitive from "@radix-ui/react-tabs";
import type { ComponentPropsWithRef } from "react";
import { cn } from "./utils.js";

/** Root container for tabbed views built on Radix Tabs. */
export function Tabs({ className, ...props }: ComponentPropsWithRef<typeof Primitive.Root>) {
  return <Primitive.Root data-slot="tabs" className={cn("sg-ui grid gap-3", className)} {...props} />;
}

/** Segmented tab strip styled with Nordic Frost muted surface. */
export function TabsList({ className, ...props }: ComponentPropsWithRef<typeof Primitive.List>) {
  return (
    <Primitive.List
      data-slot="tabs-list"
      className={cn(
        "sg-ui inline-flex flex-wrap items-center gap-1 rounded-control border border-border bg-muted p-1 text-muted-foreground",
        className,
      )}
      {...props}
    />
  );
}

/** Individual tab button inside TabsList. */
export function TabsTrigger({ className, ...props }: ComponentPropsWithRef<typeof Primitive.Trigger>) {
  return (
    <Primitive.Trigger
      data-slot="tabs-trigger"
      className={cn(
        "sg-ui sg-focus inline-flex min-h-9 cursor-pointer items-center justify-center gap-1.5 rounded-[6px] border border-transparent",
        "bg-transparent px-3 py-1.5 text-sm font-semibold text-muted-foreground transition-colors",
        "hover:text-foreground data-[state=active]:border-border data-[state=active]:bg-card",
        "data-[state=active]:text-foreground data-[state=active]:shadow-xs disabled:pointer-events-none disabled:opacity-50",
        className,
      )}
      {...props}
    />
  );
}

/** Content panel associated with an active TabsTrigger. */
export function TabsContent({ className, ...props }: ComponentPropsWithRef<typeof Primitive.Content>) {
  return <Primitive.Content data-slot="tabs-content" className={cn("sg-ui sg-focus min-w-0 outline-none", className)} {...props} />;
}
