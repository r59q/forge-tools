import { Alert, Button, IconRefresh, IconX, Separator, TextField } from "@r59q/sinterguild-ui/source";
import type { ChatMachine } from "../../../forge-chat/frontend/src/types.js";
import type { RepositoryIdentity } from "../../connection/src/repositories.js";
import { filterRepositories } from "../../connection/src/repository-selection.js";
import { checkoutAccessProblem } from "./chat-machines.js";
import { repositoryKey } from "./chat-repositories.js";
import type { ChatRepositoryListing } from "./chat-repositories.js";

/** Loading and loaded repository states for the inline picker. */
export type RepoPickerState = { state: "idle" | "loading" } | ChatRepositoryListing;

const repositoryMessages = {
  empty: "No repositories are visible to the connected forge accounts.",
  unconfigured: "The repository service is unconfigured.",
  failed: "Could not load repositories.",
};

interface PickerProps {
  repoState: RepoPickerState;
  machine?: ChatMachine;
  selectedKey: string;
  selectedRepository?: RepositoryIdentity;
  query: string;
  onQuery: (value: string) => void;
  onSelect: (key: string) => void;
  onReload: () => void;
  onClose: () => void;
}

/** Render a sleek inline searchable repository picker attached to the new-chat composer. */
export function ChatRepositoryPicker({
  repoState, machine, selectedKey, selectedRepository, query, onQuery, onSelect, onReload, onClose,
}: PickerProps) {
  if (repoState.state === "idle" || repoState.state === "loading") {
    return (
      <fieldset className="chat-picker-panel setup-fields" aria-label="Repository">
        <PickerHeader onReload={onReload} onClose={onClose} />
        <Alert tone="pending" title="Loading repositories…" />
      </fieldset>
    );
  }
  if (repoState.state !== "ready") {
    return (
      <fieldset className="chat-picker-panel setup-fields" aria-label="Repository">
        <PickerHeader onReload={onReload} onClose={onClose} />
        <Alert tone={repoState.state === "empty" ? "neutral" : "error"} title={repositoryMessages[repoState.state]} />
        <div>
          <Button type="button" variant="secondary" onClick={onReload}>
            <IconRefresh />
            <span>Reload repositories</span>
          </Button>
        </div>
      </fieldset>
    );
  }
  return (
    <ReadyRepositoryPicker
      repositories={repoState.repositories}
      machine={machine}
      selectedKey={selectedKey}
      selectedRepository={selectedRepository}
      query={query}
      onQuery={onQuery}
      onSelect={onSelect}
      onReload={onReload}
      onClose={onClose}
    />
  );
}

function PickerHeader({ onReload, onClose }: { onReload: () => void; onClose: () => void }) {
  return (
    <div className="chat-picker-header">
      <h3 className="chat-picker-title">Repository</h3>
      <div className="chat-picker-actions">
        <Button type="button" variant="ghost" size="sm" onClick={onReload}>
          <IconRefresh />
          <span>Reload repositories</span>
        </Button>
        <Button type="button" variant="ghost" size="icon" aria-label="Close repository picker" onClick={onClose}>
          <IconX />
        </Button>
      </div>
    </div>
  );
}

function ReadyRepositoryPicker({
  repositories, machine, selectedKey, selectedRepository, query, onQuery, onSelect, onReload, onClose,
}: Omit<PickerProps, "repoState"> & { repositories: readonly RepositoryIdentity[] }) {
  const filtering = query.trim().length > 0;
  const visible = filterRepositories(repositories, query);

  return (
    <fieldset className="chat-picker-panel setup-fields" aria-label="Repository">
      <PickerHeader onReload={onReload} onClose={onClose} />
      <Separator />
      <TextField
        label="Search repositories"
        type="search"
        placeholder="Filter by repository or source"
        value={query}
        onChange={event => onQuery(event.currentTarget.value)}
        onKeyDown={event => {
          if (event.key === "Enter") event.preventDefault();
        }}
        autoComplete="off"
        autoCapitalize="none"
        spellCheck={false}
      />
      <p className="repository-summary" aria-live="polite">
        {repositorySummary(repositories.length, visible.length, filtering, selectedRepository)}
      </p>
      <div className="repository-list chat-repository-list">
        <div className="repository-fieldset" role="radiogroup" aria-label="Repositories">
          {visible.length ? (
            visible.map(repository => {
              const key = repositoryKey(repository);
              const denied = Boolean(checkoutAccessProblem(machine, repository.sourceId));
              return (
                <label key={key} className="repository-choice">
                  <input
                    className="sg-focus"
                    type="radio"
                    name="repository"
                    value={key}
                    checked={selectedKey === key}
                    onChange={() => onSelect(key)}
                    onClick={onClose}
                    onKeyDown={event => {
                      if (event.key !== "Enter") return;
                      event.preventDefault();
                      onClose();
                    }}
                  />
                  <span>
                    <strong>{repository.path}</strong>
                    <small data-denied={denied ? "true" : undefined}>
                      Connection {repository.sourceId}{denied ? " · No checkout access on this machine" : ""}
                    </small>
                  </span>
                </label>
              );
            })
          ) : (
            <div className="repository-empty">
              <p role="status">No repositories match your search.</p>
              <Button type="button" variant="secondary" size="sm" onClick={() => onQuery("")}>Clear search</Button>
            </div>
          )}
        </div>
      </div>
    </fieldset>
  );
}

function repositorySummary(
  total: number, shown: number, filtering: boolean, selected?: RepositoryIdentity,
): string {
  const noun = total === 1 ? "repository" : "repositories";
  const counts = filtering ? `Showing ${shown} of ${total}` : `${total} ${noun}`;
  return selected ? `${counts} · Selected: ${selected.path}` : counts;
}
