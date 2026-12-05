/** Copy a displayed value, or select it when the clipboard is unavailable. */
export async function copyValue(
  input: HTMLInputElement | HTMLTextAreaElement, status: HTMLElement, signal: AbortSignal,
): Promise<void> {
  if (signal.aborted) return;
  try {
    await navigator.clipboard.writeText(input.value);
    if (!signal.aborted) status.textContent = "Copied to clipboard.";
  } catch {
    if (signal.aborted) return;
    input.focus();
    input.select();
    status.textContent = "Clipboard unavailable. Copy the selected text manually.";
  }
}
