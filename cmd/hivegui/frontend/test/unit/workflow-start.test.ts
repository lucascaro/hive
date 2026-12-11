// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

import { describe, expect, it } from 'vitest';
import {
  agentChoices,
  blockedOnWindows,
  splitCommand,
  startProblems,
} from '../../src/lib/workflow-start.js';

describe('splitCommand', () => {
  const argv = (t: string) => (splitCommand(t) as { argv: string[] }).argv;
  const err = (t: string) => (splitCommand(t) as { error: string }).error;

  it('splits on whitespace and keeps empty quoted words', () => {
    expect(argv('  go   test\t./...  ')).toEqual(['go', 'test', './...']);
    expect(argv('echo "" \'\'')).toEqual(['echo', '', '']);
  });

  it('honours quotes and escapes, and nothing else', () => {
    expect(argv(`a "b c" 'd "e"' f\\ g`)).toEqual(['a', 'b c', 'd "e"', 'f g']);
    expect(argv('x "a \\"q\\" \\\\ \\n"')).toEqual(['x', 'a "q" \\ \\n']);
    expect(argv("it\\'s")).toEqual(["it's"]);
    expect(argv('adj"oin"ed')).toEqual(['adjoined']);
  });

  it('never expands or interprets: $VAR, globs, pipes and && are plain words', () => {
    expect(argv('echo $HOME *.go | grep x && rm -rf /')).toEqual([
      'echo',
      '$HOME',
      '*.go',
      '|',
      'grep',
      'x',
      '&&',
      'rm',
      '-rf',
      '/',
    ]);
  });

  it('rejects an empty command, an open quote and a trailing backslash', () => {
    expect(err('   ')).toBe('Enter the command to run.');
    expect(err('go "test')).toBe('Missing closing ".');
    expect(err("go 'test")).toBe("Missing closing '.");
    expect(err('go test\\')).toBe('The command ends with a backslash.');
  });
});

describe('agentChoices', () => {
  const a = (over: Record<string, unknown>) => ({
    id: 'x',
    name: 'X',
    acp: true,
    acpAvailable: true,
    acpExperimental: false,
    ...over,
  });

  it('lists ACP agents only, disabling the ones that cannot run and saying why', () => {
    expect(
      agentChoices([
        a({ id: 'claude', name: 'Claude' }),
        a({ id: 'pi', name: 'Pi', acpAvailable: false, acpReason: 'no npx' }),
        a({ id: 'old', name: 'Old', acpAvailable: false }),
        a({ id: 'gem', name: 'Gemini', acpExperimental: true }),
        a({ id: 'sh', name: 'Shell', acp: false }),
      ]),
    ).toEqual([
      { id: 'claude', label: 'Claude', disabled: '' },
      { id: 'pi', label: 'Pi', disabled: 'no npx' },
      { id: 'old', label: 'Old', disabled: 'not available' },
      {
        id: 'gem',
        label: 'Gemini',
        disabled: 'experimental over ACP, not allowed in workflows',
      },
    ]);
  });
});

describe('startProblems', () => {
  const choices = [
    { id: 'claude', label: 'Claude', disabled: '' },
    { id: 'pi', label: 'Pi', disabled: 'no npx' },
  ];
  const base = {
    roles: [{ id: 'planner' }, { id: 'reviewer' }],
    choices,
    hasCheck: true,
    check: 'go test',
  };

  it('is empty when every role has a usable agent and the command parses', () => {
    expect(
      startProblems({
        ...base,
        picks: { planner: 'claude', reviewer: 'claude' },
      }),
    ).toEqual([]);
  });

  it('names each role without an agent, an unusable agent and a bad command', () => {
    expect(
      startProblems({
        ...base,
        picks: { reviewer: 'pi' },
        check: 'go "x',
      }),
    ).toEqual([
      'Choose an agent for the planner role.',
      'Pi cannot be used for the reviewer role: no npx.',
      'Missing closing ".',
    ]);
  });

  it('ignores the command for a workflow with no check step', () => {
    expect(
      startProblems({
        ...base,
        hasCheck: false,
        check: '',
        picks: { planner: 'claude', reviewer: 'claude' },
      }),
    ).toEqual([]);
  });
});

describe('blockedOnWindows', () => {
  it('blocks a workflow with a check step on Windows only', () => {
    expect(blockedOnWindows({ has_check: true }, true)).toBe(true);
    expect(blockedOnWindows({ has_check: true }, false)).toBe(false);
    expect(blockedOnWindows({ has_check: false }, true)).toBe(false);
  });
});
