import { Button, TextField } from "@r59q/sinterguild-ui/source";
import { useEffect, useId, useState } from "react";
import type { FormEvent } from "react";
import { listCheckoutChoices } from "./machine-checkouts.js";
import type { MachineSetupSession, MachineSetupState } from "./machine-setup.js";

interface FormProps {
  operator: string;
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
    <form className="client-card" autoComplete="off" onSubmit={submit}>
      <TextField label="Machine name" value={name} required readOnly={busy} error={error} onChange={event => {
        setName(event.target.value);
        setError("");
      }} />
      <CheckoutChoices operator={operator} disabled={busy} selected={selected} toggle={(id, checked) => {
        setSelected(current => checked ? [...current, id] : current.filter(value => value !== id));
      }} />
      <div className="setup-actions">
        <Button type="submit" pending={working === "create"} pendingLabel="Generating…" aria-disabled={busy}>
          Generate instructions
        </Button>
      </div>
    </form>
  );
}

interface CheckoutProps {
  operator: string;
  disabled: boolean;
  selected: string[];
  toggle: (id: string, checked: boolean) => void;
}

function CheckoutChoices({ operator, disabled, selected, toggle }: CheckoutProps) {
  const hint = useId();
  const [choices, setChoices] = useState<Awaited<ReturnType<typeof listCheckoutChoices>>>();
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    const scope = new AbortController();
    void listCheckoutChoices(operator, scope.signal).then(result => {
      if (!scope.signal.aborted) setChoices(result);
    }).catch(() => {
      if (!scope.signal.aborted) setFailed(true);
    });
    return () => scope.abort();
  }, [operator]);

  return (
    <fieldset className="setup-fields" disabled={disabled} aria-describedby={hint}>
      <legend>Checkout access</legend>
      {choices?.length ? (
        <>
          <p id={hint}>Select the forge connections this machine can fetch from. Leave blank for no checkout access.</p>
          {choices.map(({ id, label }) => (
            <label key={id} className="repository-choice">
              <input
                type="checkbox" className="sg-focus" value={id} checked={selected.includes(id)}
                onChange={event => toggle(id, event.target.checked)}
              />
              {label}
            </label>
          ))}
        </>
      ) : <p id={hint} role={failed ? "alert" : "status"}>{checkoutMessage(failed, Boolean(choices))}</p>}
    </fieldset>
  );
}

function checkoutMessage(failed: boolean, loaded: boolean): string {
  if (failed) return "Could not load forge connections. Pairing without a selection gives no checkout access.";
  if (loaded) return "No forge connections are available.";
  return "Loading forge connections…";
}
