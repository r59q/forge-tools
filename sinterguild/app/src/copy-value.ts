/** Feedback shown after copying or selecting a displayed value. */
export interface CopyFeedback {
  tone: "success" | "error";
  message: string;
}

/** Copy a displayed value, or select it when the clipboard is unavailable. */
export async function copyValue(
  input: HTMLInputElement | HTMLTextAreaElement, signal: AbortSignal,
): Promise<CopyFeedback | undefined> {
  if (signal.aborted) return;
  try {
    await navigator.clipboard.writeText(input.value);
    if (!signal.aborted) return { tone: "success", message: "Copied to clipboard." };
  } catch {
    if (signal.aborted) return;
    input.focus();
    input.select();
    return { tone: "error", message: "Clipboard unavailable. Copy the selected text manually." };
  }
}
