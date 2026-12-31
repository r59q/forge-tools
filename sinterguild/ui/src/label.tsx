"use client";

import * as Primitive from "@radix-ui/react-label";
import type { ComponentPropsWithRef } from "react";
import { cn } from "./utils.js";

/** Accessible form label built on Radix Label. */
export function Label({ className, ...props }: ComponentPropsWithRef<typeof Primitive.Root>) {
  return (
    <Primitive.Root
      data-slot="label"
      className={cn(
        "sg-ui text-sm font-semibold leading-snug text-foreground select-none peer-disabled:cursor-not-allowed peer-disabled:opacity-60",
        className,
      )}
      {...props}
    />
  );
}
