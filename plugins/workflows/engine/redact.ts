// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Redaction (spec 529, B-5). Everything the engine serves or pushes, events
// and node outputs alike, is redacted. The raw output a condition or a prompt
// reads lives in a separate column nothing serves. Patterns, not entropy: this
// removes the credentials an agent or a check is likely to print, and does
// not promise more.

import { truncateEncoded } from './size.ts';

const MARK = '[redacted]';

const PATTERNS: RegExp[] = [
  // A PEM private key, up to its END line, or to the end of the text when truncated.
  /-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)/g,
  /-----BEGIN [A-Z ]*KEY-----/g,
  /\bAKIA[0-9A-Z]{16}\b/g,
  /\bgh[pousr]_[A-Za-z0-9]{36,}/g,
  /\bgithub_pat_[A-Za-z0-9_]{22,}/g,
  /\bsk-[A-Za-z0-9_-]{20,}/g,
  // Stripe secret and restricted keys.
  /\b[rs]k_(?:live|test)_[A-Za-z0-9]{10,}/g,
  // A Google API key: AIza and 35 more.
  /\bAIza[0-9A-Za-z_-]{35}(?![\w-])/g,
  // A JWT: three base64url segments, the first a JSON header.
  /\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}/g,
  /\bxox[abpr]-[A-Za-z0-9-]{10,}/g,
  /Authorization["']?\s*[:=]\s*\S+.*/gi,
  /\b(?:Bearer|Basic)\s+[A-Za-z0-9._~+/=-]{16,}/gi,
  /["']?\b(?:auth_?token|access_?token|api_?key|secret|token)["']?\s*[:=]\s*["'][^"'\s]{8,}["']/gi,
  // Credentials in a URL: scheme://user:password@host. The scheme is bounded: unbounded, a long run of `a-a-…` rescans from every word boundary (quadratic).
  /\b[a-z][a-z0-9+.-]{0,31}:\/\/[^\s/:@]+:[^\s/@]+@/gi,
];

// An unquoted or quoted `KEY=value`, as `env`, a .env file, a flag or a query
// string prints it. Only the value is replaced, so the text still says which
// variable it was, and only when the key names a secret: it ends in api key,
// access key, secret key, token or password, or has a `secret` segment.
// `PATH=`, `NODE_ENV=` or `max_tokens=` stay. The test is in the pattern, not
// the callback, so a key that is not a secret consumes nothing and
// `FLAGS=--api-key=…` is still caught. The key is bounded so the scan stays
// linear; a value the patterns above already replaced is not counted twice.
const ASSIGNMENT =
  /\b([\w.-]{0,63}?(?:api[_-]?key|access[_-]?key|secret[_-]?key|token|passw(?:or)?d|secret(?:[_.-][\w.-]{0,40})?))=(["']?)(?!\[redacted\])[^\s"'&;]{8,}/gi;

export function redactString(s: string): { text: string; count: number } {
  let count = 0;
  let text = s;
  for (const re of PATTERNS) {
    text = text.replace(re, () => {
      count++;
      return MARK;
    });
  }
  text = text.replace(ASSIGNMENT, (_, key: string, quote: string) => {
    count++;
    return `${key}=${quote}${MARK}`;
  });
  return { text, count };
}

/** A copy of `v` with every string redacted, and how many replacements were made. Keys are left alone. */
export function redactValue<T>(v: T): { value: T; count: number } {
  let count = 0;
  const walk = (x: unknown): unknown => {
    if (typeof x === 'string') {
      const r = redactString(x);
      count += r.count;
      return r.text;
    }
    if (Array.isArray(x)) return x.map(walk);
    if (typeof x === 'object' && x !== null) {
      const out: Record<string, unknown> = {};
      for (const [k, val] of Object.entries(x)) out[k] = walk(val);
      return out;
    }
    return x;
  };
  return { value: walk(v) as T, count };
}

/**
 * Redacts, then cuts to `max` encoded bytes. The order is the rule: a secret
 * that straddles the cut must be replaced whole first, or its front half is
 * stored in the clear. Every place that shortens a value that might hold one
 * goes through this.
 */
export function redactCut(s: string, max: number): string {
  return truncateEncoded(redactString(s).text, max).text;
}
