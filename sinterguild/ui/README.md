# SinterGuild UI

Shared shadcn/ui-style React controls built on Radix UI and `cmdk` primitives
(`Button`, `Card`, `Badge`, `Dialog`, `DropdownMenu`, `Popover`, `Command`,
`Switch`, `Checkbox`, `Tabs`, `Collapsible`, `Separator`, `Avatar`, `Label`,
`Input`, `Textarea`), AI Elements for chat interfaces, and a Tailwind v4
**Nordic Frost** theme with automatic light and dark modes (`prefers-color-scheme`).

## Build and test

From this directory with Node.js 24:

```sh
npm ci --ignore-scripts
npm run lint
npm run build
npx playwright install chromium
npm test
```

The tests use headless Chromium and a local Vite fixture with synthetic data.
Set `SINTERGUILD_CHROMIUM` to use an existing Chromium executable.

## Use from Next.js or Vite

Build this package before installing it from the local directory or an
`npm pack` tarball. The consuming project supplies React and React DOM 19.
Import the compiled stylesheet once in the Next.js root layout or Vite entry
point. It includes the styles used by the controls and skips Tailwind Preflight.

```tsx
import { Button, CodeBlock, TextField } from "@r59q/sinterguild-ui";
import "@r59q/sinterguild-ui/styles.css";
```

Tailwind consumers can also import `@r59q/sinterguild-ui/theme.css` from their
own Tailwind stylesheet to generate utilities using the shared tokens.

The SinterGuild app installs the local package with `install-links=true`.
It compiles `@r59q/sinterguild-ui/source` and processes
`@r59q/sinterguild-ui/source.css` with Tailwind during its own build.

- Use `TextField` and `SelectField` with a visible `label` and optional `hint` and
  `error` messages. They accept native form attributes.
- Set `pending` and `pendingLabel` on a `Button` during an action. Use `Alert` for
  feedback and `StatusBadge` for a visible state.
- Give `Dialog` a title, description, and a ref-capable trigger such as
  `<Button>Settings</Button>`. `Menu` takes a visible label and a list of actions.
  Use `Popover`, `PopoverTrigger`, `PopoverContent`, and `PopoverAnchor` for
  trigger-anchored floating panels with automatic viewport collision handling.
- Use `CopyField` for single-line values and `CodeBlock` for multiline text.
  Both copy the original string and select the field if clipboard access fails.
- Use AI Elements (`Conversation`, `Message`, `MessageResponse`, `Trace`,
  `Reasoning`, `Tool`, `UsageSummary`, `Confirmation`, and `PromptInput`) to
  compose chat threads, agent execution traces, approval prompts, and prompt
  composers.
