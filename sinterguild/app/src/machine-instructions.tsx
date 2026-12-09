import { CodeBlock, CopyField } from "@r59q/sinterguild-ui/source";
import { useEffect, useRef } from "react";
import type { MachineEnrollment } from "./machine-api.js";

/** Present gateway instructions and keep the code separate from public setup material. */
export function MachineInstructions({ material, name }: { material: MachineEnrollment; name: string }) {
  const heading = useRef<HTMLHeadingElement>(null);
  const { instructions, expiresAt, enrollmentCode } = material;
  const expiry = new Date(expiresAt).toLocaleTimeString(undefined, { timeZoneName: "short" });
  useEffect(() => heading.current?.focus(), [material]);
  return (
    <section className="client-card" aria-labelledby="pairing-title">
      <h2 id="pairing-title" className="sg-focus" ref={heading} tabIndex={-1}>Pair {name}</h2>
      {instructions ? (
        <>
          <h3>Prerequisites</h3>
          <ul className="machine-prerequisites">
            {instructions.prerequisites.map((item, index) => <li key={index}>{item}</li>)}
          </ul>
          <p>On the machine, save the Compose file as compose.yaml in its own directory. Run the commands from that directory.</p>
          <CodeBlock label="Compose file" copyLabel="Copy compose file" value={instructions.compose} />
          <CodeBlock label="Commands" copyLabel="Copy commands" value={instructions.commands} />
        </>
      ) : <p>This service did not supply a Compose file or commands. Use your worker’s setup instructions.</p>}
      <CopyField label="SinterGuild URL" copyLabel="Copy SinterGuild URL" value={instructions?.sinterGuildUrl ?? window.location.origin} />
      <p>Enter this single-use code in the worker’s private enrollment prompt before {expiry}.</p>
      <CopyField label="Enrollment code" copyLabel="Copy enrollment code" value={enrollmentCode} />
    </section>
  );
}
