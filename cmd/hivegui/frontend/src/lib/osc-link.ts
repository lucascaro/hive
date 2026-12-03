// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// OSC 8 hyperlinks carry a target the program chooses independently of
// the text it draws. A program can print "https://github.com/…" over a
// link to somewhere else, so an activation whose visible text reads as a
// URL for a different host is confirmed first. Pure: no DOM, no bridge.

const URL_LIKE = /^(?:[a-z][a-z0-9+.-]*:\/\/|www\.)\S+$/i;

function hostOf(s: string): string | null {
  try {
    const withScheme = /^[a-z][a-z0-9+.-]*:\/\//i.test(s) ? s : `https://${s}`;
    return new URL(withScheme).hostname.toLowerCase().replace(/^www\./, '');
  } catch {
    return null;
  }
}

/**
 * True when `text` looks like a URL whose host is not the host of `uri`.
 * Text that is not URL-shaped (a label such as "docs") never mismatches:
 * it claims no destination. URL-shaped text that does not parse counts
 * as a mismatch, because the user cannot trust what it claims.
 */
export function linkTextMismatch(text: string, uri: string): boolean {
  const shown = text.trim();
  if (!URL_LIKE.test(shown)) return false;
  const a = hostOf(shown);
  const b = hostOf(uri);
  return a === null || b === null || a !== b;
}

/** The host to name in the confirm dialog, or the whole URI if unparseable. */
export function linkTargetLabel(uri: string): string {
  return hostOf(uri) ?? uri;
}
