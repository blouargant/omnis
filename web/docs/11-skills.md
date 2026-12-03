# Skills

A **skill** is an authored playbook — a markdown file with YAML front matter —
that the leader can load on demand to specialise its behavior for a task.

## Anatomy

```yaml
---
name: my-skill
description: One-line description shown in list_skills output
---
# Skill content as markdown instructions
```

- The `name` is the identifier passed to `load_skill`.
- The `description` is what the leader sees when it inspects available skills
  with `list_skills` — it must be specific enough for the model to choose
  correctly without reading the body.
- The body is appended to the leader's system prompt when the skill is loaded.

## Where skills live

Skills are stored in `registry/skills/` directories and follow the same
three-layer lookup as config files. The first directory in this list that
contains the skill wins:

1. `.agents/registry/skills/` — project-local (highest priority).
2. `$OMNIS_HOME/registry/skills/` — per-user; written by the Web UI.
3. `/etc/omnis/registry/skills/` — system-wide install.

The Web UI **Skills** section writes new and edited skills to
`$OMNIS_HOME/registry/skills/` by default (override with
`OMNIS_SKILLS_REGISTRY_DIR`). Commit them to git yourself if you want them
tracked.

## Discovery

At agent startup the leader scans every layer for `SKILL.md` files and exposes
them through two tools:

- `list_skills` — returns the registry (`name`, `description`).
- `load_skill name=…` — injects the body into the working context.

The leader is instructed to call `list_skills` before tackling any unfamiliar
task, then `load_skill` for the best match.

In the web UI, loaded skills are listed in the **⚡ N skills** bar above the
composer rather than in the conversation (see *The Composer → Loaded skills*).

## Managing skills from the Web UI

Open **Settings → Skills & commands** and pick the **Skills** tab. Skills are
listed with where they come from (the layer they live in) and which agents use
them; agents that have no explicit skills list use every skill and are shown as
using "all skills".

- **New skill** creates one in your user layer. A name already used by a skill
  in any layer is refused (open that skill to edit it instead).
- **Upload archive** installs a `.zip` / `.tar.gz` skill bundle: pick a file, or
  drop it anywhere on the Skills tab. A name that already exists in any layer
  asks first; replacing a shipped or plugin skill keeps it on disk, hidden
  behind yours. A name defined by a project `.agents/skills` (which would keep
  winning) is refused. Archives are limited to 5 MiB.
- A **skill page** edits `SKILL.md` in a text box with a preview (raw HTML in the
  file is shown as text, not run). It lists the skill's other files and shows the
  agents that use the skill (open them from the Agents section to change which
  skills an agent has), the tool dependencies from `requires.json` (and whether
  each command is installed), and the skill's layer. If the file changed on disk
  since you opened it, Save tells you instead of overwriting.
- **Saving a skill that lives in a lower layer** (for example the system
  install) copies the **whole skill directory** — references, scripts and other
  files — into your user layer, then applies your edit to that copy. A skill in
  a directory searched before your user layer (a project `.agents/skills`) is
  edited in place.
- **Delete** only removes a copy in your user layer. If that copy shadows a
  skill of a lower layer, the action is **Revert** and the lower skill comes
  back (agents keep it). Deleting a skill agents still use asks first and
  unlinks it from them; a skill that is the only one in an agent's explicit
  list cannot be unlinked (an empty list would mean "all skills"). Skills in
  other layers are never deleted from here.

Skills published by MCP servers are shown on the **Connectors** page, not here.
Remote skill catalogues are browsed from **Registries**.

## Skill-contributed permissions

A skill may declare permission rules it needs (e.g. "allow `bash` for `git
status`"). These rules are merged read-only into the active permissions when
the skill is loaded and unmerged when the session ends. The **Permissions**
panel shows them in a separate, read-only block so they cannot be silently
overwritten.

A skill ships its permission rules in a **`permissions.json`** file next to its
`SKILL.md` (same `permissions.{allow,ask,deny}` shape as the global file).

## Tool dependencies (auto-install)

A skill that drives an external command-line tool can declare it as a
**dependency**, and omnis makes sure it is installed before the skill runs —
rather than leaving it to the model to remember to check. Dependencies are
listed in a **`requires.json`** file next to `SKILL.md`:

```json
{
  "requires": [
    { "command": "lit", "label": "LiteParse", "install": "pipx install liteparse" }
  ]
}
```

- `command` — the program that must be available (checked on your `PATH`).
- `install` — how to install it. Either a single command, or a per-OS object
  so the right one runs on each platform:
  `{ "linux": "apt-get install -y poppler-utils", "darwin": "brew install poppler" }`.
- `label` — optional friendly name shown in the prompt.

**What you'll see.** When the leader loads a skill whose tool is missing, an
**install prompt** appears in the session ("Install LiteParse? — `pip install
liteparse`"). Approve it and omnis runs the install (through the same Bash safety
floor as any command), then continues. The shipped `liteparse` skill works this
way, with the `pdf` skill (`pdftotext`) declared as its fallback.

**If you decline** — or the install fails — omnis does not pretend the tool ran:
it tells the leader the dependency is unavailable so it uses the skill's
documented fallback (or reports that the tool is required). Nothing is installed
without your approval.

> The same `requires` mechanism is available for **MCP servers** — see
> [MCP Servers](12-mcp.md).

## Skills vs. memory

Skills are **authored** playbooks: a human writes the body and installs it.
What the agent learns from you while you work — corrections, preferences,
decisions — goes into the collection's **memory** instead, saved by the agent
in the turn where it learns it. See
[Memory & Recall](20-learning-and-recall.md).
