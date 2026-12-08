"use client";

import { useEffect, useState } from "react";
import { initialScreen } from "../src/main";
import type { Screen } from "../src/main";
import { ScreenView } from "../src/screen-view";

/** Hydrate the shell, then choose the entry screen from this browser's saved state. */
export default function Home() {
  const [screen, navigate] = useState<Screen>();

  useEffect(() => navigate(initialScreen()), []);

  return screen ? <ScreenView screen={screen} navigate={navigate} /> : <p role="status">Opening SinterGuild…</p>;
}
