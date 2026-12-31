import { Alert, Button, Card, SelectField, StatusBadge, TextField } from "@r59q/sinterguild-ui/source";
import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { addConnection } from "../../connection/src/management.js";
import { listConnections, managementTransport } from "./management.js";
import type { ForgeConnection } from "./management.js";

/** Props for step 1 of the setup wizard: managing and adding forge connections inline. */
export interface ForgeConnectionsStepProps {
  operator?: string;
  onConnectionsChange?: (count: number) => void;
}

type Listing =
  | { state: "loading" | "empty" | "failed" }
  | { state: "ready"; connections: ForgeConnection[] };

/** Manage connected forge accounts and add new connections on one screen. */
export function ForgeConnectionsStep({ operator, onConnectionsChange }: ForgeConnectionsStepProps) {
  const [attempt, reload] = useState(0);
  const [listing, setListing] = useState<Listing>({ state: "loading" });
  const [justConnected, setJustConnected] = useState(false);

  useEffect(() => {
    const request = new AbortController();
    void listConnections(managementTransport(operator, request.signal), request.signal).then(connections => {
      if (request.signal.aborted) return;
      if (!connections) {
        setListing({ state: "failed" });
        return;
      }
      onConnectionsChange?.(connections.length);
      setListing(connections.length ? { state: "ready", connections } : { state: "empty" });
    }).catch(() => {
      if (!request.signal.aborted) setListing({ state: "failed" });
    });
    return () => request.abort();
  }, [attempt, operator, onConnectionsChange]);

  const hasConnections = listing.state === "ready" && listing.connections.length > 0;

  function handleConnected() {
    setJustConnected(true);
    setListing({ state: "loading" });
    reload(count => count + 1);
  }

  return (
    <section className="setup-step-section" aria-labelledby="forge-connections-heading">
      <header>
        <h2 id="forge-connections-heading">Connect your forges</h2>
        <p className="setup-hint">
          Add one or more forge accounts so their repositories are available when starting a new chat.
        </p>
      </header>
      {justConnected && <Alert tone="success" title="Forge connected" />}
      <div className="machine-layout">
        <ConnectForgeForm operator={operator} hasConnections={hasConnections} onConnected={handleConnected} />
        <ConnectedForgesList
          listing={listing}
          onReload={() => {
            setListing({ state: "loading" });
            reload(count => count + 1);
          }}
        />
      </div>
    </section>
  );
}

function ConnectForgeForm({ operator, hasConnections, onConnected }: {
  operator?: string;
  hasConnections: boolean;
  onConnected: () => void;
}) {
  const form = useRef<HTMLFormElement>(null);
  const token = useRef<HTMLInputElement>(null);
  const request = useRef<AbortController>(null);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => () => request.current?.abort(), []);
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

    request.current = null;
    setPending(false);
    if ("connection" in reply) {
      form.current?.reset();
      onConnected();
      return;
    }
    setError(reply.error);
  }

  return (
    <Card>
      <form ref={form} className="grid gap-4" method="post" autoComplete="off" onSubmit={submit}>
        <h3 className="text-base font-semibold tracking-tight">{hasConnections ? "Add another forge" : "Connect a forge"}</h3>
        <fieldset className="setup-fields" aria-label="Forge connection details" disabled={pending}>
          <SelectField name="forge" label="Forge">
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
        <div className="setup-actions">
          <Button type="submit" variant={hasConnections ? "secondary" : "primary"} pending={pending} pendingLabel="Connecting…">
            Connect forge
          </Button>
        </div>
        {pending && <Alert tone="pending" title="Checking forge connection…" />}
        {error && <Alert tone="error" title={error} />}
      </form>
    </Card>
  );
}

function ConnectedForgesList({ listing, onReload }: { listing: Listing; onReload: () => void }) {
  return (
    <section className="machine-stack" aria-labelledby="connected-forges-heading">
      <div className="setup-card-header">
        <h3 id="connected-forges-heading">Connected forges</h3>
        {listing.state === "ready" && (
          <StatusBadge tone="success">{listing.connections.length} connected</StatusBadge>
        )}
      </div>
      {listing.state === "loading" && <Alert tone="pending" title="Loading forge connections…" />}
      {listing.state === "empty" && <Alert title="No forge accounts connected yet." />}
      {listing.state === "failed" && (
        <>
          <Alert tone="error" title="Could not load forge connections." />
          <Button variant="secondary" onClick={onReload}>Reload connections</Button>
        </>
      )}
      {listing.state === "ready" && (
        <ul className="connection-list" aria-label="Connected forges">
          {listing.connections.map(connection => (
            <li key={connection.id} className="account-identity-row">
              <strong>{connection.name ?? connection.id}</strong>
              <small>{connectionSummary(connection)}</small>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

function connectionSummary(connection: ForgeConnection): string {
  const parts = [connection.forge, connection.host, connection.name ? connection.id : undefined].filter(Boolean);
  return parts.length ? parts.join(" · ") : connection.id;
}
