"use client";

import * as Primitive from "@radix-ui/react-collapsible";

/** Root controller for an expandable disclosure region built on Radix Collapsible. */
export const Collapsible = Primitive.Root;

/** Interactive trigger that toggles CollapsibleContent visibility. */
export const CollapsibleTrigger = Primitive.Trigger;

/** Collapsible disclosure body rendered when the root is open. */
export const CollapsibleContent = Primitive.Content;
