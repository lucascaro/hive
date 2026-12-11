// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Explicit folder trust (spec explicit-folder-trust): the pure half.
// The daemon decides; these read what it reports on ProjectInfo and
// describe what the GUI asks the user. Wire fields are read
// `snake_case ?? camelCase` at the boundary, as everywhere else.

export interface TrustFields {
  folder_trusted?: boolean;
  folderTrusted?: boolean;
  revoked_worktrees?: string[];
  revokedWorktrees?: string[];
  revoked_heads?: Record<string, string>;
  revokedHeads?: Record<string, string>;
}

export function projectTrusted(p?: TrustFields | null): boolean {
  return (p?.folder_trusted ?? p?.folderTrusted) === true;
}

export function revokedWorktrees(p?: TrustFields | null): string[] {
  return p?.revoked_worktrees ?? p?.revokedWorktrees ?? [];
}

/** The commit last seen checked out at a revoked worktree: what the
    question shows and what a grant must name. "" when unknown. */
export function revokedHead(
  p: TrustFields | null | undefined,
  path: string,
): string {
  return (p?.revoked_heads ?? p?.revokedHeads ?? {})[path] ?? '';
}

// Agents whose ACP adapter runs a folder's config whatever Hive says:
// Codex's marks every folder trusted, and Pi honours the opt-out only
// from 0.79 on. Mirrors registry.needsUntrustedConfirm; the daemon
// refuses an unconfirmed start (untrusted_folder) either way, so a
// drift here costs a toast, not a hole.
const CONFIRM_AGENTS = new Set(['codex', 'pi']);

/** Whether `agentId` as `kind` runs folder config Hive cannot hold back. */
export function runsFolderConfig(agentId: string, kind: string): boolean {
  return kind === 'acp' && CONFIRM_AGENTS.has(agentId);
}

/** Whether starting `agentId` as `kind` in this project needs the user's
    confirmation first. */
export function needsUntrustedConfirm(
  agentId: string,
  kind: string,
  project?: TrustFields | null,
): boolean {
  return (
    kind === 'acp' && CONFIRM_AGENTS.has(agentId) && !projectTrusted(project)
  );
}

/** The confirmation's copy. It names what will run. */
export function untrustedConfirmBullets(agentId: string): string[] {
  if (agentId === 'pi') {
    return [
      "Pi 0.79 or later is told to skip this folder's extensions and settings.",
      'An older Pi loads them anyway, and they run with your permissions.',
    ];
  }
  return [
    "Codex runs this folder's own config, hooks and MCP servers without asking.",
    'They run with your permissions, outside any sandbox.',
  ];
}

// Projects the "not trusted" banner has been shown for. Once per
// project, ever: it is a notice, not a nag, and the editor's checkbox
// is always there.
export const TRUST_NOTICE_KEY = 'hive.trustNoticeShown';

export function trustNoticeSeen(
  raw: string | null,
  projectId: string,
): boolean {
  return parseSeen(raw).includes(projectId);
}

export function markTrustNoticeSeen(
  raw: string | null,
  projectId: string,
): string {
  const seen = parseSeen(raw);
  if (!seen.includes(projectId)) seen.push(projectId);
  return JSON.stringify(seen);
}

function parseSeen(raw: string | null): string[] {
  try {
    const v = JSON.parse(raw || '[]');
    return Array.isArray(v) ? v.filter((x) => typeof x === 'string') : [];
  } catch {
    return [];
  }
}
