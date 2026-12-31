"use client";

import * as Primitive from "@radix-ui/react-switch";
import type { ComponentPropsWithRef } from "react";
import { cn } from "./utils.js";

/** Props accepted by shadcn Switch. */
export type SwitchProps = ComponentPropsWithRef<typeof Primitive.Root>;

/** Accessible toggle switch built on Radix Switch with Nordic Frost active styling. */
export function Switch({ className, ...props }: SwitchProps) {
  return (
    <Primitive.Root
      data-slot="switch"
      className={cn(
        "sg-ui sg-focus peer inline-flex h-6 w-11 shrink-0 cursor-pointer items-center rounded-full border-2",
        "border-transparent p-0 shadow-xs transition-colors",
        "data-[state=checked]:bg-primary data-[state=unchecked]:bg-input",
        "disabled:cursor-not-allowed disabled:opacity-50",
        className,
      )}
      {...props}
    >
      <Primitive.Thumb
        data-slot="switch-thumb"
        className={cn(
          "pointer-events-none block h-5 w-5 rounded-full bg-card shadow-sm transition-transform",
          "data-[state=checked]:translate-x-5 data-[state=unchecked]:translate-x-0",
        )}
      />
    </Primitive.Root>
  );
}
