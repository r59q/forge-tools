import { useState } from "react";
import { createRoot } from "react-dom/client";
import {
  Alert, Avatar, AvatarFallback, Badge, Button, Card, CardContent, CardHeader, CardTitle, Checkbox, CodeBlock,
  Collapsible, CollapsibleContent, CollapsibleTrigger, Command, CommandGroup, CommandInput, CommandItem, CommandList,
  Dialog, initialsFor, Label, Menu, Popover, PopoverContent, PopoverTrigger, SelectField, Separator, StatusBadge,
  Switch, Tabs, TabsContent, TabsList, TabsTrigger, TextField,
} from "@r59q/sinterguild-ui";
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
  const [autoMode, setAutoMode] = useState(false);
  const [approved, setApproved] = useState(false);
  const [commandChoice, setCommandChoice] = useState("");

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
      <Popover>
        <PopoverTrigger asChild>
          <Button variant="secondary">Open popover</Button>
        </PopoverTrigger>
        <PopoverContent aria-label="Worker details" className="p-3">
          <p>Popover panel content</p>
        </PopoverContent>
      </Popover>
      <Card>
        <CardHeader>
          <CardTitle>Nordic controls</CardTitle>
          <Badge variant="accent">Frost</Badge>
        </CardHeader>
        <CardContent>
          <div className="flex items-center gap-2">
            <Avatar><AvatarFallback>{initialsFor("Nordic Admin")}</AvatarFallback></Avatar>
            <Switch id="fixture-switch" checked={autoMode} onCheckedChange={setAutoMode} />
            <Label htmlFor="fixture-switch">Auto mode</Label>
          </div>
          <div className="flex items-center gap-2">
            <Checkbox id="fixture-check" checked={approved} onCheckedChange={value => setApproved(value === true)} />
            <Label htmlFor="fixture-check">Approve worker</Label>
          </div>
          <Separator />
          <Tabs defaultValue="one">
            <TabsList>
              <TabsTrigger value="one">Tab one</TabsTrigger>
              <TabsTrigger value="two">Tab two</TabsTrigger>
            </TabsList>
            <TabsContent value="one"><p>First tab body</p></TabsContent>
            <TabsContent value="two"><p>Second tab body</p></TabsContent>
          </Tabs>
          <Collapsible>
            <CollapsibleTrigger asChild>
              <Button variant="ghost" size="sm">Toggle details</Button>
            </CollapsibleTrigger>
            <CollapsibleContent>
              <p>Expanded detail row</p>
              <Command label="Filter items">
                <CommandInput placeholder="Search items…" />
                <CommandList>
                  <CommandGroup heading="Models">
                    <CommandItem value="neon" onSelect={() => setCommandChoice("Neon")}>Gemini Neon</CommandItem>
                  </CommandGroup>
                </CommandList>
              </Command>
            </CollapsibleContent>
          </Collapsible>
          {commandChoice && <output>Chosen: {commandChoice}</output>}
        </CardContent>
      </Card>
      <CodeBlock label="Setup commands" value={code} />
    </main>
  );
}

createRoot(document.getElementById("root")!).render(<Fixture />);
