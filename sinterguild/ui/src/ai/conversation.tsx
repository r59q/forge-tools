"use client";

import { useLayoutEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import { IconArrowDown } from "./icons.js";

/** Props for the auto-scrolling conversation container. */
export interface ConversationProps {
  children: ReactNode;
  cursor?: string;
  label?: string;
  className?: string;
}

/** Render a scrollable conversation viewport that tracks new messages and offers a jump-to-bottom button. */
export function Conversation({ children, cursor, label = "Transcript", className }: ConversationProps) {
  const scroller = useRef<HTMLElement>(null);
  const follow = useRef(true);
  const [detached, setDetached] = useState(false);

  useLayoutEffect(() => {
    const el = scroller.current;
    if (!el || !follow.current) return;
    el.scrollTop = el.scrollHeight;
  }, [cursor]);

  function handleScroll(el: HTMLElement) {
    const nearBottom = el.scrollHeight - el.clientHeight - el.scrollTop < 64;
    follow.current = nearBottom;
    setDetached(!nearBottom && el.scrollHeight > el.clientHeight + 80);
  }

  function scrollToBottom() {
    const el = scroller.current;
    if (!el) return;
    follow.current = true;
    setDetached(false);
    el.scrollTo({ top: el.scrollHeight, behavior: "smooth" });
  }

  return (
    <div data-slot="conversation" className={["sg-ui relative flex min-h-0 flex-1 flex-col", className].filter(Boolean).join(" ")}>
      <section
        ref={scroller}
        aria-label={label}
        tabIndex={0}
        onScroll={event => handleScroll(event.currentTarget)}
        className="transcript sg-focus min-h-0 flex-1 overflow-y-auto overscroll-contain"
      >
        {children}
      </section>
      {detached && <ConversationScrollButton onClick={scrollToBottom} />}
    </div>
  );
}

/** Center and space conversation messages cleanly within the reading lane. */
export function ConversationContent({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <div
      role="log"
      aria-label="Chat events"
      data-slot="conversation-content"
      className={["sg-ui mx-auto flex w-full max-w-3xl flex-col gap-5 px-4 py-6 sm:px-6", className].filter(Boolean).join(" ")}
    >
      {children}
    </div>
  );
}

/** Display a calm empty state inside an open conversation before messages arrive. */
export function ConversationEmptyState({
  title, description, icon,
}: {
  title: string;
  description?: string;
  icon?: ReactNode;
}) {
  return (
    <div
      role="status"
      data-slot="conversation-empty"
      className="sg-ui mx-auto flex max-w-md flex-col items-center justify-center gap-2 py-16 text-center"
    >
      {icon && (
        <div className="flex h-10 w-10 items-center justify-center rounded-full border border-border bg-card text-muted-foreground">
          {icon}
        </div>
      )}
      <p className="text-sm font-semibold text-foreground">{title}</p>
      {description && <p className="text-sm text-muted-foreground">{description}</p>}
    </div>
  );
}

/** Floating button to jump back to the live bottom of the conversation. */
export function ConversationScrollButton({ onClick }: { onClick: () => void }) {
  return (
    <button
      type="button"
      data-slot="conversation-scroll-button"
      aria-label="Scroll to bottom"
      onClick={onClick}
      className="sg-ui sg-focus absolute bottom-4 left-1/2 z-10 inline-flex min-h-10 -translate-x-1/2 cursor-pointer items-center
        gap-1.5 rounded-full border border-border bg-card px-3.5 py-1.5 text-xs font-semibold text-foreground shadow-md
        transition-colors hover:bg-muted"
    >
      <IconArrowDown className="h-3.5 w-3.5" />
      <span>Latest</span>
    </button>
  );
}
