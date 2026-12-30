# Workspace Agent Guide

This directory is an `agent-repos` multi-repo workspace (manifest: `agent-repos.yaml`). Before working inside any child repository, run `agent-repos context <repo-path>` to load its primary instructions (`AGENTS.md` / `CLAUDE.md`) and project-level skill index.

## Workspace Essentials

- **Discover repos**: use `agent-repos list --sort recent --limit 20` or `agent-repos catalog --json --compact` instead of blindly scanning the root directory.
- **Search code**: child repos are ignored by root `.gitignore`; use `agent-repos search [scope...] -- <rg-args>` across repos, or pass an exact repo path (`rg <pattern> <repo-path>`).
- **Per-repo Git & scripts**: run Git/build/test inside the target child repo, or use `git -C <repo-path> ...` / `agent-repos run`.
