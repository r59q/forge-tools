import type { Metadata } from "next";
import type { ReactNode } from "react";
import "../src/styles.css";
import "../src/chat.css";

export const metadata: Metadata = { title: "SinterGuild" };

/** Root document shared by the SinterGuild screens. */
export default function Layout({ children }: { children: ReactNode }) {
  return <html lang="en"><body suppressHydrationWarning>{children}</body></html>;
}
