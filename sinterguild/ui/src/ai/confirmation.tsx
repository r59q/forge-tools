import type { ReactNode } from "react";
import { StatusBadge } from "../feedback.js";

/** Lifecycle state of a human-in-the-loop confirmation or question card. */
export type ConfirmationStatus = "pending" | "allowed" | "denied" | "answered";

const accents: Record<ConfirmationStatus, string> = {
  pending: "border-l-4 border-l-pending",
  allowed: "border-l-4 border-l-success",
  denied: "border-l-4 border-l-destructive",
  answered: "border-l-4 border-l-primary",
};

const tones: Record<ConfirmationStatus, "pending" | "success" | "error" | "neutral"> = {
  pending: "pending",
  allowed: "success",
  denied: "error",
  answered: "neutral",
};

const defaultLabels: Record<ConfirmationStatus, string> = {
  pending: "Action required",
  allowed: "Allowed",
  denied: "Denied",
  answered: "Answered",
};

/** Render a human-in-the-loop permission approval or agent question card. */
export function Confirmation({
  title, status, badgeLabel, children,
}: {
  title: string;
  status: ConfirmationStatus;
  badgeLabel?: string;
  children?: ReactNode;
}) {
  return (
    <article
      data-slot="confirmation"
      data-status={status}
      className={`sg-ui grid w-full min-w-0 gap-3 rounded-panel border border-border bg-card p-4 shadow-xs ${accents[status]}`}
    >
      <header className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-sm font-semibold text-foreground wrap-anywhere">{title}</h3>
        <StatusBadge tone={tones[status]}>{badgeLabel ?? defaultLabels[status]}</StatusBadge>
      </header>
      {children}
    </article>
  );
}

/** Body slot for confirmation descriptions and command/tool previews. */
export function ConfirmationBody({ children }: { children: ReactNode }) {
  return <div data-slot="confirmation-body" className="grid min-w-0 gap-2 text-sm text-foreground">{children}</div>;
}

/** Action bar slot for permission approval or question submission controls. */
export function ConfirmationActions({ children }: { children: ReactNode }) {
  return <div data-slot="confirmation-actions" className="flex flex-wrap items-center gap-2">{children}</div>;
}
