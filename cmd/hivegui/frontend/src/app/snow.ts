// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Festive snow: a click-through canvas in each terminal's body, with its
// own flakes, so tiles in a grid look like separate windows rather than
// one snowfall crossing the gaps.
//
// Terminals paint an opaque background, so nothing can sit behind them.
// Each canvas goes on top and blends instead (snow.css): `lighten` on a
// dark theme, `darken` on a light one. The flake colour sits between the
// background and the text, so text wins every pixel it shares with a
// flake and the snow looks like it is falling behind it.
//
// It draws nothing, and holds no canvases, unless it is snowing and Hive
// is the window in front.
import { subscribeTerms, termsMap } from '../store/terms.js';
import { isSnowing, readSnow, type SnowPref } from '../theme/snow-pref.js';

// 20fps: flakes move a pixel or two per frame, so more only costs power.
const FRAME_MS = 50;
// How often a running animation re-reads the date and the theme.
const RECHECK_MS = 2000;
const SEASON_CHECK_MS = 10 * 60 * 1000;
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

// One terminal's snow. A terminal that is not on screen measures 0x0,
// which leaves it no flakes and nothing to draw.
interface Layer {
  canvas: HTMLCanvasElement;
  ctx: CanvasRenderingContext2D;
  flakes: Flake[];
}

let pref: SnowPref = 'off';
let running = false;
let frame = 0;
let timer = 0;
let lastDraw = 0;
let lastCheck = 0;
let light = false;
let background = '';
let sprite: HTMLCanvasElement | null = null;
// Keyed by .term-body.
const layers = new Map<HTMLElement, Layer>();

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

function resize(body: HTMLElement): void {
  const layer = layers.get(body);
  if (!layer) return;
  const { canvas, flakes } = layer;
  const w = body.clientWidth;
  const h = body.clientHeight;
  if (canvas.width === w && canvas.height === h) return;
  // Keep each flake's relative place, so a resized tile stays evenly filled.
  for (const f of flakes) {
    f.x *= w / canvas.width;
    f.y *= h / canvas.height;
  }
  canvas.width = w;
  canvas.height = h;
  const count = Math.min(MAX_FLAKES, Math.ceil((w * h) / PX_PER_FLAKE));
  while (flakes.length < count) flakes.push(newFlake(w, h));
  flakes.length = count;
}

// Fires when a tile is resized, shown or hidden, and once on observe.
const sizes =
  typeof ResizeObserver === 'undefined'
    ? null
    : new ResizeObserver((entries) => {
        for (const e of entries) resize(e.target as HTMLElement);
      });

function addLayer(body: HTMLElement): void {
  const canvas = document.createElement('canvas');
  const ctx = canvas.getContext('2d');
  if (!ctx) return;
  canvas.className = 'snow';
  canvas.classList.toggle('on-light', light);
  canvas.setAttribute('aria-hidden', 'true');
  canvas.width = canvas.height = 0;
  layers.set(body, { canvas, ctx, flakes: [] });
  body.append(canvas);
  sizes?.observe(body);
}

function dropLayer(body: HTMLElement): void {
  sizes?.unobserve(body);
  layers.get(body)?.canvas.remove();
  layers.delete(body);
}

// One layer per open terminal.
function syncLayers(): void {
  if (!running) return;
  const bodies = new Set<HTMLElement>();
  for (const { host } of termsMap().values()) {
    const body = host.querySelector<HTMLElement>('.term-body');
    if (body) bodies.add(body);
  }
  for (const body of [...layers.keys()]) if (!bodies.has(body)) dropLayer(body);
  for (const body of bodies) if (!layers.has(body)) addLayer(body);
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

// Reads the terminal background rather than the preset's name, so custom
// token overrides count. Painting it turns any CSS colour syntax into RGB.
function matchTheme(): void {
  const bg = getComputedStyle(document.documentElement)
    .getPropertyValue('--term-bg')
    .trim();
  if (sprite && bg === background) return;
  background = bg;
  // A canvas of its own: reading pixels back off a snow canvas would move
  // it from the GPU to the CPU, which costs many times more to animate.
  const probe = document.createElement('canvas');
  probe.width = probe.height = 1;
  const p = probe.getContext('2d', { willReadFrequently: true });
  if (!p) return;
  p.fillStyle = bg;
  p.fillRect(0, 0, 1, 1);
  const [r, g, b] = p.getImageData(0, 0, 1, 1).data;
  light = 0.299 * r + 0.587 * g + 0.114 * b > 140;
  for (const { canvas } of layers.values()) {
    canvas.classList.toggle('on-light', light);
  }
  sprite = drawSprite(light ? ON_LIGHT : ON_DARK);
}

function drawLayer(layer: Layer, img: HTMLCanvasElement, step: number): void {
  const { canvas, ctx, flakes } = layer;
  if (!flakes.length) return;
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
    ctx.drawImage(img, x - f.r, f.y - f.r, f.r * 2, f.r * 2);
  }
}

function draw(now: number): void {
  if (!running) return;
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
  if (sprite) for (const l of layers.values()) drawLayer(l, sprite, step);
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
  if (running) return;
  running = true;
  matchTheme();
  syncLayers();
  lastDraw = lastCheck = performance.now();
  next();
}

function stop(): void {
  running = false;
  clearTimeout(timer);
  cancelAnimationFrame(frame);
  for (const body of [...layers.keys()]) dropLayer(body);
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
  subscribeTerms(syncLayers);
  window.addEventListener('focus', update);
  window.addEventListener('blur', update);
  document.addEventListener('visibilitychange', update);
  window
    .matchMedia?.('(prefers-reduced-motion: reduce)')
    .addEventListener?.('change', update);
  // So the holidays start on time in a window nobody has left.
  setInterval(update, SEASON_CHECK_MS);
  setSnow(readSnow());
}
