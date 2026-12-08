import { createRoot } from "react-dom/client";
import { Chat, Machine, RepositoryPicker, SignIn } from "./scenes.js";
import "./styles.css";

const scenes = [
  { title: "Sign in", View: SignIn },
  { title: "Repository picker", View: RepositoryPicker },
  { title: "Machine connections", View: Machine },
  { title: "Chat", View: Chat },
];

function Preview() {
  return (
    <main className="min-h-dvh bg-background p-4 font-sans text-foreground sm:p-8">
      <div className="mx-auto max-w-5xl">
        <header className="mb-6">
          <h1 className="m-0 text-3xl font-semibold">SinterGuild controls preview</h1>
          <p className="mt-2 mb-0 text-muted-foreground">Synthetic data. All interactions stay in this browser.</p>
        </header>
        <div className="grid gap-4 md:grid-cols-2">
          {scenes.map(({ title, View }, index) => (
            <section
              key={title}
              aria-labelledby={`scene-${index}`}
              className="min-w-0 rounded-panel border border-solid border-border bg-card p-4 sm:p-6"
            >
              <h2 id={`scene-${index}`} className="mt-0 mb-4 text-lg font-semibold">{title}</h2>
              <View />
            </section>
          ))}
        </div>
      </div>
    </main>
  );
}

createRoot(document.getElementById("root")!).render(<Preview />);
