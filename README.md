# Forge-Tools

Building blocks for forges: code sharing and collaboration platforms such as
GitHub, GitLab and Forgejo.

Use them to integrate with existing forges or to build new ones. Each tool is
useful on its own.

## Tools

| Tool                                              | Description                                                            |
| ------------------------------------------------- | ---------------------------------------------------------------------- |
| [forge-checkouts](forge-checkouts/)               | Persistent working copies, status and diffs.                           |
| [forge-actions](forge-actions/)                   | Pipelines, jobs, logs and artifacts across forges.                     |
| [forge-code](forge-code/)                         | Git content across forges: trees, files, diffs and commits.            |
| [forge-explorer](forge-explorer/)                 | Live worktree browsing, bounded search and embeddable code exploration. |
| [forge-symbols](forge-symbols/)                   | Definitions and references in source code, found with Tree-sitter.     |
| [forge-search](forge-search/)                     | Search documents, checkout files, issues and symbol definitions.    |
| [forge-agents](forge-agents/)                     | Headless Antigravity, Claude Code, Codex and Gemini CLI agents with one transcript. |
| [forge-chat](forge-chat/)                         | Live chat and session trees for forge-agents. |
| [forge-environments](forge-environments/)         | Rented compute, remote workloads, temporary demos and native forge environments. |
| [forge-flows](forge-flows/)                       | Reusable workflow blueprints, visual editor and event-driven orchestration across forge tools. |
| [forge-context](forge-context/library/)           | Repository locations, discovered concepts and activity in a chat session. |
| [forge-linker](forge-linker/)                     | Forge-wide auto-linking, backlinks and Obsidian-style link web.        |
| [forge-evidence](forge-evidence/)                 | Test results, screenshots and logs that back claims, kept in the repo. |
| [forge-review](forge-review/)                     | Fixed review snapshots, assignments and native or standalone feedback. |
| [forge-changes](forge-changes/)                   | Proposed code changes, discussion and merging across forges.           |
| [forge-issues](forge-issues/)                     | Issues and comments across forges.                                     |
| [forge-pipeprint](forge-pipeprint/)               | Pipeprint: one pipeline language compiled to and from every forge.     |
| [forge-reactor](forge-reactor/)                   | Forge events from webhooks and polls, delivered through RabbitMQ.      |
| [forge-connector](forge-connector/)               | Forge connections and authentication for every tool.                   |
| [forge-repositories](forge-repositories/)         | Repositories, branches and tags across forges.                         |
| [forge-tools-management](forge-tools-management/) | Web interface to connect forges and inspect forge-tools.               |
| [forge-users](forge-users/)                       | User accounts, OIDC and GitHub OAuth2 login, sessions, invites and allowlists. |

## Structure

```text
<tool>/
  library/    core features and business rules
  service/    microservice exposing the library over REST and gRPC
  frontend/   reusable HTML/TypeScript interface, when provided
  cli/        command-line tool, when provided
forge-core/   shared libraries
```

Each project builds, tests and deploys on its own.
Tools may have named services such as `broker/` and `proxy/` sharing one library.

## Examples

[examples/](examples/) runs the published images with Docker Compose and shows
how to use them with `curl` and Go.
[examples/fullstack/](examples/fullstack/) builds the services from source and
runs them together, including [SinterGuild](sinterguild/app/) for forge setup and chat.
[deploy/test/](deploy/test/) deploys them to the test environment.

## Contributing

Read [AGENTS.md](AGENTS.md). Its rules apply to agents and people alike.

## License

[MIT](LICENSE)
