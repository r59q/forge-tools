"use client";

import { useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import { IconCheck, IconCopy } from "./icons.js";
import { parseInlines, parseMarkdown } from "./markdown.js";
import type { MarkdownBlock, MarkdownInline } from "./markdown.js";

/** Sender role for a conversation turn. */
export type MessageRole = "user" | "assistant" | "system";

/** Render a single conversational turn with role-appropriate alignment. */
export function Message({
  from, className, children,
}: {
  from: MessageRole;
  className?: string;
  children: ReactNode;
}) {
  const alignment = from === "user" ? "items-end" : "items-start";
  return (
    <article
      data-slot="message"
      data-role={from}
      className={["sg-ui group flex w-full min-w-0 flex-col gap-1.5", alignment, className].filter(Boolean).join(" ")}
    >
      {children}
    </article>
  );
}

/** Style user prompts as compact bubbles and assistant turns as clean reading prose. */
export function MessageContent({
  from, className, children,
}: {
  from: MessageRole;
  className?: string;
  children: ReactNode;
}) {
  const surface = from === "user"
    ? "max-w-[88%] rounded-2xl rounded-br-sm border border-border/80 bg-secondary/55 px-4 py-2.5 text-[15px] "
      + "leading-relaxed text-foreground sm:max-w-[78%]"
    : "w-full min-w-0 text-[15px] leading-7 text-foreground";
  return (
    <div data-slot="message-content" className={["sg-ui min-w-0 wrap-anywhere", surface, className].filter(Boolean).join(" ")}>
      {children}
    </div>
  );
}

/** Render formatted assistant markdown or whitespace-preserving user text with safe links. */
export function MessageResponse({ text, plain = false }: { text: string; plain?: boolean }) {
  if (plain) {
    return <p className="message-text whitespace-pre-wrap wrap-anywhere">{renderInlines(parseInlines(text))}</p>;
  }
  const blocks = parseMarkdown(text);
  return (
    <div data-slot="message-response" className="grid min-w-0 gap-3">
      {blocks.map((block, index) => <MarkdownBlockView key={index} block={block} />)}
    </div>
  );
}

/** Container for subtle post-message actions such as copying an assistant reply. */
export function MessageActions({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <div
      data-slot="message-actions"
      className={["sg-ui flex flex-wrap items-center gap-1 pt-0.5 text-muted-foreground", className].filter(Boolean).join(" ")}
    >
      {children}
    </div>
  );
}

/** Quiet one-click copy action for assistant responses or code snippets. */
export function MessageCopyAction({ text, label = "Copy" }: { text: string; label?: string }) {
  const [copied, setCopied] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);

  useEffect(() => () => clearTimeout(timer.current), []);

  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      clearTimeout(timer.current);
      timer.current = setTimeout(() => setCopied(false), 1800);
    } catch {
      setCopied(false);
    }
  }

  return (
    <button
      type="button"
      data-slot="message-copy"
      onClick={() => void copy()}
      className="sg-ui sg-focus inline-flex min-h-8 cursor-pointer items-center gap-1.5 rounded-control border-0 bg-transparent px-2 py-1 text-xs
        font-medium text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
    >
      {copied ? <IconCheck className="h-3.5 w-3.5 text-success" /> : <IconCopy className="h-3.5 w-3.5" />}
      <span>{copied ? "Copied" : label}</span>
    </button>
  );
}

/** Display a fenced code block with language label and copy control. */
export function MessageCodeBlock({ language, code }: { language?: string; code: string }) {
  return (
    <div
      data-slot="message-code-block"
      className="sg-ui min-w-0 overflow-hidden rounded-panel border border-border bg-code-surface"
    >
      <div className="flex items-center justify-between gap-2 border-b border-border bg-muted/60 px-3 py-1.5">
        <span className="font-mono text-xs text-muted-foreground">{language || "code"}</span>
        <MessageCopyAction text={code} label="Copy code" />
      </div>
      <pre className="overflow-x-auto p-3.5 font-mono text-xs leading-6 text-foreground">
        <code>{code}</code>
      </pre>
    </div>
  );
}

function MarkdownBlockView({ block }: { block: MarkdownBlock }) {
  switch (block.kind) {
    case "code":
      return <MessageCodeBlock language={block.language} code={block.content} />;
    case "heading":
      return <HeadingBlock level={block.level} inlines={block.inlines} />;
    case "list": {
      const Tag = block.ordered ? "ol" : "ul";
      const marker = block.ordered ? "list-decimal" : "list-disc";
      return (
        <Tag className={`grid gap-1.5 pl-5 ${marker}`}>
          {block.items.map((item, index) => <li key={index} className="wrap-anywhere">{renderInlines(item)}</li>)}
        </Tag>
      );
    }
    case "paragraph":
      return <p className="message-text whitespace-pre-wrap wrap-anywhere">{renderInlines(block.inlines)}</p>;
  }
}

function HeadingBlock({ level, inlines }: { level: 1 | 2 | 3; inlines: MarkdownInline[] }) {
  if (level === 1) return <h3 className="text-lg font-semibold tracking-tight text-foreground">{renderInlines(inlines)}</h3>;
  if (level === 2) return <h4 className="text-base font-semibold tracking-tight text-foreground">{renderInlines(inlines)}</h4>;
  return <h5 className="text-sm font-semibold text-foreground">{renderInlines(inlines)}</h5>;
}

function renderInlines(nodes: readonly MarkdownInline[]): ReactNode[] {
  return nodes.map((node, index) => {
    switch (node.kind) {
      case "text":
        return node.value;
      case "code":
        return (
          <code key={index} className="rounded bg-muted px-1.5 py-0.5 font-mono text-[0.875em] text-foreground">
            {node.value}
          </code>
        );
      case "strong":
        return <strong key={index} className="font-semibold text-foreground">{node.value}</strong>;
      case "link":
        return (
          <a
            key={index}
            href={node.href}
            target="_blank"
            rel="noopener noreferrer"
            className="font-medium text-primary underline decoration-primary/40 underline-offset-2 hover:decoration-primary"
          >
            {node.label}
          </a>
        );
    }
  });
}
