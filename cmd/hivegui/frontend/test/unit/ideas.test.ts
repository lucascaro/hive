// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

import { describe, it, expect } from 'vitest';
import {
  ideaPrompt,
  ideaTextBytes,
  ideaTextTooLong,
  MAX_IDEA_TEXT,
  relativeAge,
} from '../../src/lib/ideas.js';
import {
  addIdea,
  appStore,
  ideaForSession,
  openIdeasOf,
  removeIdea,
  resetStore,
  setIdeas,
  updateIdea,
} from '../../src/store/store.js';
import type { IdeaInfo } from '../../src/app/state.js';

const NOW = Date.parse('2026-09-05T12:00:00Z');
const ago = (ms: number) => new Date(NOW - ms).toISOString();

describe('relativeAge', () => {
  it('picks the coarsest unit that fits', () => {
    expect(relativeAge(ago(5_000), NOW)).toBe('just now');
    expect(relativeAge(ago(90_000), NOW)).toBe('1m ago');
    expect(relativeAge(ago(3 * 3600_000), NOW)).toBe('3h ago');
    expect(relativeAge(ago(50 * 3600_000), NOW)).toBe('2d ago');
  });

  it('switches to weeks, months and years for old timestamps', () => {
    const DAY = 86_400_000;
    expect(relativeAge(ago(13 * DAY), NOW)).toBe('13d ago');
    expect(relativeAge(ago(14 * DAY), NOW)).toBe('2w ago');
    expect(relativeAge(ago(59 * DAY), NOW)).toBe('8w ago');
    expect(relativeAge(ago(60 * DAY), NOW)).toBe('2mo ago');
    expect(relativeAge(ago(364 * DAY), NOW)).toBe('12mo ago');
    expect(relativeAge(ago(365 * DAY), NOW)).toBe('1y ago');
    expect(relativeAge(ago(800 * DAY), NOW)).toBe('2y ago');
  });

  it('does not render a negative age for a daemon clock that is ahead', () => {
    expect(relativeAge(new Date(NOW + 5_000).toISOString(), NOW)).toBe(
      'just now',
    );
  });

  it('renders nothing for an unparseable timestamp', () => {
    expect(relativeAge('not a date', NOW)).toBe('');
  });
});

function idea(over: Partial<IdeaInfo> = {}): IdeaInfo {
  return {
    id: 'i1',
    project_id: 'p1',
    kind: 'idea',
    text: 'a note',
    status: 'open',
    created: ago(1000),
    updated: ago(1000),
    ...over,
  };
}

describe('idea text limit', () => {
  it('measures UTF-8 bytes, not UTF-16 code units', () => {
    // The daemon bounds bytes (wire.MaxIdeaText). A maxLength on the
    // textarea would count code units and let this through.
    expect(ideaTextBytes('é')).toBe(2);
    expect(ideaTextBytes('🐝')).toBe(4);
    expect(ideaTextBytes('abc')).toBe(3);
  });

  it('rejects only past the cap, and measures the trimmed text', () => {
    expect(ideaTextTooLong('a'.repeat(MAX_IDEA_TEXT))).toBe(false);
    expect(ideaTextTooLong('a'.repeat(MAX_IDEA_TEXT + 1))).toBe(true);
    // Trailing whitespace is trimmed before the wire, so it must not
    // be what tips a note over.
    expect(ideaTextTooLong('a'.repeat(MAX_IDEA_TEXT) + '   ')).toBe(false);
    // A note of 2-byte characters is over at half the character count.
    expect(ideaTextTooLong('é'.repeat(MAX_IDEA_TEXT / 2 + 1))).toBe(true);
  });
});

