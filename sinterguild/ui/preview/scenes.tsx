import { useState } from "react";
import {
  Alert, Button, CodeBlock, CopyField, Dialog, Menu, Message, MessageContent, MessageResponse, SelectField,
  StatusBadge, TextField, Tool, Trace,
} from "../src/index.js";

const demoToken = "fixture-chat-token";

export function SignIn() {
  const [result, setResult] = useState<"idle" | "error" | "success">("idle");

  return (
    <form className="grid gap-3" onSubmit={event => {
      event.preventDefault();
      const form = event.currentTarget;
      setResult(new FormData(form).get("token") === demoToken ? "success" : "error");
      form.reset();
    }}>
      <TextField
        label="Chat service token"
        name="token"
        type="password"
        autoComplete="off"
        hint={`Use ${demoToken} to sign in.`}
        error={result === "error" ? "The sample token was rejected." : undefined}
        required
      />
      <Button type="submit" className="justify-self-start">Open chats</Button>
      {result === "success" && <Alert title="Signed in" tone="success">The sample chats are ready.</Alert>}
    </form>
  );
}

const connections = {
  ready: { label: "Example Forge", repositories: ["acme/field-notes", "acme/workshop"] },
  loading: { label: "Slow Forge", repositories: [] },
  empty: { label: "Empty Forge", repositories: [] },
};

export function RepositoryPicker() {
  const [connection, setConnection] = useState<keyof typeof connections>("ready");
  const [selected, setSelected] = useState("");
  const [saved, setSaved] = useState("");
  const { repositories } = connections[connection];

  return (
    <div className="grid gap-3">
      <SelectField label="Forge connection" value={connection} onChange={event => {
        setConnection(event.currentTarget.value as keyof typeof connections);
        setSelected("");
        setSaved("");
      }}>
        {Object.entries(connections).map(([id, { label }]) => <option key={id} value={id}>{label}</option>)}
      </SelectField>
      <SelectField label="Repository" value={selected} disabled={!repositories.length} onChange={event => {
        setSelected(event.currentTarget.value);
        setSaved("");
      }}>
        <option value="">Choose a repository</option>
        {repositories.map(repo => <option key={repo}>{repo}</option>)}
      </SelectField>
      <Button
        disabled={!selected && connection !== "loading"}
        pending={connection === "loading"}
        pendingLabel="Loading repositories…"
        className="justify-self-start"
        onClick={() => setSaved(selected)}
      >
        Confirm repository
      </Button>
      {connection === "empty" && <Alert title="No repositories found">Choose a different forge connection.</Alert>}
      {saved && <Alert title="Repository selected" tone="success">{saved}</Alert>}
    </div>
  );
}

const commands = [
  "# On the sample machine, save the fixture as compose.yaml.",
  "docker compose -f compose.yaml config",
  "# The product prompts for a private enrollment code.",
].join("\n");

export function Machine() {
  return (
    <div className="grid gap-3">
      <ul className="m-0 grid list-none gap-2 p-0 text-sm">
        <li className="flex flex-wrap items-center justify-between gap-2">
          Workshop runner <StatusBadge tone="pending">Waiting for machine</StatusBadge>
        </li>
        <li className="flex flex-wrap items-center justify-between gap-2">
          Desk runner <StatusBadge tone="success">Connected</StatusBadge>
        </li>
        <li className="flex flex-wrap items-center justify-between gap-2">
          Spare runner <StatusBadge tone="error">Offline</StatusBadge>
        </li>
      </ul>
      <Dialog
        trigger={<Button variant="secondary" className="justify-self-start">View setup instructions</Button>}
        title="Workshop runner setup"
        description="Example Compose instructions for pairing a worker."
      >
        <CodeBlock label="Setup commands" value={commands} />
        <CopyField label="Enrollment code" value="preview-enrollment" copyLabel="Copy enrollment code" />
      </Dialog>
    </div>
  );
}

export function Chat() {
  const [view, setView] = useState<"chat" | "worktree" | "empty">("chat");

  return (
    <div className="grid gap-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="m-0 text-sm font-semibold">Review field notes</h3>
        <Menu label="Chat actions" actions={[
          { id: "worktree", label: "Show worktree", onSelect: () => setView("worktree") },
          { id: "resume", label: "Resume chat", disabled: true, onSelect: () => {} },
          { id: "close", label: "Close chat", onSelect: () => setView("empty") },
        ]} />
      </div>
      {view === "chat" && (
        <div className="grid gap-3">
          <Message from="user">
            <MessageContent from="user">
              <MessageResponse text="Check the field notes build status." plain />
            </MessageContent>
          </Message>
          <Trace summary="Read · field-notes.md" status="completed">
            <Tool name="Read" preview="field-notes.md" status="completed" input="field-notes.md" output="All checks green." />
          </Trace>
          <Message from="assistant">
            <MessageContent from="assistant">
              <MessageResponse text="The notes build cleanly with `npm test`." />
            </MessageContent>
          </Message>
          <Alert title="Machine offline" tone="error">The sample chat will resume when the worker reconnects.</Alert>
        </div>
      )}
      {view === "worktree" && <Alert title="Worktree">acme/field-notes · preview/review-notes</Alert>}
      {view === "empty" && <Alert title="No chat open">Open the sample chat to inspect its status.</Alert>}
      {view !== "chat" && <Button className="justify-self-start" onClick={() => setView("chat")}>Open sample chat</Button>}
    </div>
  );
}
