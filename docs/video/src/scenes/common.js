// Shared layout for feature scenes: a centred title at the top and a row of
// capsule chips at the bottom; the 3D picture fills the middle.

import * as THREE from 'three';
import { makeLabel, animateLabel, place } from '../text.js';

export const TITLE_Y = 392;
export const CHIPS_Y = -428;

export function perspective(fov = 35) {
  return new THREE.PerspectiveCamera(fov, 1920 / 1080, 0.1, 400);
}

export function title(hud, text, { y = TITLE_Y, size = 66, weight = 700 } = {}) {
  const l = makeLabel(text, { size, weight, align: 'center', letterSpacing: size * 0.01 });
  hud.add(l.mesh);
  l.mesh.userData.y = y;
  return l;
}

export function subtitle(hud, text, { y = TITLE_Y - 78, size = 32 } = {}) {
  const l = makeLabel(text, { size, weight: 400, align: 'center', color: '#a9bbd6', letterSpacing: 1 });
  hud.add(l.mesh);
  l.mesh.userData.y = y;
  return l;
}

// Chips laid out centred in one row, scaled down together if too wide.
export function chips(hud, items, { y = CHIPS_Y, size = 30, gap = 22, maxW = 1720 } = {}) {
  const labels = items.map((s) => makeLabel(s, { size, weight: 500, align: 'center', pill: {} }));
  const total = labels.reduce((a, l) => a + l.w, 0) + gap * (labels.length - 1);
  const k = Math.min(1, maxW / total);
  let x = (-total * k) / 2;
  for (const l of labels) {
    l.mesh.scale.setScalar(k);
    l.mesh.userData.x = x + (l.w * k) / 2;
    l.mesh.userData.y = y;
    x += (l.w + gap) * k;
    hud.add(l.mesh);
  }
  return labels;
}

// Animate a label in at `a` (and out at `b`) at its stored layout position.
export function show(label, t, a, b = Infinity, opts) {
  const v = animateLabel(label, t, a, b, opts);
  place(label, label.mesh.userData.x ?? 0, label.mesh.userData.y ?? 0);
  return v;
}

// A chip pops in with a small overshoot, matched to a "ping".
export function pop(label, t, a, b = Infinity) {
  const v = animateLabel(label, t, a, b, { rise: 0, dur: 0.35 });
  const k = Math.min(1, Math.max(0, (t - a) / 0.35));
  const s = k <= 0 ? 0.8 : 0.8 + 0.2 * (1 + 2.2 * Math.pow(k - 1, 3) + 1.2 * Math.pow(k - 1, 2));
  const base = label.mesh.userData.baseScale ?? (label.mesh.userData.baseScale = label.mesh.scale.x);
  label.mesh.scale.setScalar(base * s);
  label.mat.uniforms.reveal.value = 1;
  place(label, label.mesh.userData.x ?? 0, label.mesh.userData.y ?? 0);
  return v;
}

export function fadeOutAt(t, end, len = 0.35) {
  return 1 - Math.min(1, Math.max(0, (t - (end - len)) / len));
}
