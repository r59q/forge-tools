"use client";

import { Command as Primitive } from "cmdk";
import type { ComponentPropsWithRef } from "react";
import { IconSearch } from "./ai/icons.js";
import { cn } from "./utils.js";

/** Keyboard-navigable command palette and searchable picker container built on cmdk. */
export function Command({ className, ...props }: ComponentPropsWithRef<typeof Primitive>) {
  return (
    <Primitive
      data-slot="command"
      className={cn("sg-ui flex w-full min-w-0 flex-col overflow-hidden rounded-panel bg-popover text-foreground", className)}
      {...props}
    />
  );
}

/** Search bar row inside Command with leading search icon. */
export function CommandInput({ className, ...props }: ComponentPropsWithRef<typeof Primitive.Input>) {
  return (
    <div data-slot="command-input-wrapper" className="flex items-center gap-2 border-b border-border px-3">
      <IconSearch className="h-4 w-4 shrink-0 text-muted-foreground" />
      <Primitive.Input
        data-slot="command-input"
        className={cn(
          "sg-ui flex min-h-11 w-full min-w-0 bg-transparent py-2 text-sm text-foreground outline-none",
          "placeholder:text-muted-foreground disabled:cursor-not-allowed disabled:opacity-50",
          className,
        )}
        {...props}
      />
    </div>
  );
}

/** Scrollable list container for CommandGroup and CommandItem entries. */
export function CommandList({ className, ...props }: ComponentPropsWithRef<typeof Primitive.List>) {
  return (
    <Primitive.List
      data-slot="command-list"
      className={cn("sg-ui max-h-72 overflow-y-auto overscroll-contain p-1.5", className)}
      {...props}
    />
  );
}

/** Empty state shown inside CommandList when no items match. */
export function CommandEmpty({ className, ...props }: ComponentPropsWithRef<typeof Primitive.Empty>) {
  return (
    <Primitive.Empty
      data-slot="command-empty"
      className={cn("sg-ui grid justify-items-start gap-2 px-3 py-4 text-sm text-muted-foreground", className)}
      {...props}
    />
  );
}

/** Labeled section grouping related CommandItem options. */
export function CommandGroup({ className, ...props }: ComponentPropsWithRef<typeof Primitive.Group>) {
  return (
    <Primitive.Group
      data-slot="command-group"
      className={cn(
        "sg-ui overflow-hidden py-1 text-foreground",
        "[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:py-1.5 [&_[cmdk-group-heading]]:text-[11px]",
        "[&_[cmdk-group-heading]]:font-bold [&_[cmdk-group-heading]]:tracking-wider [&_[cmdk-group-heading]]:uppercase",
        "[&_[cmdk-group-heading]]:text-muted-foreground",
        className,
      )}
      {...props}
    />
  );
}

/** Visual divider between CommandGroup sections. */
export function CommandSeparator({ className, ...props }: ComponentPropsWithRef<typeof Primitive.Separator>) {
  return <Primitive.Separator data-slot="command-separator" className={cn("-mx-1 my-1 h-px bg-border", className)} {...props} />;
}

/** Selectable option row inside CommandList supporting keyboard arrow focus and pointer activation. */
export function CommandItem({ className, ...props }: ComponentPropsWithRef<typeof Primitive.Item>) {
  return (
    <Primitive.Item
      data-slot="command-item"
      className={cn(
        "sg-ui relative flex min-h-11 w-full min-w-0 cursor-pointer items-center justify-between gap-2 rounded-control",
        "border border-transparent px-2.5 py-2 text-start text-sm text-foreground outline-none select-none transition-colors",
        "data-[selected=true]:bg-muted data-[active=true]:border-accent/60 data-[active=true]:bg-accent-soft",
        "data-[active=true]:text-accent-soft-foreground data-[disabled=true]:pointer-events-none data-[disabled=true]:opacity-50",
        className,
      )}
      {...props}
    />
  );
}
