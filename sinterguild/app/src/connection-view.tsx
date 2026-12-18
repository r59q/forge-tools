import { Alert, Button, SelectField, TextField } from "@r59q/sinterguild-ui/source";
import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { addConnection } from "../../connection/src/management.js";
import { managementTransport } from "./management.js";

interface ConnectionViewProps {
  operator?: string;
  onConnected: () => void;
  onBack?: () => void;
}

/** Collect forge details and advance after management accepts the connection. */
export function ConnectionView({ operator, onConnected, onBack }: ConnectionViewProps) {
  const forge = useRef<HTMLSelectElement>(null);
  const token = useRef<HTMLInputElement>(null);
  const request = useRef<AbortController>(null);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    forge.current?.focus();
    return () => request.current?.abort();
  }, []);

  useEffect(() => {
    if (error) token.current?.focus();
  }, [error]);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (request.current || !token.current) return;
    const values = new FormData(event.currentTarget);
    token.current.value = "";
    const controller = new AbortController();
    request.current = controller;
    setPending(true);
    setError("");

    const result = addConnection(managementTransport(operator, controller.signal), {
      forge: String(values.get("forge")),
      host: String(values.get("host")),
      name: String(values.get("name")),
      credential: String(values.get("credential")),
    });
    values.delete("credential");
    const reply = await result;
    if (controller.signal.aborted) return;
    if ("connection" in reply) {
      onConnected();
      return;
    }

    request.current = null;
    setPending(false);
    setError(reply.error);
  }

  return (
    <form className="access-panel" method="post" autoComplete="off" onSubmit={submit}>
      <h1>Connect a forge</h1>
      <p>Add a forge account to access its repositories.</p>
      <fieldset className="setup-fields" aria-label="Forge connection details" disabled={pending}>
        <SelectField ref={forge} name="forge" label="Forge">
          <option value="github">GitHub</option>
          <option value="gitlab">GitLab</option>
          <option value="forgejo">Forgejo</option>
        </SelectField>
        <TextField
          name="host" label="Host (optional)" placeholder="gitlab.example.com"
          inputMode="url" autoCapitalize="none" spellCheck={false}
        />
        <TextField name="name" label="Connection name (optional)" />
        <TextField
          ref={token} name="credential" label="Access token" type="password"
          required autoComplete="off" autoCapitalize="none" spellCheck={false}
        />
      </fieldset>
      <Button type="submit" pending={pending} pendingLabel="Connecting…">Connect forge</Button>
      {pending && <Alert tone="pending" title="Checking forge connection…" />}
      {error && <Alert tone="error" title={error} />}
      {onBack && <Button variant="secondary" disabled={pending} onClick={onBack}>Back to repositories</Button>}
    </form>
  );
}
