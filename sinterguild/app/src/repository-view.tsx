import { Alert, Button } from "@r59q/sinterguild-ui/source";
import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { listRepositories } from "../../connection/src/repositories.js";
import type { RepositoryIdentity } from "../../connection/src/repositories.js";
import { repositorySelectionKey, RepositorySelection } from "../../connection/src/repository-selection.js";
import { deploymentId } from "./main.js";
import { managementTransport } from "./management.js";

interface RepositoryViewProps {
  operator?: string;
  connected?: boolean;
  onConfirm: (repositories: readonly RepositoryIdentity[]) => void;
  onAdd: () => void;
}

const storageKey = repositorySelectionKey(deploymentId);
const messages = {
  empty: "No repositories are visible to the connected forge accounts.",
  unconfigured: "The repository service is unconfigured.",
  failed: "Could not load repositories.",
};

type Choices =
  | { state: "loading" | keyof typeof messages }
  | { state: "ready"; selection: RepositorySelection };

/** Load the operator's repositories and hand the confirmed identities to client setup. */
export function RepositoryView({ operator, connected, onConfirm, onAdd }: RepositoryViewProps) {
  const heading = useRef<HTMLHeadingElement>(null);
  const [attempt, retry] = useState(0);
  const [choices, setChoices] = useState<Choices>({ state: "loading" });

  useEffect(() => heading.current?.focus(), []);

  useEffect(() => {
    const request = new AbortController();
    void listRepositories(managementTransport(operator, request.signal)).then(listing => {
      if (request.signal.aborted) return;
      if (listing.state !== "ready") {
        setChoices(listing);
        return;
      }
      const selection = new RepositorySelection(listing.repositories, () => localStorage.getItem(storageKey));
      setChoices({ state: "ready", selection });
    });
    return () => request.abort();
  }, [attempt, operator]);

  function reload() {
    heading.current?.focus();
    setChoices({ state: "loading" });
    retry(count => count + 1);
  }

  return (
    <section className="access-panel" aria-labelledby="repository-heading">
      <h1 id="repository-heading" ref={heading} tabIndex={-1}>Select repositories</h1>
      {connected && <Alert tone="success" title="Forge connected" />}
      <RepositoryChoices choices={choices} onConfirm={onConfirm} reload={reload} />
      <Button variant="secondary" onClick={onAdd}>Add a forge connection</Button>
    </section>
  );
}

function RepositoryChoices({ choices, onConfirm, reload }: {
  choices: Choices;
  onConfirm: RepositoryViewProps["onConfirm"];
  reload: () => void;
}) {
  if (choices.state === "ready") return <SelectionForm selection={choices.selection} onConfirm={onConfirm} />;
  if (choices.state === "loading") return <Alert tone="pending" title="Loading repositories…" />;
  return (
    <>
      <Alert tone={choices.state === "empty" ? "neutral" : "error"} title={messages[choices.state]} />
      <Button variant="secondary" onClick={reload}>Reload repositories</Button>
    </>
  );
}

function checkedRepositories(selection: RepositorySelection) {
  return new Set(selection.repositories.filter(repository => selection.has(repository)));
}

function SelectionForm({ selection, onConfirm }: {
  selection: RepositorySelection;
  onConfirm: RepositoryViewProps["onConfirm"];
}) {
  const [checked, setChecked] = useState(() => checkedRepositories(selection));
  const [error, setError] = useState("");

  function confirm(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const repositories = selection.selected();
    if (!repositories.length) return;
    try {
      localStorage.setItem(storageKey, JSON.stringify(repositories));
    } catch {
      setError("Could not save your selection in this browser. Try again.");
      return;
    }
    onConfirm(repositories);
  }

  return (
    <form className="setup-fields" onSubmit={confirm}>
      <fieldset className="setup-fields" aria-label="Visible repositories">
        {selection.repositories.map(repository => (
          <label className="repository-choice" key={JSON.stringify([repository.sourceId, repository.path])}>
            <input
              className="sg-focus"
              type="checkbox"
              checked={checked.has(repository)}
              onChange={event => {
                selection.set(repository, event.currentTarget.checked);
                setChecked(checkedRepositories(selection));
              }}
            />
            <span><strong>{repository.path}</strong><small>Source {repository.sourceId}</small></span>
          </label>
        ))}
      </fieldset>
      <Button type="submit" disabled={!checked.size}>Confirm selection</Button>
      {error && <Alert tone="error" title={error} />}
    </form>
  );
}
