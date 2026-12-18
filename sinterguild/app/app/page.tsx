"use client";

import { Alert, Button } from "@r59q/sinterguild-ui/source";
import { useEffect, useState } from "react";
import { loadInitialScreen } from "../src/main";
import type { Screen } from "../src/main";
import { ScreenView } from "../src/screen-view";

/** Hydrate the shell, query auth status, and choose the entry screen. */
export default function Home() {
  const [screen, navigate] = useState<Screen>();
  const [attempt, retry] = useState(0);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    const controller = new AbortController();
    setFailed(false);
    void loadInitialScreen(controller.signal).then(next => {
      if (!controller.signal.aborted) navigate(next);
    }).catch(() => {
      if (!controller.signal.aborted) setFailed(true);
    });
    return () => controller.abort();
  }, [attempt]);

  if (failed) {
    return (
      <main className="access-panel">
        <h1>SinterGuild</h1>
        <Alert tone="error" title="Could not check sign-in status. Try again." />
        <Button onClick={() => retry(count => count + 1)}>Try again</Button>
      </main>
    );
  }

  return screen ? <ScreenView screen={screen} navigate={navigate} /> : <p role="status">Opening SinterGuild…</p>;
}
