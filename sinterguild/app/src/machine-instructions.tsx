import { Card, CodeBlock, CopyField } from "@r59q/sinterguild-ui/source";
import { useEffect, useRef } from "react";
import type { MachineEnrollment } from "./machine-api.js";

/** Present gateway instructions and keep the code separate from public setup material. */
export function MachineInstructions({ material, name }: { material: MachineEnrollment; name: string }) {
  const heading = useRef<HTMLHeadingElement>(null);
  const { instructions, expiresAt, enrollmentCode } = material;
  const expiry = new Date(expiresAt).toLocaleTimeString(undefined, { timeZoneName: "short" });
  useEffect(() => heading.current?.focus(), [material]);
  return (
    <Card role="region" aria-labelledby="pairing-title">
      <h2 id="pairing-title" className="sg-focus text-lg font-semibold tracking-tight" ref={heading} tabIndex={-1}>Pair {name}</h2>
      {instructions ? (
        <>
          <h3 className="text-sm font-semibold">Prerequisites</h3>
          <ul className="machine-prerequisites text-sm">
            {instructions.prerequisites.map((item, index) => <li key={index}>{item}</li>)}
          </ul>
          <p className="text-sm text-muted-foreground">
            On the machine, save the Compose file as compose.yaml in its own directory. Run the commands from that directory.
          </p>
          <CodeBlock label="Compose file" copyLabel="Copy compose file" value={instructions.compose} />
          <CodeBlock label="Commands" copyLabel="Copy commands" value={instructions.commands} />
        </>
      ) : <p className="text-sm text-muted-foreground">This service did not supply a Compose file or commands. Use your worker’s setup instructions.</p>}
      <CopyField label="SinterGuild URL" copyLabel="Copy SinterGuild URL" value={instructions?.sinterGuildUrl ?? window.location.origin} />
      <p className="text-sm text-muted-foreground">Enter this single-use code in the worker’s private enrollment prompt before {expiry}.</p>
      <CopyField label="Enrollment code" copyLabel="Copy enrollment code" value={enrollmentCode} />
    </Card>
  );
}
