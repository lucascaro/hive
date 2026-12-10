// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// The sidebar's Archived section (spec 608): archived sessions, below
// every live one, newest first, each with a Restore button.
//
// The header IS the "Show archived" toggle, so there are not two
// controls (a toggle and a collapse chevron) for one bit of state. It is
// closed by default (store.showArchived, persisted), and with nothing
// archived the whole section renders nothing and its container
// collapses (#archived-sessions-sidebar:empty in archived.css).
//
// Archived sessions are not running, so they live in their own store
// slice: nav, ⌘B and the grid read appData().sessions and never see
// them.

import type { CSSProperties, ReactNode } from 'react';
import { toggleShowArchived, unarchiveSession } from '../app/archive.js';
import { useShortcutLabel } from '../app/bindings.js';
import type { ArchivedSessionInfo } from '../app/state.js';
import { relativeAge } from '../lib/ideas.js';
import { useAppStore } from '../store/store.js';
import { Icon } from './Icon.js';
import { agentCode } from './SessionRow.js';

// Newest first, whatever order the daemon sent. ISO-8601 UTC strings
// compare correctly as strings.
function newestFirst(list: readonly ArchivedSessionInfo[]) {
  return [...list].sort((a, b) =>
    a.archived_at < b.archived_at ? 1 : a.archived_at > b.archived_at ? -1 : 0,
  );
}

export function ArchivedSection(): ReactNode {
  const archived = useAppStore((s) => s.archived);
  const open = useAppStore((s) => s.showArchived);
  const key = useShortcutLabel('toggle-archived');
  if (archived.length === 0) return null;
  const label = `Archived (${archived.length})`;
  return (
    <>
      <button
        type="button"
        className="archived-sidebar__header"
        aria-expanded={open}
        aria-label={`${open ? 'Hide' : 'Show'} ${archived.length} archived session${archived.length === 1 ? '' : 's'}`}
        onClick={() => toggleShowArchived()}
      >
        <Icon name={open ? 'chevron-down' : 'chevron-right'} />
        <span className="archived-sidebar__title">{label}</span>
        {key ? <span className="archived-sidebar__key">{key}</span> : null}
      </button>
      {open ? (
        <ul className="archived-sidebar__list">
          {newestFirst(archived).map((a) => (
            <ArchivedSidebarRow key={a.session_id} a={a} />
          ))}
        </ul>
      ) : null}
    </>
  );
}

function ArchivedSidebarRow({ a }: { a: ArchivedSessionInfo }): ReactNode {
  const style = a.color
    ? ({ '--project-color': a.color } as CSSProperties)
    : undefined;
  const code = agentCode(a.agent);
  return (
    <li className="archived-sidebar__row" data-id={a.session_id} style={style}>
      <span className="archived-sidebar__swatch" />
      <span className="archived-sidebar__text">
        <span className="archived-sidebar__name">{a.name}</span>
        <span className="archived-sidebar__meta">
          {code ? (
            <span className="archived-sidebar__agent">{code}</span>
          ) : null}
          {a.project_name ? (
            <span className="archived-sidebar__project">{a.project_name}</span>
          ) : null}
          <span title={a.archived_at}>
            archived {relativeAge(a.archived_at) || 'recently'}
          </span>
        </span>
      </span>
      <button
        type="button"
        className="archived-sidebar__restore"
        title="Bring this session back"
        aria-label={`Restore ${a.name}`}
        onClick={() => unarchiveSession(a.session_id)}
      >
        Restore
      </button>
    </li>
  );
}
