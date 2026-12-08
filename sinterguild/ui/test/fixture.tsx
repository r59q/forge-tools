import { useState } from "react";
import { createRoot } from "react-dom/client";
import { Alert, Button, CodeBlock, Dialog, Menu, SelectField, StatusBadge, TextField } from "@r59q/sinterguild-ui";
import "@r59q/sinterguild-ui/styles.css";

const code = `name: synthetic\r\n  literal: <img src=x onerror=alert(1)>\n\t${"x".repeat(240)}  \n`;

function Fields() {
  const [submitted, setSubmitted] = useState(false);

  return (
    <form onSubmit={event => {
      event.preventDefault();
      setSubmitted(true);
    }} style={{ display: "grid", gap: "var(--spacing)" }}>
      <TextField label="Worker name" hint="Use a short name." error="Name is required." />
      <TextField label="Locked name" value="Synthetic" disabled />
      <SelectField label="Region" hint="Choose a test region." defaultValue="north">
        <option value="north">North</option>
        <option value="south">South</option>
      </SelectField>
      <Button type="submit" pending={submitted} pendingLabel="Saving…">Save</Button>
      <Button disabled>Unavailable</Button>
    </form>
  );
}

function Fixture() {
  const [selection, setSelection] = useState("No action chosen");

  return (
    <main style={{ display: "grid", gap: "calc(var(--spacing) * 4)", maxWidth: "38rem", marginInline: "auto" }}>
      <Fields />
      <Alert title="Could not connect" tone="error">Check the synthetic address.</Alert>
      <Alert title="Connection saved" tone="success" />
      <StatusBadge tone="pending">Waiting</StatusBadge>
      <Dialog
        trigger={<Button>Open settings</Button>}
        title="Worker settings"
        description="Edit the synthetic worker."
      >
        <TextField label="Display name" />
        <CodeBlock label="Dialog commands" value={code.repeat(8)} />
      </Dialog>
      <Menu label="Worker actions" actions={[
        { id: "inspect", label: "Inspect", onSelect: () => setSelection("Inspected") },
        { id: "delete", label: "Delete", disabled: true, onSelect: () => setSelection("Deleted") },
        { id: "archive", label: "Archive", onSelect: () => setSelection("Archived") },
      ]} />
      <output>{selection}</output>
      <CodeBlock label="Setup commands" value={code} />
    </main>
  );
}

createRoot(document.getElementById("root")!).render(<Fixture />);
