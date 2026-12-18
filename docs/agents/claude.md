# Claude Code (`--agent claude`)

The agent adapter for [Claude Code](https://docs.anthropic.com/en/docs/claude-code), in `internal/agent/claude.go`. `mergepace work --agent claude --print` shows exactly what runs on each tier.

## Install and sign in

- Check: `claude --version`. When it fails, `mergepace work` at a terminal stops and prints the two commands below.
- Signed in: `claude auth status` (it fails until you sign in; its output is never shown or sent). Without a terminal the worker waits instead, offered nothing, and checks again every minute.
- Install: `npm install -g @anthropic-ai/claude-code`
- Sign in: run `claude` once in a terminal and follow its sign-in. The sign-in stays with you on that machine; Mergepace never sees it.

## What runs

```sh
claude -p --output-format json <defaults> <--args> <tier preset> -- "<task>"
```

`-p --output-format json` is always there: it runs one start headless and prints the result the worker reads usage from. The task is the last argument, after `--`.

**Headless defaults** (what they are for: [Workers](../worker.md#run-it)):

```
--permission-mode acceptEdits --allowedTools Read,Edit,Write,Glob,Grep,Bash
```

They don't limit the network, and `Bash` can run any command in the start's folder: run the worker in its own VM or container. Replace them with `--agent-args "<args>"` (or `"agent-args"` in the settings file); `--agent-args ""` passes none. If `--args` or a `--<tier>` sets `--allowedTools` (or `--allowed-tools`), `--permission-mode` or `--settings`, the worker refuses to start: the two would add up and could allow more than you meant, so put those options in `--agent-args` instead. The defaults' `--allowedTools` also adds to the `permissions` allow list in Claude Code's own settings files (such as `~/.claude/settings.json` and the repository's `.claude/settings.json`), and `--permission-mode acceptEdits` replaces the mode set there.

**"Looser:"** Before the worker starts, `mergepace work` (and `--print`, and `mergepace setup --service`) lists under "Looser:" what your arguments allow beyond these defaults: a permission mode other than `acceptEdits`, `default`, `plan` or `dontAsk`, `--dangerously-skip-permissions`, tools beyond the defaults' (`Bash(git:*)` counts as within `Bash`), `--add-dir`, `--settings`, `--mcp-config`, `--agent-args` that leave out `--permission-mode` or `--allowedTools` (Claude Code's own settings then decide, which Mergepace can't compare), and any option the adapter doesn't know (it counts as looser). See [Workers](../worker.md).

**Tier presets** (Claude Code's stable model aliases, so a new model needs no Mergepace release):

| Tier | Preset |
|---|---|
| light | `--model haiku` |
| standard | `--model sonnet` |
| strong | `--model opus` |

The worker serves `standard` unless you say otherwise: `--tiers light,standard,strong` serves those tiers with the presets. `--light`, `--standard` or `--strong "<args>"` replace that tier's preset (and serve it). `--args "<args>"` come before the preset, for every tier, so a tier's own `--model` wins. If `--args` sets `--model`, the presets are left out and every tier without its own `--<tier>` runs on your model.

## Usage

The worker reads the tokens, cost and model from the JSON result `claude -p` prints, and reports them for the start ([usage](../usage.md)).
