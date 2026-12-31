"use client";

import * as Primitive from "@radix-ui/react-avatar";
import type { ComponentPropsWithRef } from "react";
import { cn } from "./utils.js";

/** Circular user avatar container built on Radix Avatar. */
export function Avatar({ className, ...props }: ComponentPropsWithRef<typeof Primitive.Root>) {
  return (
    <Primitive.Root
      data-slot="avatar"
      className={cn(
        "sg-ui relative inline-flex h-8 w-8 shrink-0 overflow-hidden rounded-full border border-border/80 bg-secondary",
        className,
      )}
      {...props}
    />
  );
}

/** Avatar image that automatically falls back when unavailable. */
export function AvatarImage({ className, ...props }: ComponentPropsWithRef<typeof Primitive.Image>) {
  return <Primitive.Image data-slot="avatar-image" className={cn("aspect-square h-full w-full object-cover", className)} {...props} />;
}

/** Monogram fallback displayed inside Avatar when no image is set. */
export function AvatarFallback({ className, ...props }: ComponentPropsWithRef<typeof Primitive.Fallback>) {
  return (
    <Primitive.Fallback
      data-slot="avatar-fallback"
      className={cn(
        "sg-ui flex h-full w-full items-center justify-center rounded-full bg-secondary text-xs font-bold text-secondary-foreground",
        className,
      )}
      {...props}
    />
  );
}

/** Derive 1-2 uppercase initials from a display name, login, or email address. */
export function initialsFor(label: string): string {
  const words = label.trim().split(/[\s._-]+/).filter(Boolean);
  if (!words.length) return "?";
  if (words.length === 1) return words[0]!.slice(0, 2).toUpperCase();
  return `${words[0]![0] ?? ""}${words[1]![0] ?? ""}`.toUpperCase();
}
