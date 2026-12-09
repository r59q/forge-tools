import type { Metadata } from "next";
import type { ReactNode } from "react";
import "@r59q/sinterguild-ui/source.css";
import "../src/chat.css";
import "../src/styles.css";

export const metadata: Metadata = { title: "SinterGuild" };

/** Root document shared by the SinterGuild screens. */
export default function Layout({ children }: { children: ReactNode }) {
  return <html lang="en"><body>{children}</body></html>;
}
