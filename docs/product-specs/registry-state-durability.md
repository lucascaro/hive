---
issue: null
title: "Registry state durability: no silent loss, no wrong revival"
type: bug
complexity: S
priority: P1
stage: IMPLEMENT
---

# Registry state durability

## Problem
Expert review found four ways the registry can lose or corrupt state:
1. **Load fallback drops fields.** `load()` in `internal/registry/registry.go` builds `Entry` twice. The index loop around :1420 sets `awaitingChoice`. The "sessions on disk not in the index" scan loop around :1440-1460 hand-copies the struct literal and omits `awaitingChoice`, and possibly other fields; audit every field. Two triggers:
   - a crash between `persistEntryLocked` and `persistIndexLocked` (`create.go` ~:680/:684)
   - a corrupt `index.json`, whose read error is discarded

   Either way, a session parked on the user's worktree choice is revived as an ordinary session.
2. **Corrupt files are dropped silently.** `registry.go` load paths (~:1362, :1366, :1386, :1406, :1414, :1446) `continue` or `_ =` on read/parse errors.
   - A corrupt `project.json` makes the project vanish, and `MigrateOrphanSessions` moves its sessions to the default project.
   - A corrupt `session.json` makes the session vanish.
   - Nothing is logged.
3. **No fsync.** `writeAtomic` (`persist.go:111`) writes temp then rename, with no fsync of the file or the directory, and always uses the same `.tmp` name. After a power loss, `session.json` or `index.json` can come back empty. `archive.go:33-46` already has fsync helpers. Its comment says skipping fsync is "fine for an undo" (tombstones), which is a deliberate choice for that path only.
4. **Failed creates come back.** The `create.go` (~:675) rollback removes the entry from memory but leaves `session.json` on disk. The directory-scan loop then re-adopts a session whose creation failed.

## Desired behavior
1. A single `entryFromMeta(meta MetaFile) *Entry`, used by both load loops. A test fails if `MetaFile` gains a field that `entryFromMeta` does not carry: a reflection test, or a round-trip test over every field.
2. On load, an unreadable or unparseable state file (index, session, project):
   - is logged with path and error
   - is renamed to `<name>.corrupt-<unix-ts>` so it is preserved and not re-read
   - is never silently deleted

   Load then proceeds exactly as today minus that file. Expose a count of quarantined files so a later change can surface it in the UI. A log line is enough for now; don't add a wire field in this PR.
3. Durable writes for registry-owned *session, project and index* state: fsync the temp file, rename, then fsync the directory. Reuse the archive helpers instead of duplicating them.
   - Use a unique temp name (`os.CreateTemp` in the same dir), so two concurrent writers can't clobber each other's temp.
   - **Measure or reason about write frequency first.** On darwin, Go's `File.Sync` issues `F_FULLFSYNC`, which can cost milliseconds.
   - If some write path is high-frequency (for example order/index updates on every drag), state in the plan whether it gets fsync. If not, explain why loss is acceptable.
   - Keep tombstones' current behavior unless you find a reason to change it.
4. Create rollback, and kill, remove `session.json` first (before the directory), and log any removal error. A failed create can then never be re-adopted at boot.

## Success criteria
1. A test that writes a session with `AwaitingWorktreeChoice` and deletes or corrupts `index.json` reloads it still parked, not revived.
2. A test with a corrupt `project.json` shows the `.corrupt-*` file exists, a log line was written, and the project's sessions are not silently reassigned. If reassignment must still happen, it is logged.
3. `writeAtomic` callers produce fsynced writes. Test via an injected sync seam, as `archive.go` does.
4. A test where create fails after the entry is persisted shows no session at next `load()`.
5. Existing registry tests pass under `-race`: `go test -race ./internal/registry/...`.

## Non-goals
Schema versioning of state files. Surfacing corruption in the GUI.
