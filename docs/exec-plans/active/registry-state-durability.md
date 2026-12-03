# Registry state durability

- **Spec:** [docs/product-specs/registry-state-durability.md](../../product-specs/registry-state-durability.md)
- **Issue:** none
- **Stage:** IMPLEMENT
- **Status:** active

## Summary

Four registry state-loss bugs: the load directory-scan fallback drops
`awaitingChoice`; corrupt state files vanish silently; `writeAtomic` never
fsyncs and reuses one `.tmp` name; a failed create leaves `session.json` for
the next boot to re-adopt.

## Steps

1. `entryFromMeta` / `metaFromEntry` in `registry.go`; both load loops use `entryFromMeta`.
2. `readState` (`persist.go`): a missing file is silent; any other read or parse error is logged, renamed to `<name>.corrupt-<unix-ts>`, and counted (`QuarantinedCount`). Never deletes.
3. One `writeFile(path, data, durable)`: `os.CreateTemp` in the same dir; when durable, `syncFile` before the rename and `syncDir` after it (the seams from `archive.go`). `writeDurable` (archive) and `writeAtomic` are thin wrappers.
4. `removeSessionDir`: remove `session.json` first, log errors, then `RemoveAll`. Used by create rollback, parked-entry removal and kill.

## fsync decision (every caller audited)

| Caller | Frequency | Decision |
|---|---|---|
| `persistEntryLocked` -> `session.json` (`writeJSONDurable`) | user actions: create, rename, color, resolve worktree choice, agent-session-id capture (once per session), project reassign | fsync |
| `persistIndexLocked` -> sessions `index.json` | create, kill, restore, reorder (one write per drop or keypress) | fsync |
| `persistProjectLocked`, `persistProjectIndexLocked` | project create/rename/recolor/reorder/delete | fsync |
| `writeArchiveLocked` (`writeDurable`) | archive | already fsynced |
| `closed.go` tombstone (`writeJSON`) | every kill | no fsync, as before: an undo record |
| `ideas.go` (3), `pins.go` (2), `hud.go` dictation settings | user edits, never per output byte | no fsync: outside the spec's scope (session, project, index state); losing one costs a re-entry, not a session |

No registry write fires per PTY output byte or per phase tick (phase changes
are not persisted). The hottest path is reorder, one write per user gesture;
F_FULLFSYNC on darwin costs milliseconds, which a human drag does not notice.
So no session/project/index write is exempted. Not benchmarked: this is
reasoning from call sites.

All writes now use unique temp names (`session.json.tmp-*`), including the
non-fsynced ones.

## Files

`internal/registry/{persist,archive,registry,create}.go`, `durability_test.go`.

## Test strategy

`durability_test.go`: field round-trip by reflection over `MetaFile`; parked
session with index missing or corrupt stays parked; corrupt project, session
and index are quarantined, logged and counted, and sessions are not reassigned;
sync seam counts (1 file + 1 dir per durable write, 0 for `writeJSON`); a
failed create leaves no `session.json` (mutation-checked) and is not adopted
by `load()`. Run `go test -race ./internal/registry/...`.

## Risks

- `Open` on a state dir with corrupt files renames them; a second run no longer sees them. Intended.
- Sessions of a quarantined project: the sidebar lists sessions only under known projects, so MigrateOrphanSessions now also moves sessions naming an unknown project to the default project, logging session id and old project id (also the quarantined file directory name).
- load() sweeps *.json.tmp-* leftovers from crashes in the sessions and projects trees.

## PR convergence ledger
