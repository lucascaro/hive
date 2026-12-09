import { describe, expect, it } from 'vitest';
import { linkTargetLabel, linkTextMismatch } from '../../src/lib/osc-link.js';

describe('linkTextMismatch', () => {
  it('opens a link whose text matches the target host', () => {
    expect(
      linkTextMismatch(
        'https://github.com/a/b',
        'https://github.com/a/b/pull/1',
      ),
    ).toBe(false);
    expect(linkTextMismatch('www.example.com', 'https://example.com/x')).toBe(
      false,
    );
  });
  it('flags URL-shaped text pointing at another host', () => {
    expect(
      linkTextMismatch('https://github.com/a/b', 'https://evil.example/a/b'),
    ).toBe(true);
    expect(linkTextMismatch('www.github.com', 'https://evil.example')).toBe(
      true,
    );
  });
  it('ignores plain labels', () => {
    expect(linkTextMismatch('docs', 'https://example.com')).toBe(false);
    expect(linkTextMismatch('README.md', 'https://example.com')).toBe(false);
  });
  it('flags URL-shaped text that does not parse', () => {
    expect(linkTextMismatch('https://[bad', 'https://example.com')).toBe(true);
  });
  it('labels the target by host', () => {
    expect(linkTargetLabel('https://evil.example/x')).toBe('evil.example');
  });
});
