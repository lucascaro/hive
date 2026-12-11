---
type: security
bump: minor
---

Folder trust is now an explicit choice per project. A new project starts untrusted, so agents skip a repository's own hooks and MCP servers until you tick "Trust this folder's agent config" in the project settings; existing projects keep their trust, except one rooted at your home folder or a filesystem root. A worktree whose agent config (`.claude/` in any folder, `.mcp.json`, `.codex/`, `.pi/`, `.gemini/`, `.agents/`, `.claude-plugin/`) differs from the project's default branch is not trusted even in a trusted project, and a worktree that lost its trust this way is marked on its row until you decide. Codex and Pi, whose adapters can load a folder's config regardless, ask before starting in an untrusted folder, and the first agent session in an untrusted project says once what it is skipping.
