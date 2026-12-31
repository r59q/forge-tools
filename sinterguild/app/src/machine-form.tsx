import { Alert, Button, Card, Checkbox, Label, TextField } from "@r59q/sinterguild-ui/source";
import { useEffect, useId, useState } from "react";
import type { FormEvent } from "react";
import { listCheckoutChoices } from "./machine-checkouts.js";
import type { CheckoutChoicesResult } from "./machine-checkouts.js";
import type { MachineSetupSession, MachineSetupState } from "./machine-setup.js";

interface FormProps {
  operator?: string;
  session: MachineSetupSession;
  working?: MachineSetupState["working"];
}

/** Enter a machine name and choose the optional checkout connections. */
export function MachineForm({ operator, session, working }: FormProps) {
  const [name, setName] = useState("");
  const [selected, setSelected] = useState<string[]>([]);
  const [error, setError] = useState("");
  const busy = Boolean(working);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const trimmed = name.trim();
    if (!trimmed || [...trimmed].length > 80 || /\p{Cc}/u.test(name)) {
      setError("Enter a machine name of 1–80 characters without control characters.");
      return;
    }
    if (await session.create(trimmed, selected)) {
      setName("");
      setSelected([]);
    }
  }

  return (
    <Card>
      <form className="grid gap-4" autoComplete="off" onSubmit={submit}>
        <h3 className="text-base font-semibold tracking-tight">Pair an external machine</h3>
        <TextField label="Machine name" value={name} required readOnly={busy} error={error} onChange={event => {
          setName(event.target.value);
          setError("");
        }} />
        <CheckoutChoices
          operator={operator}
          disabled={busy}
          selected={selected}
          clear={() => setSelected([])}
          toggle={(id, checked) => {
            setSelected(current => checked ? [...current, id] : current.filter(value => value !== id));
          }}
        />
        <div className="setup-actions">
          <Button type="submit" pending={working === "create"} pendingLabel="Generating…" aria-disabled={busy}>
            Generate instructions
          </Button>
        </div>
      </form>
    </Card>
  );
}

interface CheckoutProps {
  operator?: string;
  disabled: boolean;
  selected: string[];
  clear: () => void;
  toggle: (id: string, checked: boolean) => void;
}

function CheckoutChoices({ operator, disabled, selected, clear, toggle }: CheckoutProps) {
  const hint = useId();
  const [loaded, setLoaded] = useState<CheckoutChoicesResult>();
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    const scope = new AbortController();
    void listCheckoutChoices(operator, scope.signal).then(result => {
      if (scope.signal.aborted) return;
      if (result.proxyConfigured === false) clear();
      setLoaded(result);
    }).catch(() => {
      if (!scope.signal.aborted) setFailed(true);
    });
    return () => scope.abort();
  }, [operator]);

  const unconfigured = loaded?.proxyConfigured === false;
  const choices = unconfigured ? [] : loaded?.choices;
  return (
    <fieldset className="setup-fields" disabled={disabled} aria-describedby={hint}>
      <legend>Checkout access</legend>
      {unconfigured && (
        <Alert tone="error" title="Machine checkout proxy is not configured on this deployment.">
          <p id={hint}>
            Set FORGE_MANAGEMENT_MACHINE_CHECKOUT_PROXY_URL on the central deployment to grant external paired machines
            forge connection access. Pairing now gives no checkout access on the paired machine (the built-in server is
            unaffected).
          </p>
        </Alert>
      )}
      {!unconfigured && choices?.length ? (
        <>
          <p id={hint}>
            Select the forge connections this machine can fetch from. Leaving all unselected pairs the machine without
            checkout access, so it cannot create repository chats.
          </p>
          {choices.map(({ id, label }) => {
            const boxId = `${hint}-${id}`;
            const checked = selected.includes(id);
            return (
              <div key={id} className="repository-choice" data-checked={checked ? "true" : undefined}>
                <Checkbox
                  id={boxId}
                  checked={checked}
                  disabled={disabled}
                  onCheckedChange={value => toggle(id, value === true)}
                />
                <Label htmlFor={boxId} className="cursor-pointer font-medium">{label}</Label>
              </div>
            );
          })}
        </>
      ) : null}
      {!unconfigured && !choices?.length && (
        <p id={hint} role={failed ? "alert" : "status"}>{checkoutMessage(failed, Boolean(loaded))}</p>
      )}
    </fieldset>
  );
}

function checkoutMessage(failed: boolean, loaded: boolean): string {
  if (failed) return "Could not load forge connections. Pairing without a selection gives no checkout access.";
  if (loaded) return "No forge connections are available.";
  return "Loading forge connections…";
}
