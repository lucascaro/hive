// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// When to let it snow. Shaped like density.ts: a key, a list for the
// picker, and a read that never throws. The drawing is app/snow.ts.
export type SnowPref = 'off' | 'holidays' | 'always';

export const SNOW_KEY = 'hive.snow';
// The browser tests store 'off' (playwright.config.js), so they do not
// change with the season.
export const DEFAULT_SNOW: SnowPref = 'holidays';

// Order is the order the picker shows them.
export const SNOW_PREFS: readonly { id: SnowPref; label: string }[] = [
  { id: 'holidays', label: 'During the holidays (Dec 1 – Jan 6)' },
  { id: 'always', label: 'Always on' },
  { id: 'off', label: 'Always off' },
];

const VALID = new Set<string>(SNOW_PREFS.map((p) => p.id));

export function readSnow(storage?: Storage): SnowPref {
  try {
    const v = (storage ?? localStorage).getItem(SNOW_KEY);
    return VALID.has(v ?? '') ? (v as SnowPref) : DEFAULT_SNOW;
  } catch {
    return DEFAULT_SNOW;
  }
}

/** Whether `pref` means snow on `date`, in the user's own time zone. */
export function isSnowing(pref: SnowPref, date: Date): boolean {
  if (pref !== 'holidays') return pref === 'always';
  const month = date.getMonth();
  return month === 11 || (month === 0 && date.getDate() <= 6);
}