describe('idea store', () => {
  it('keeps the list newest-first however entries arrive', () => {
    resetStore();
    setIdeas([
      idea({ id: 'old', created: ago(10 * 3600_000) }),
      idea({ id: 'new', created: ago(60_000) }),
    ]);
    addIdea(idea({ id: 'mid', created: ago(3600_000) }));
    expect(appStore.getState().ideas.map((i) => i.id)).toEqual([
      'new',
      'mid',
      'old',
    ]);
  });

  it('orders same-second ideas by id rather than unstably', () => {
    // A burst of `hived idea add` lands several ideas in the same
    // second; a comparator that never returns 0 lets them swap places
    // on every re-sort, moving a row under the cursor.
    resetStore();
    const same = ago(1000);
    setIdeas([
      idea({ id: 'c', created: same }),
      idea({ id: 'a', created: same }),
      idea({ id: 'b', created: same }),
    ]);
    const first = appStore.getState().ideas.map((i) => i.id);
    expect(first).toEqual(['a', 'b', 'c']);
    // Re-sorting through another entry point must not reshuffle them.
    addIdea(idea({ id: 'd', created: ago(10) }));
    expect(appStore.getState().ideas.map((i) => i.id)).toEqual([
      'd',
      'a',
      'b',
      'c',
    ]);
  });

  it('treats an update for an unknown idea as an add', () => {
    resetStore();
    updateIdea(idea({ id: 'unseen' }));
    expect(appStore.getState().ideas.map((i) => i.id)).toEqual(['unseen']);
  });

  it('drops a removed idea and ignores an unknown removal', () => {
    resetStore();
    setIdeas([idea({ id: 'i1' }), idea({ id: 'i2' })]);
    removeIdea('nope');
    expect(appStore.getState().ideas).toHaveLength(2);
    removeIdea('i1');
    expect(appStore.getState().ideas.map((i) => i.id)).toEqual(['i2']);
  });

  it('counts only this project’s ideas that are not done', () => {
    const list = [
      idea({ id: 'a', project_id: 'p1', status: 'open' }),
      idea({ id: 'b', project_id: 'p1', status: 'started' }),
      idea({ id: 'c', project_id: 'p1', status: 'done' }),
      idea({ id: 'd', project_id: 'p2', status: 'open' }),
    ];
    expect(openIdeasOf(list, 'p1').map((i) => i.id)).toEqual(['a', 'b']);
  });
});

describe('ideaPrompt', () => {
  it('tells the agent what to do, not just what was noticed', () => {
    // A bare "Idea: the grid loses focus" is a label. The agent gets a
    // one-line note and no task, so it guesses — usually by editing
    // code off something that was never a specification.
    const p = ideaPrompt({ kind: 'idea', text: 'the grid loses focus' });
    expect(p).toContain('propose a plan before changing any code');
    // The note survives verbatim, at the end, as the subject.
    expect(p.endsWith('the grid loses focus')).toBe(true);
  });

  it('picks the verb from the kind', () => {
    expect(ideaPrompt({ kind: 'bug', text: 'x' })).toContain(
      'find the root cause',
    );
    expect(ideaPrompt({ kind: 'feedback', text: 'x' })).toContain(
      'whether it is worth doing',
    );
  });

  it('keeps a multi-line note intact rather than flattening it', () => {
    // Asserted with real multi-line text, not 'x': the note is
    // interpolated verbatim and the capture sheet takes ⇧Enter, so
    // this is the ordinary case, not a corner. Claude and Pi receive
    // the prompt as argv and handle newlines fine; flattening for the
    // typed path is the daemon's job (typedPrompt in
    // internal/registry/create.go), and doing it here as well would
    // strip paragraph breaks from the agents that can use them.
    const note = 'first paragraph\n\nsecond paragraph';
    for (const kind of ['idea', 'bug', 'feedback', 'epic']) {
      expect(ideaPrompt({ kind, text: note })).toContain(note);
    }
    // The verb itself never introduces a break.
    const p = ideaPrompt({ kind: 'bug', text: 'x' });
    expect(p).not.toContain('\n');
  });

  it('falls back to the idea verb for a kind it does not recognise', () => {
    expect(ideaPrompt({ kind: 'epic', text: 'x' })).toContain(
      'An idea was captured',
    );
  });
});

describe('ideaForSession', () => {
  const list = [
    idea({ id: 'a', session_id: 's1' }),
    idea({ id: 'b', session_id: 's2' }),
    idea({ id: 'c' }),
  ];

  it('finds the idea a session was started from', () => {
    expect(ideaForSession(list, 's2')?.id).toBe('b');
  });

  it('has no answer for a session that came from nowhere', () => {
    expect(ideaForSession(list, 's9')).toBeUndefined();
  });

  it('never matches the ideas that have no session', () => {
    // '' is what a row passes for "no session id at all"; matching it
    // against the unstarted ideas would put the glyph on every row.
    expect(ideaForSession(list, '')).toBeUndefined();
  });
});
