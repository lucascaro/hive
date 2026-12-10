// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// The start form's pure parts (spec 529, P3): turning the check command the
// user typed into the argv the engine will run, and choosing which agents the
// per-role pickers offer. The engine takes the argv as data and runs it with
// no shell, so what is parsed here is exactly what is shown and what runs.

export type Split = { argv: string[] } | { error: string };

/**
 * Splits a command line into words the way a POSIX shell would for quoting
 * only: whitespace separates, `'…'` is literal, `"…"` honours `\"` and `\\`,
 * and a backslash outside quotes escapes the next character. Nothing is
 * expanded or interpreted: `$HOME`, `*`, `|` and `&&` stay literal text.
 */
export function splitCommand(text: string): Split {
  const argv: string[] = [];
  let word = '';
  let inWord = false;
  let i = 0;
  while (i < text.length) {
    const c = text[i];
    if (c === "'" || c === '"') {
      const close = c;
      inWord = true;
      i += 1;
      for (;;) {
        if (i >= text.length) return { error: `Missing closing ${close}.` };
        const q = text[i];
        if (q === close) break;
        if (
          close === '"' &&
          q === '\\' &&
          (text[i + 1] === '"' || text[i + 1] === '\\')
        ) {
          word += text[i + 1];
          i += 2;
          continue;
        }
        word += q;
        i += 1;
      }
      i += 1;
    } else if (c === '\\') {
      if (i + 1 >= text.length)
        return { error: 'The command ends with a backslash.' };
      word += text[i + 1];
      inWord = true;
      i += 2;
    } else if (/\s/u.test(c)) {
      if (inWord) argv.push(word);
      word = '';
      inWord = false;
      i += 1;
    } else {
      word += c;
      inWord = true;
      i += 1;
    }
  }
  if (inWord) argv.push(word);
  if (argv.length === 0) return { error: 'Enter the command to run.' };
  return { argv };
}

/** The agent fields of main.AgentInfo that the picker reads. */
export interface PickableAgent {
  id: string;
  name: string;
  acp: boolean;
  acpAvailable: boolean;
  acpExperimental: boolean;
  acpReason?: string;
}

export interface AgentChoice {
  id: string;
  label: string;
  /** Why the agent cannot be picked, or '' when it can. */
  disabled: string;
}

/**
 * Every agent that speaks ACP, in the daemon's order. Experimental adapters
 * and ones that cannot run now are listed but disabled with the reason, so
 * the user sees why an agent they expected is missing. The engine asks the
 * daemon again before the run starts, so this is guidance, not the check.
 */
export function agentChoices(agents: readonly PickableAgent[]): AgentChoice[] {
  return agents
    .filter((a) => a.acp)
    .map((a) => {
      const disabled = a.acpExperimental
        ? 'experimental over ACP, not allowed in workflows'
        : a.acpAvailable
          ? ''
          : a.acpReason || 'not available';
      return { id: a.id, label: a.name, disabled };
    });
}

/** What stops a start, in the order the form is read; empty when it can go. */
export function startProblems(args: {
  roles: readonly { id: string }[];
  picks: Readonly<Record<string, string>>;
  choices: readonly AgentChoice[];
  hasCheck: boolean;
  check: string;
}): string[] {
  const out: string[] = [];
  for (const r of args.roles) {
    const pick = args.choices.find((c) => c.id === args.picks[r.id]);
    if (!pick) out.push(`Choose an agent for the ${r.id} role.`);
    else if (pick.disabled)
      out.push(
        `${pick.label} cannot be used for the ${r.id} role: ${pick.disabled}.`,
      );
  }
  if (args.hasCheck) {
    const s = splitCommand(args.check);
    if ('error' in s) out.push(s.error);
  }
  return out;
}

/** Check steps run through a POSIX process-group kill, so the engine refuses a workflow that has one on Windows (P3). */
export const blockedOnWindows = (
  w: { has_check: boolean },
  windows: boolean,
): boolean => windows && w.has_check;
