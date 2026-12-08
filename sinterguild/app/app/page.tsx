"use client";

import { useEffect, useRef, useState } from "react";
import { initialScreen, mountScreen } from "../src/main";
import type { Screen } from "../src/main";

/** Hydrate the shell, then choose the entry screen from this browser's saved state. */
export default function Home() {
  const host = useRef<HTMLDivElement>(null);
  const [screen, navigate] = useState<Screen>();

  useEffect(() => navigate(initialScreen()), []);
  useEffect(() => {
    if (screen && host.current) return mountScreen(host.current, screen, navigate);
  }, [screen]);

  return <>
    {!screen && <p role="status">Opening SinterGuild…</p>}
    <div ref={host} />
  </>;
}
