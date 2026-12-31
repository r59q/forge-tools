import { Alert, Button, Card, TextField } from "@r59q/sinterguild-ui/source";
import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";

/** An alternate destination from an access prompt. */
export interface AccessAction {
  label: string;
  open: () => void;
}

interface AccessFormProps {
  heading: string;
  description?: string;
  label: string;
  hint?: string;
  pattern?: string;
  action: string;
  pendingLabel: string;
  failure: string;
  alternates?: readonly AccessAction[];
  submit: (value: string, signal: AbortSignal) => Promise<string | void>;
}

/** Render a single-field access prompt and abort its pending request when it leaves. */
export function AccessForm({
  heading, description, label, hint, pattern, action, pendingLabel, failure, alternates, submit,
}: AccessFormProps) {
  const field = useRef<HTMLInputElement>(null);
  const request = useRef<AbortController>(null);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    field.current?.focus();
    return () => request.current?.abort();
  }, []);

  async function send(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const input = field.current;
    if (!input || request.current) return;
    const value = input.value.trim();
    if (!pattern) input.value = "";
    if (!value) {
      setError(`Enter the ${label.toLowerCase()}.`);
      input.focus();
      return;
    }

    const controller = new AbortController();
    request.current = controller;
    setPending(true);
    setError("");
    const message = await submit(value, controller.signal).catch(() => failure);
    if (controller.signal.aborted) return;
    request.current = null;
    setPending(false);
    if (message) {
      setError(message);
      input.focus();
    }
  }

  return (
    <div className="access-stage">
      <Card className="access-card">
        <form className="setup-fields" autoComplete="off" onSubmit={send}>
          <header className="grid gap-1.5">
            <h1 className="text-2xl font-bold tracking-tight">{heading}</h1>
            {description && <p className="text-sm text-muted-foreground">{description}</p>}
          </header>
          <TextField
            ref={field}
            label={label}
            hint={hint}
            pattern={pattern}
            type={pattern ? "text" : "password"}
            required
            readOnly={pending}
            autoComplete="off"
            autoCapitalize="none"
            spellCheck={false}
          />
          <Button type="submit" pending={pending} pendingLabel={pendingLabel}>{action}</Button>
          {error && <Alert tone="error" title={error} />}
          {alternates?.map(({ label: name, open }) => (
            <Button key={name} variant="secondary" disabled={pending} onClick={open}>{name}</Button>
          ))}
        </form>
      </Card>
    </div>
  );
}
