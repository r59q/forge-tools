"use client";

import * as Primitive from "@radix-ui/react-checkbox";
import type { ComponentPropsWithRef } from "react";
import { IconCheck } from "./ai/icons.js";
import { cn } from "./utils.js";

/** Props accepted by shadcn Checkbox. */
export type CheckboxProps = ComponentPropsWithRef<typeof Primitive.Root>;

/** Accessible checkbox control built on Radix Checkbox with Nordic Frost primary check state. */
export function Checkbox({ className, ...props }: CheckboxProps) {
  return (
    <Primitive.Root
      data-slot="checkbox"
      className={cn(
        "sg-ui sg-focus peer inline-flex h-5 w-5 shrink-0 cursor-pointer items-center justify-center rounded-[5px]",
        "border border-input bg-card p-0 text-primary-foreground shadow-xs transition-colors",
        "data-[state=checked]:border-primary data-[state=checked]:bg-primary",
        "disabled:cursor-not-allowed disabled:opacity-50",
        className,
      )}
      {...props}
    >
      <Primitive.Indicator data-slot="checkbox-indicator" className="grid place-content-center text-current">
        <IconCheck className="h-3.5 w-3.5" />
      </Primitive.Indicator>
    </Primitive.Root>
  );
}
