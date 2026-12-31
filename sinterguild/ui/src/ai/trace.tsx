"use client";

import type { ReactNode } from "react";
import { cn } from "../utils.js";
import { IconAlertCircle, IconBrain, IconCheck, IconChevronRight, IconLoader, IconSparkles, IconWrench } from "./icons.js";

/** Execution status for a trace or tool call. */
export type TraceStatus = "running" | "completed" | "error";

/** Collapsible chain-of-thought and tool execution trace built on native details/summary semantics. */
export function Trace({
  summary, status = "completed", count, defaultOpen = false, children,
}: {
  summary: string;
  status?: TraceStatus;
  count?: number;
  defaultOpen?: boolean;
  children: ReactNode;
}) {
  return (
    <details data-slot="trace" open={defaultOpen} className="sg-ui group w-full min-w-0">
      <summary
        className="sg-focus inline-flex min-h-9 max-w-full cursor-pointer items-center gap-2 rounded-control px-2 py-1.5 text-xs
          font-medium text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
      >
        <span data-slot="trace-chevron" className="inline-flex shrink-0 transition-transform group-open:rotate-90">
          <IconChevronRight className="h-3.5 w-3.5" />
        </span>
        <TraceStatusIcon status={status} />
        <span className="truncate">{summary}</span>
        {count !== undefined && count > 1 && (
          <span className="shrink-0 rounded-full bg-muted px-2 py-0.5 text-[11px] font-semibold text-muted-foreground">
            {count}
          </span>
        )}
      </summary>
      <div
        aria-label={count !== undefined ? `Activity, ${count} steps` : "Activity details"}
        className="mt-2 ml-3 grid min-w-0 gap-2.5 border-l border-border pl-4"
      >
        {children}
      </div>
    </details>
  );
}

/** Render an agent reasoning block inside a trace. */
export function Reasoning({ text, title = "Reasoning" }: { text: string; title?: string }) {
  return (
    <div
      data-slot="reasoning"
      className="sg-ui grid min-w-0 gap-1.5 rounded-panel border border-border/80 bg-muted/45 px-3 py-2.5"
    >
      <div className="flex items-center gap-1.5 text-xs font-semibold text-muted-foreground">
        <IconBrain className="h-3.5 w-3.5" />
        <span>{title}</span>
      </div>
      <p className="text-xs leading-relaxed whitespace-pre-wrap wrap-anywhere text-muted-foreground">{text}</p>
    </div>
  );
}

/** Props for rendering a paired tool invocation and its output. */
export interface ToolProps {
  name: string;
  preview?: string;
  status: TraceStatus;
  input?: string;
  output?: string;
  truncated?: boolean;
}

/** Display a structured tool execution step with live status, input arguments and result output. */
export function Tool({ name, preview, status, input, output, truncated }: ToolProps) {
  return (
    <div data-slot="tool" className="sg-ui grid min-w-0 overflow-hidden rounded-panel border border-border bg-card">
      <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-2">
        <div className="flex min-w-0 items-center gap-2 text-xs">
          <IconWrench className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
          <span className="font-semibold text-foreground">{name}</span>
          {preview && <span className="truncate font-mono text-muted-foreground">{preview}</span>}
        </div>
        <ToolStatusPill status={status} />
      </div>
      {(input || output || truncated) && (
        <div className="grid min-w-0 gap-2 border-t border-border/80 bg-code-surface px-3 py-2.5">
          {input && <ToolPayload label="Input" value={input} />}
          {output && <ToolPayload label={status === "error" ? "Error" : "Output"} value={output} error={status === "error"} />}
          {truncated && <small className="text-[11px] text-muted-foreground">Truncated by forge-agents</small>}
        </div>
      )}
    </div>
  );
}

/** Display compact token and optional cost telemetry for a turn. */
export function UsageSummary({
  inputTokens, outputTokens, cachedTokens, costUsd, className,
}: {
  inputTokens?: string;
  outputTokens?: string;
  cachedTokens?: string;
  costUsd?: number;
  className?: string;
}) {
  const parts = [
    `${inputTokens ?? "0"} in`,
    `${outputTokens ?? "0"} out`,
    `${cachedTokens ?? "0"} cached`,
  ];
  if (typeof costUsd === "number" && costUsd > 0) parts.push(`$${costUsd.toFixed(4)}`);
  return (
    <p data-slot="usage-summary" className={cn("sg-ui font-mono text-[11px] text-muted-foreground", className)}>
      Tokens · {parts.join(" · ")}
    </p>
  );
}

function TraceStatusIcon({ status }: { status: TraceStatus }) {
  if (status === "running") return <IconLoader className="h-3.5 w-3.5 shrink-0 animate-spin text-pending" />;
  if (status === "error") return <IconAlertCircle className="h-3.5 w-3.5 shrink-0 text-destructive" />;
  return <IconSparkles className="h-3.5 w-3.5 shrink-0 text-primary" />;
}

function ToolStatusPill({ status }: { status: TraceStatus }) {
  if (status === "running") {
    return (
      <span className="inline-flex items-center gap-1 rounded-full bg-pending-surface px-2 py-0.5 text-[11px] font-semibold text-pending">
        <IconLoader className="h-3 w-3 animate-spin" />
        Running
      </span>
    );
  }
  if (status === "error") {
    return (
      <span className="inline-flex items-center gap-1 rounded-full bg-error-surface px-2 py-0.5 text-[11px] font-semibold text-destructive">
        <IconAlertCircle className="h-3 w-3" />
        Failed
      </span>
    );
  }
  return (
    <span className="inline-flex items-center gap-1 rounded-full bg-success-surface px-2 py-0.5 text-[11px] font-semibold text-success">
      <IconCheck className="h-3 w-3" />
      Done
    </span>
  );
}

function ToolPayload({ label, value, error = false }: { label: string; value: string; error?: boolean }) {
  return (
    <div className="grid min-w-0 gap-1">
      <span className="text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">{label}</span>
      <pre
        className={`max-h-56 overflow-auto font-mono text-xs leading-5 whitespace-pre-wrap wrap-anywhere ${
          error ? "text-destructive" : "text-foreground"
        }`}
      >
        {value}
      </pre>
    </div>
  );
}
