"use client";

import { useEffect, useRef, useState } from "react";
import type { RefObject } from "react";
import { Button } from "./button.js";

type CopyState = "idle" | "pending" | "copied" | "failed";
const messages: Record<CopyState, string> = {
  idle: "",
  pending: "Copying…",
  copied: "Copied to clipboard.",
  failed: "Clipboard unavailable. Copy the selected text manually.",
};

interface CopyProps {
  field: RefObject<HTMLInputElement | HTMLTextAreaElement | null>;
  value: string;
  label: string;
}

/** Copy the original value or select the field for manual copying when clipboard access fails. */
export function CopyAction({ field, value, label }: CopyProps) {
  const request = useRef<AbortController | null>(null);
  const [state, setState] = useState<CopyState>("idle");

  useEffect(() => {
    setState("idle");
    return () => {
      request.current?.abort();
      request.current = null;
    };
  }, [value]);

  async function copy() {
    if (request.current) return;
    const attempt = new AbortController();
    request.current = attempt;
    setState("pending");
    try {
      await navigator.clipboard.writeText(value);
      if (!attempt.signal.aborted) setState("copied");
    } catch {
      if (attempt.signal.aborted) return;
      field.current?.focus();
      field.current?.select();
      setState("failed");
    } finally {
      if (request.current === attempt) request.current = null;
    }
  }

  return (
    <div className="flex flex-wrap items-center gap-2">
      <Button variant="secondary" pending={state === "pending"} pendingLabel="Copying…" onClick={() => void copy()}>
        {label}
      </Button>
      <span role="status" className={`text-sm wrap-anywhere ${state === "failed" ? "text-destructive" : "text-success"}`}>
        {messages[state]}
      </span>
    </div>
  );
}
