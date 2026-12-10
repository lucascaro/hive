// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Explicit folder trust (spec explicit-folder-trust): the dialogs and
// the once-per-project banner. Policy lives in lib/folder-trust.ts.
import {
  CreateSession,
  SetProjectFolderTrust,
  SetSessionKind,
  TrustWorktree,
} from '../bridge.js';
import {
  TRUST_NOTICE_KEY,
  markTrustNoticeSeen,
  projectTrusted,
  trustNoticeSeen,
  untrustedConfirmBullets,
} from '../lib/folder-trust.js';
import { appStore, hideBanner, setBanner } from '../store/store.js';
import { reportFailure } from './dom.js';
import { openChoiceDialog } from './modals/choice-dialog.js';

// Live read of the store, never a cached snapshot (see undo-close.ts).
const appData = () => appStore.getState();

/**
 * Asks before a Codex or Pi ACP session starts in an untrusted folder.
 * Esc and any unrelated dismissal cancel. Raised by the user's own
 * launch, Enter runs the affirmative answer (AGENTS.md). Raised by a
 * daemon refusal (`afterRefusal`), it opens after an async gap while the
 * user may still be typing, so Enter stays on Cancel and its hint is
 * hidden; Tab reaches Start anyway.
 */
export async function confirmUntrustedStart(
  agentId: string,
  agentName: string,
  afterRefusal = false,
): Promise<boolean> {
  const answer = await openChoiceDialog({
    title: `Start ${agentName || agentId} in a folder you have not trusted?`,
    bullets: untrustedConfirmBullets(agentId),
    note: 'To stop asking, trust the folder in the project settings.',
    choices: [
      { label: 'Cancel', value: 'cancel' },
      { label: 'Start anyway', value: 'start', danger: true },
    ],
    ...(afterRefusal
      ? { enterHint: false as const }
      : { defaultValue: 'start' }),
  });
  return answer === 'start';
}

type CreateOpts = Parameters<typeof CreateSession>[0];

// The last Codex or Pi create this window sent without a confirmation,
// in a project it believed trusted. The daemon may still refuse it
// (untrusted_folder) for a worktree the GUI cannot judge — one cut
// from a foreign commit — and then this is what is asked about and
// sent again. One slot: a refusal answers the create just sent, and
// the daemon refuses before anything exists, so it arrives at once; an
// older note is never replayed (ponytail: time-boxed, not keyed — key it
// on req_id if CreateSession ever carries one).
const PENDING_TTL_MS = 10_000;
let pendingCreate: {
  opts: CreateOpts;
  agentId: string;
  name: string;
  at: number;
} | null = null;

export function noteUnconfirmedCreate(
  opts: CreateOpts,
  agentId: string,
  name: string,
): void {
  pendingCreate = { opts, agentId, name, at: Date.now() };
}

/**
 * Handles an untrusted_folder refusal: asks, and on yes sends the
 * refused create again with the confirmation. False when there was no
 * create of this window's to retry.
 */
export function retryRefusedCreate(): boolean {
  const p = pendingCreate;
  pendingCreate = null;
  if (!p || Date.now() - p.at > PENDING_TTL_MS) return false;
  confirmUntrustedStart(p.agentId, p.name, true).then((ok) => {
    if (!ok) return;
    CreateSession({ ...p.opts, allowUntrustedConfig: true }).catch(
      reportFailure('new session'),
    );
  });
  return true;
}

/**
 * Handles an untrusted_folder refusal of a hand-back to ACP: asks, and
 * on yes sends it again with the confirmation. The daemon refuses
 * before switching anything, so the session is still a terminal.
 */
export function retryRefusedHandBack(sessionId: string): void {
  const s = appData().sessions.find((x) => x.id === sessionId);
  const agentId = s?.agent ?? '';
  confirmUntrustedStart(agentId, agentId, true).then((ok) => {
    if (ok) {
      SetSessionKind(sessionId, 'acp', true).catch(reportFailure('hand back'));
    }
  });
}

/**
 * Shows, once per project, that an ACP session started in an untrusted
 * folder runs without the folder's hooks and MCP servers, with a button
 * that trusts it. Non-blocking: a banner, not a dialog.
 */
export function maybeShowTrustNotice(projectId: string): void {
  const p = appData().projects.find((x) => x.id === projectId);
  if (!p || projectTrusted(p)) return;
  let raw: string | null = null;
  try {
    raw = localStorage.getItem(TRUST_NOTICE_KEY);
  } catch {
    // Storage unavailable: show it; once per window is still a notice.
  }
  if (trustNoticeSeen(raw, projectId)) return;
  try {
    localStorage.setItem(TRUST_NOTICE_KEY, markTrustNoticeSeen(raw, projectId));
  } catch {
    // Best effort, as above.
  }
  setBanner('folder-trust', {
    text: `“${p.name}” isn't trusted, so agents skip its own hooks and MCP servers.`,
    visible: true,
    data: { projectId },
  });
}

/** The banner's Trust action; wired in components/Banners.tsx. */
export function trustNoticeProject(): void {
  const id = appStore.getState().banners['folder-trust'].data?.projectId || '';
  hideBanner('folder-trust');
  if (id) SetProjectFolderTrust(id, true).catch(reportFailure('trust folder'));
}

export function dismissTrustNotice(): void {
  hideBanner('folder-trust');
}

/**
 * Asks about a worktree that lost its trust when explicit folder trust
 * arrived. Either answer clears the row's mark; a dismissal by an
 * unrelated dialog does not, so the question is asked again.
 */
export async function answerRevokedWorktree(
  projectId: string,
  path: string,
): Promise<void> {
  const answer = await openChoiceDialog({
    title: 'This worktree is no longer trusted',
    detail: path,
    bullets: [
      "It was cut from a commit outside the project's default branch, so its agent hooks and MCP servers no longer run.",
      'Trusting it also trusts any worktree cut from that commit or its history.',
    ],
    choices: [
      { label: 'Keep untrusted', value: 'keep' },
      { label: 'Trust worktree', value: 'trust' },
    ],
    defaultValue: 'trust',
    dismissValue: '',
  });
  if (answer !== 'keep' && answer !== 'trust') return;
  TrustWorktree(projectId, path, answer === 'trust').catch(
    reportFailure('trust worktree'),
  );
}
