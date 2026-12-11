// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Spec 477: labels are derived from the binding data now. With no user
// keymap they must read exactly as the hand-written tables did — the
// fixture is that table's output, captured before the refactor.
import { describe, expect, it } from 'vitest';
import fixture from './fixtures/shortcuts-v0.json';
import { labelIn } from '../../src/lib/bindings.js';
import { paletteShortcuts, shortcutGroups } from '../../src/lib/shortcuts.js';

const EMPTY = {};

// Spec 544 re-keys three commands the pre-477 tables knew and adds the
// session finder, so with no keymap the labels differ from the frozen
// fixture in exactly these places. Anything else drifting still fails.
const REKEYED_544 = {
  mac: {
    'duplicate-session': '⌘K',
    'duplicate-session-choose-tool': '⇧⌘K',
    'command-palette': '⇧⌘P',
  },
  other: {
    'duplicate-session': 'Ctrl+K',
    'duplicate-session-choose-tool': 'Ctrl+Shift+K',
    'command-palette': 'Ctrl+Shift+P',
  },
} as const;
const FINDER_ROW_544 = {
  mac: { keys: '⌘P', label: 'Go to session' },
  other: { keys: 'Ctrl+P', label: 'Go to session' },
} as const;
// Spec 608 adds the sidebar Archived toggle's row, after "Toggle sidebar".
const ARCHIVED_ROW_608 = {
  mac: { keys: '⇧⌘A', label: 'Sidebar: show or hide archived sessions' },
  other: {
    keys: 'Ctrl+Alt+Shift+A',
    label: 'Sidebar: show or hide archived sessions',
  },
} as const;
// Spec 530 (re-enabled by the embed phase) adds the Workflows row, after
// "Worktrees in the active project".
const WORKFLOWS_ROW_530 = {
  mac: { keys: '⇧⌘R', label: 'Workflows: start and watch multi-agent runs' },
  other: {
    keys: 'Ctrl+Shift+R',
    label: 'Workflows: start and watch multi-agent runs',
  },
} as const;
type Row = { keys: string; label: string };
type Group = { title: string; items: Row[] };
// Spec 553 adds the menu bar's dictation HUD on macOS: its system-wide
// chord and the HUD's own fixed keys, as two trailing groups.
const DICTATION_553: Group[] = [
  {
    title: 'Global (system-wide)',
    items: [{ keys: '⌃⌥Space', label: 'Dictate into a session from any app' }],
  },
  {
    title: 'Dictation HUD (menu bar)',
    items: [
      { keys: '↩', label: 'Send to the target session' },
      { keys: '⇧↩', label: 'New line' },
      { keys: '↑↓', label: 'Change the target session' },
      { keys: 'Esc', label: 'Discard and close' },
    ],
  },
];
// The fixture with spec 544's deltas applied: re-keyed rows take their new
// keys and the finder's row follows the command palette's. Spec 608's
// archived-toggle row follows "Toggle sidebar".
function expectedGroups(name: 'mac' | 'other', groups: Group[]): Group[] {
  const byLabel: Record<string, string> = {
    'Duplicate session': REKEYED_544[name]['duplicate-session'],
    'Duplicate session (choose tool)':
      REKEYED_544[name]['duplicate-session-choose-tool'],
    'Command palette': REKEYED_544[name]['command-palette'],
  };
  const out = groups.map((g) => ({
    ...g,
    items: g.items.flatMap((r) => {
      const keys = byLabel[r.label] ?? r.keys;
      if (r.label === 'Command palette')
        return [{ ...r, keys }, FINDER_ROW_544[name]];
      if (r.label === 'Toggle sidebar')
        return [{ ...r, keys }, ARCHIVED_ROW_608[name]];
      if (r.label === 'Worktrees in the active project')
        return [{ ...r, keys }, WORKFLOWS_ROW_530[name]];
      return [{ ...r, keys }];
    }),
  }));
  return name === 'mac' ? [...out, ...DICTATION_553] : out;
}
const platforms = [
  ['mac', true],
  ['other', false],
] as const;

describe('labels match the pre-477 tables with no keymap', () => {
  for (const [name, isMac] of platforms) {
    const v0 = fixture[name];
    it(`help overlay groups (${name})`, () => {
      expect(shortcutGroups({ isMac })).toEqual(
        expectedGroups(name, v0.groups as Group[]),
      );
    });
    it(`palette label for every command (${name})`, () => {
      const ids = Object.keys(v0.palette);
      expect(ids.length).toBeGreaterThan(30);
      for (const id of ids) {
        // restart-session never had a key; move-* labelled the arrow
        // chords that now run them (D1).
        expect(labelIn(EMPTY, id, isMac), id).toBe(
          (REKEYED_544[name] as Record<string, string>)[id] ??
            (v0.palette as Record<string, string>)[id],
        );
      }
    });
    it(`no command gains a palette label it lacked (${name})`, () => {
      const now = paletteShortcuts({ isMac });
      const v0p = v0.palette as Record<string, string>;
      for (const [id, label] of Object.entries(now)) {
        if (id in v0p)
          expect(label, id).toBe(
            (REKEYED_544[name] as Record<string, string>)[id] ?? v0p[id],
          );
      }
    });
  }
});
