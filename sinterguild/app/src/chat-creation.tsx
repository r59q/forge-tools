import { Alert, Button, SelectField, TextField } from "@r59q/sinterguild-ui/source";
import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { billingMethod } from "../../../forge-chat/frontend/src/credentials.js";
import { clientEfforts } from "../../../forge-chat/frontend/src/format.js";
import type { ChatSession } from "../../../forge-chat/frontend/src/session.js";
import type { ChatMachine, ChatReadiness, NewAgent } from "../../../forge-chat/frontend/src/types.js";
import { checkoutAccessProblem } from "./chat-machines.js";
import type { ChatWorkspaceOptions } from "./chat-workspace.js";

type Choices = Pick<ChatWorkspaceOptions, "machines" | "repositories">;

function useReadiness(machines: Choices["machines"], id: string, revision: number): ChatReadiness {
  const [loaded, setLoaded] = useState<{ id: string; revision: number; result: ChatReadiness }>();
  useEffect(() => {
    if (!id) return;
    const controller = new AbortController();
    void machines.readiness(id, controller.signal).catch(() => ({
      clients: [], message: "Could not check client readiness. Try refreshing.",
    })).then(result => {
      if (!controller.signal.aborted) setLoaded({ id, revision, result });
    });
    return () => controller.abort();
  }, [machines, id, revision]);
  if (loaded?.id === id && loaded.revision === revision) return loaded.result;
  return { clients: [], message: id ? "Checking client readiness…" : "Choose a machine to check client readiness." };
}

/** Choose a repository and a ready client on a specific machine before creating a session. */
export function ChatCreation({ repositories, machines, session }: Choices & { session: ChatSession }) {
  const [machine, setMachine] = useState(machines.choices.length === 1 ? machines.choices[0]!.id : "");
  const [revision, refresh] = useState(0);
  const [choice, setChoice] = useState(0);
  const [repositoryIndex, setRepositoryIndex] = useState<number>();
  const [pending, setPending] = useState(false);
  const details = useRef<HTMLDetailsElement>(null);
  const { clients, message } = useReadiness(machines, machine, revision);
  const client = clients[choice];
  const selectedMachine = machines.choices.find(({ id }) => id === machine);
  const selectedRepository = repositoryIndex !== undefined ? repositories[repositoryIndex] : undefined;
  const checkoutIssue = checkoutAccessProblem(selectedMachine, selectedRepository?.sourceId);

  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const data = new FormData(event.currentTarget);
    const index = data.get("repository");
    const repository = index !== null && repositories[Number(index)];
    if (!repository || !client || pending || checkoutAccessProblem(selectedMachine, repository.sourceId)) return;
    const spec: NewAgent = {
      client: client.client, credentialSource: client.credentialSource, machineId: machine,
      model: String(data.get("model") ?? "").trim(), effort: String(data.get("effort") ?? ""),
      workspace: { kind: "checkout", repository: { source: repository.sourceId, path: repository.path } },
    };
    if (client.client === "claude" && data.has("ask")) spec.policy = { mode: "read_only", ask: true };
    setPending(true);
    const ok = await session.create(spec);
    setPending(false);
    if (ok && details.current) {
      details.current.open = false;
      details.current.querySelector("summary")?.focus();
    }
  }

  return (
    <details ref={details} className="chat-card">
      <summary>New chat</summary>
      <form className="chat-stack" onSubmit={create}>
        <fieldset className="setup-fields" disabled={pending}>
          <SelectField label="Machine" value={machine} onChange={event => { setChoice(0); setMachine(event.target.value); }}>
            {machines.choices.length !== 1 && <option value="">Choose a machine</option>}
            {machines.choices.map(({ id, label }) => <option key={id} value={id}>{label}</option>)}
          </SelectField>
          <p role="status">{message}</p>
          {checkoutIssue && <Alert tone="error" title={checkoutIssue} />}
          <Button variant="secondary" disabled={!machine} onClick={() => { setChoice(0); refresh(revision + 1); }}>
            Refresh machine readiness
          </Button>
          <SelectField label="Client and billing method" value={choice} disabled={!clients.length}
            onChange={event => setChoice(Number(event.target.value))}>
            {clients.map(({ label, credentialSource }, i) =>
              <option key={i} value={i}>{label} · {billingMethod(credentialSource)}</option>)}
          </SelectField>
          <Repositories
            repositories={repositories}
            machine={selectedMachine}
            selected={repositoryIndex}
            select={setRepositoryIndex}
          />
          <AgentOptions client={client?.client ?? ""} />
        </fieldset>
        <Button type="submit" disabled={!repositories.length || !client || Boolean(checkoutIssue)} pending={pending} pendingLabel="Creating chat…">
          Create chat
        </Button>
      </form>
    </details>
  );
}

interface RepositoriesProps extends Pick<Choices, "repositories"> {
  machine?: ChatMachine;
  selected?: number;
  select: (index: number) => void;
}

function Repositories({ repositories, machine, selected, select }: RepositoriesProps) {
  return (
    <fieldset className="setup-fields"><legend>Repository</legend>
      {!repositories.length && <Alert title="Complete repository setup to create a chat." />}
      {repositories.map(({ path, sourceId }, index) => {
        const denied = Boolean(checkoutAccessProblem(machine, sourceId));
        return (
          <label key={index} className="repository-choice">
            <input
              type="radio" name="repository" value={index} required
              checked={selected === index} onChange={() => select(index)}
            />
            <span>
              <strong>{path}</strong>
              <small>Connection {sourceId}{denied ? " · No checkout access on this machine" : ""}</small>
            </span>
          </label>
        );
      })}
    </fieldset>
  );
}

function AgentOptions({ client }: { client: string }) {
  const efforts = clientEfforts(client);
  return (
    <details><summary>Agent options</summary>
      <div className="chat-stack">
        <TextField label="Model" name="model" placeholder="Client default" />
        <SelectField key={client} label="Effort" name="effort" disabled={!efforts.length} defaultValue="">
          <option value="">Client default</option>
          {efforts.map(value => <option key={value}>{value}</option>)}
        </SelectField>
        {client === "claude" && <label className="repository-choice"><input type="checkbox" name="ask" />Ask for tool permission</label>}
      </div>
    </details>
  );
}
