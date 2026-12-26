// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Festive snow: one canvas over the app that never takes a click.
//
// Terminals paint an opaque background, so nothing can sit behind them.
// The canvas goes on top and blends instead (snow.css): `lighten` on a
// dark theme, `darken` on a light one. The flake colour sits between the
// background and the text, so text wins every pixel it shares with a
// flake and the snow looks like it is falling behind it.
//
// It draws nothing, and holds no timer or canvas, unless it is snowing
// and Hive is the window in front.
import { isSnowing, readSnow, type SnowPref } from '../theme/snow-pref.js';

// 20fps: flakes move a pixel or two per frame, so more only costs power.
const FRAME_MS = 50;
// How often a running animation re-reads the date and the theme.
const RECHECK_MS = 2000;
// Longest step one frame may advance, so a stall does not make flakes jump.
const MAX_STEP_S = 0.1;
const PX_PER_FLAKE = 14000;
const MAX_FLAKES = 160;
// Red, green, blue.
const ON_DARK = '118, 130, 158';
const ON_LIGHT = '164, 188, 224';
const SPRITE_PX = 32;

interface Flake {
  x: number;
  y: number;
  r: number;
  speed: number;
  sway: number;
  phase: number;
}

let pref: SnowPref = 'off';
let canvas: HTMLCanvasElement | null = null;
let ctx: CanvasRenderingContext2D | null = null;
const flakes: Flake[] = [];
let frame = 0;
let timer = 0;
let sprite: HTMLCanvasElement | null = null;
let lastDraw = 0;
let lastCheck = 0;
let background = '';

function reducedMotion(): boolean {
  return !!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
}

function shouldRun(): boolean {
  return (
    isSnowing(pref, new Date()) &&
    document.visibilityState === 'visible' &&
    document.hasFocus() &&
    !reducedMotion()
  );
}

function newFlake(w: number, h: number): Flake {
  // Bigger flakes are nearer, so they fall faster.
  const near = Math.random();
  return {
    x: Math.random() * w,
    y: Math.random() * h,
    // Squared, so most are small and a few are big.
    r: 1.4 + near * near * 3.6,
    speed: 14 + near * 26,
    sway: 4 + Math.random() * 10,
    phase: Math.random() * Math.PI * 2,
  };
}

function resize(): void {
  if (!canvas) return;
  const w = window.innerWidth;
  const h = window.innerHeight;
  if (canvas.width !== w) canvas.width = w;
  if (canvas.height !== h) canvas.height = h;
  const count = Math.min(MAX_FLAKES, Math.round((w * h) / PX_PER_FLAKE));
  while (flakes.length < count) flakes.push(newFlake(w, h));
  flakes.length = count;
}

// One soft-edged flake, stamped at every size.
function drawSprite(rgb: string): HTMLCanvasElement {
  const el = document.createElement('canvas');
  el.width = el.height = SPRITE_PX;
  const c = el.getContext('2d');
  if (!c) return el;
  const mid = SPRITE_PX / 2;
  const g = c.createRadialGradient(mid, mid, 0, mid, mid, mid);
  g.addColorStop(0, `rgba(${rgb}, 1)`);
  g.addColorStop(0.45, `rgba(${rgb}, 0.85)`);
  g.addColorStop(1, `rgba(${rgb}, 0)`);
  c.fillStyle = g;
  c.fillRect(0, 0, SPRITE_PX, SPRITE_PX);
  return el;
}

// Reads the background off the page rather than the preset's name, so
// custom token overrides count. Painting it turns any CSS colour syntax
// into RGB.
function matchTheme(): void {
  const bg = getComputedStyle(document.body).backgroundColor;
  if (!canvas || bg === background) return;
  background = bg;
  // A canvas of its own: reading pixels back off the snow's would move it
  // from the GPU to the CPU, which costs many times more to animate.
  const probe = document.createElement('canvas');
  probe.width = probe.height = 1;
  const p = probe.getContext('2d', { willReadFrequently: true });
  if (!p) return;
  p.fillStyle = bg;
  p.fillRect(0, 0, 1, 1);
  const [r, g, b] = p.getImageData(0, 0, 1, 1).data;
  const light = 0.299 * r + 0.587 * g + 0.114 * b > 140;
  canvas.classList.toggle('on-light', light);
  sprite = drawSprite(light ? ON_LIGHT : ON_DARK);
}

function draw(now: number): void {
  if (!canvas || !ctx) return;
  const step = Math.min((now - lastDraw) / 1000, MAX_STEP_S);
  lastDraw = now;
  if (now - lastCheck > RECHECK_MS) {
    lastCheck = now;
    if (!shouldRun()) {
      stop();
      return;
    }
    matchTheme();
  }
  const { width: w, height: h } = canvas;
  ctx.clearRect(0, 0, w, h);
  for (const f of flakes) {
    f.y += f.speed * step;
    f.phase += step * 0.8;
    if (f.y > h + f.r) {
      f.y = -f.r;
      f.x = Math.random() * w;
    }
    const x = f.x + Math.sin(f.phase) * f.sway;
    if (sprite) ctx.drawImage(sprite, x - f.r, f.y - f.r, f.r * 2, f.r * 2);
  }
  next();
}

// A timer between frames, rather than skipping animation frames: asking
// for one wakes the page at the display's full rate even to do nothing.
function next(): void {
  timer = window.setTimeout(() => {
    frame = requestAnimationFrame(draw);
  }, FRAME_MS);
}

function start(): void {
  if (canvas) return;
  const el = document.createElement('canvas');
  const c = el.getContext('2d');
  if (!c) return;
  el.id = 'snow';
  el.setAttribute('aria-hidden', 'true');
  canvas = el;
  ctx = c;
  document.body.append(el);
  resize();
  matchTheme();
  lastDraw = lastCheck = performance.now();
  next();
}

function stop(): void {
  clearTimeout(timer);
  cancelAnimationFrame(frame);
  canvas?.remove();
  canvas = null;
  ctx = null;
  background = '';
}

function update(): void {
  if (shouldRun()) start();
  else stop();
}

/** Applies a choice now; the caller stores it. */
export function setSnow(next: SnowPref): void {
  pref = next;
  update();
}

export function initSnow(): void {
  window.addEventListener('focus', update);
  window.addEventListener('blur', update);
  window.addEventListener('resize', resize);
  document.addEventListener('visibilitychange', update);
  window
    .matchMedia?.('(prefers-reduced-motion: reduce)')
    .addEventListener?.('change', update);
  setSnow(readSnow());
}
