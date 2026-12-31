import { Alert, Badge, Button, StatusBadge } from "@r59q/sinterguild-ui/source";
import { useEffect, useRef, useState } from "react";
import {
  cliDisplayName,
  cliVersionLabel,
  listMachineCLIs,
  resetMachineCLI,
  updateMachineCLI,
} from "./cli-api.js";
import type { ClientCLIStatus } from "./cli-api.js";
import type { Client } from "./client-status.js";

const pollIntervalMs = 1500;

interface MachineProvidersCardProps {
  operator?: string;
  machineId: string;
}

function useMachineCLIs(operator: string | undefined, machineId: string) {
  const [items, setItems] = useState<ClientCLIStatus[] | undefined>(undefined);
  const [unsupported, setUnsupported] = useState(false);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [busyClient, setBusyClient] = useState<Client>();
  const previousUpdating = useRef<Map<Client, string>>(new Map());

  const applyList = (next: ClientCLIStatus[] | undefined) => {
    if (next === undefined) {
      setUnsupported(true);
      setItems(undefined);
      setLoading(false);
      return;
    }
    const completed = findCompletedNotice(previousUpdating.current, next);
    if (completed) setNotice(completed);
    previousUpdating.current = new Map(next.filter(item => item.updating).map(item => [item.client, item.version]));
    setUnsupported(false);
    setItems(next);
    setLoading(false);
  };

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setError("");
    void listMachineCLIs(operator, machineId, controller.signal).then(next => {
      if (!controller.signal.aborted) applyList(next);
    }).catch(failure => {
      if (!controller.signal.aborted) {
        setLoading(false);
        setError(failure instanceof Error ? failure.message : "Could not load provider CLI versions.");
      }
    });
    return () => controller.abort();
  }, [operator, machineId]);

  const anyUpdating = Boolean(items?.some(item => item.updating));
  useEffect(() => {
    if (!anyUpdating) return;
    const controller = new AbortController();
    const timer = setInterval(() => {
      void listMachineCLIs(operator, machineId, controller.signal).then(next => {
        if (!controller.signal.aborted && next !== undefined) applyList(next);
      }).catch(() => {});
    }, pollIntervalMs);
    return () => {
      clearInterval(timer);
      controller.abort();
    };
  }, [anyUpdating, operator, machineId]);

  async function triggerUpdate(client: Client) {
    setBusyClient(client);
    setError("");
    setNotice("");
    try {
      const updated = await updateMachineCLI(operator, machineId, client, new AbortController().signal);
      previousUpdating.current.set(client, updated.version);
      setItems(prev => prev?.map(item => item.client === client ? updated : item));
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : `Could not update ${cliDisplayName(client)}.`);
    } finally {
      setBusyClient(undefined);
    }
  }

  async function triggerReset(client: Client) {
    setBusyClient(client);
    setError("");
    setNotice("");
    try {
      const reset = await resetMachineCLI(operator, machineId, client, new AbortController().signal);
      setItems(prev => prev?.map(item => item.client === client ? reset : item));
      setNotice(`Reset ${cliDisplayName(client)} to bundled ${cliVersionLabel(reset.version)}.`);
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : `Could not reset ${cliDisplayName(client)}.`);
    } finally {
      setBusyClient(undefined);
    }
  }

  return { items, unsupported, loading, error, notice, busyClient, triggerUpdate, triggerReset };
}

function findCompletedNotice(
  wasUpdating: ReadonlyMap<Client, string>,
  next: readonly ClientCLIStatus[],
): string | undefined {
  for (const [client, oldVersion] of wasUpdating) {
    const current = next.find(item => item.client === client);
    if (!current || current.updating || current.error) continue;
    const label = cliDisplayName(client);
    if (current.version && current.version !== oldVersion) {
      return `Updated ${label} to ${cliVersionLabel(current.version)}.`;
    }
    return `${label} is up to date (${cliVersionLabel(current.version)}).`;
  }
  return undefined;
}

/** Render the "Providers on this machine" CLI version and update card inside a machine card. */
export function MachineProvidersCard({ operator, machineId }: MachineProvidersCardProps) {
  const state = useMachineCLIs(operator, machineId);
  if (state.unsupported) return null;
  if (state.loading) {
    return (
      <section className="machine-providers-card" aria-label="Providers on this machine">
        <h4>Providers on this machine</h4>
        <p className="setup-hint">Checking provider CLI versions…</p>
      </section>
    );
  }
  if (!state.items?.length && !state.error) return null;

  return (
    <section className="machine-providers-card" aria-label="Providers on this machine">
      <div className="machine-providers-head">
        <h4>Providers on this machine</h4>
      </div>
      {state.notice && <Alert tone="success" title={state.notice} />}
      {state.error && <Alert tone="error" title={state.error} />}
      {state.items && state.items.length > 0 && (
        <ul className="machine-provider-list">
          {state.items.map(item => (
            <ProviderCLIRow
              key={item.client}
              item={item}
              busy={state.busyClient === item.client}
              onUpdate={() => void state.triggerUpdate(item.client)}
              onReset={() => void state.triggerReset(item.client)}
            />
          ))}
        </ul>
      )}
    </section>
  );
}

function ProviderCLIRow({
  item, busy, onUpdate, onReset,
}: {
  item: ClientCLIStatus;
  busy: boolean;
  onUpdate: () => void;
  onReset: () => void;
}) {
  const name = cliDisplayName(item.client);
  const updating = item.updating || busy;
  return (
    <li className="machine-provider-row" aria-label={name}>
      <div className="machine-provider-info">
        <div className="machine-provider-title">
          <strong>{name}</strong>
          <Badge variant="secondary" className="font-mono text-[11px] font-medium">{cliVersionLabel(item.version)}</Badge>
          {item.managed && <StatusBadge tone="success">Updated</StatusBadge>}
        </div>
        {item.managed && item.bundledVersion && item.bundledVersion !== item.version && (
          <small className="setup-hint">Bundled: {cliVersionLabel(item.bundledVersion)}</small>
        )}
        {item.error && <small className="machine-provider-error" role="alert">{item.error}</small>}
      </div>
      <div className="machine-provider-actions">
        <Button
          type="button"
          variant="secondary"
          disabled={!item.canUpdate || updating}
          pending={updating}
          pendingLabel="Updating…"
          onClick={onUpdate}
        >
          Update
        </Button>
        {item.managed && !updating && (
          <Button type="button" variant="ghost" onClick={onReset}>Reset</Button>
        )}
      </div>
    </li>
  );
}
