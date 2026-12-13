// Text as canvas textures on planes. Every glyph in the film is set in
// Source Han Sans (思源黑体), registered in index.html as the "SHS" family.

import * as THREE from 'three';

export const FONT = 'SHS';
export const WEIGHTS = [300, 400, 500, 700, 900];
const DPR = 2;

export async function loadFonts() {
  const loaded = await Promise.all(WEIGHTS.map((w) => document.fonts.load(`${w} 48px ${FONT}`, 'SSHYard 思源黑体')));
  loaded.forEach((faces, i) => {
    if (!faces.length || faces.some((f) => f.status !== 'loaded')) throw new Error(`Source Han Sans weight ${WEIGHTS[i]} is not available`);
  });
}

export function font(size, weight = 400) {
  return `${weight} ${size}px ${FONT}`;
}

const vert = /* glsl */ `
varying vec2 vUv;
void main() {
  vUv = uv;
  gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
}`;

const frag = /* glsl */ `
uniform sampler2D map;
uniform float opacity;
uniform float reveal;
uniform vec3 tint;
uniform vec3 edgeColor;
varying vec2 vUv;
void main() {
  vec4 c = texture2D(map, vUv);
  float s = 0.18;
  float e = reveal * (1.0 + s);
  float m = 1.0 - smoothstep(e - s, e, vUv.x);
  float edge = smoothstep(e - s, e - s * 0.5, vUv.x) * (1.0 - smoothstep(e - s * 0.5, e, vUv.x));
  vec3 rgb = c.rgb * tint + edgeColor * edge * c.a * step(reveal, 0.999);
  gl_FragColor = vec4(rgb, c.a * m * opacity);
}`;

export function textMaterial(texture) {
  return new THREE.ShaderMaterial({
    uniforms: {
      map: { value: texture },
      opacity: { value: 1 },
      reveal: { value: 1 },
      tint: { value: new THREE.Color(1, 1, 1) },
      edgeColor: { value: new THREE.Color(0.5, 0.85, 1.6) },
    },
    vertexShader: vert,
    fragmentShader: frag,
    transparent: true,
    depthWrite: false,
    depthTest: false,
  });
}

export function canvasTexture(canvas) {
  const tex = new THREE.CanvasTexture(canvas);
  tex.colorSpace = THREE.SRGBColorSpace;
  tex.anisotropy = 8;
  tex.generateMipmaps = true;
  tex.minFilter = THREE.LinearMipmapLinearFilter;
  return tex;
}

function roundRect(ctx, x, y, w, h, r) {
  ctx.beginPath();
  ctx.roundRect(x, y, w, h, r);
}

/**
 * A single line of text on a plane whose units are pixels.
 * opts: size, weight, color, letterSpacing, align ('left' | 'center' | 'right'),
 *       pill ({ fill, stroke }) to draw a capsule behind the text.
 */
export function makeLabel(text, opts = {}) {
  const size = opts.size ?? 40;
  const weight = opts.weight ?? 500;
  const color = opts.color ?? '#EEF3FF';
  const ls = opts.letterSpacing ?? 0;
  const align = opts.align ?? 'left';
  const pill = opts.pill;

  const measure = document.createElement('canvas').getContext('2d');
  measure.font = font(size, weight);
  measure.letterSpacing = `${ls}px`;
  const tw = Math.ceil(measure.measureText(text).width);
  const padX = pill ? Math.round(size * 0.75) : Math.round(size * 0.12);
  const padY = pill ? Math.round(size * 0.42) : Math.round(size * 0.3);
  const lineH = Math.round(size * 1.25);
  const w = tw + padX * 2;
  const h = lineH + padY * 2;

  const canvas = document.createElement('canvas');
  canvas.width = w * DPR;
  canvas.height = h * DPR;
  const ctx = canvas.getContext('2d');
  ctx.scale(DPR, DPR);
  if (pill) {
    roundRect(ctx, 1, 1, w - 2, h - 2, (h - 2) / 2);
    ctx.fillStyle = pill.fill ?? 'rgba(25,132,252,0.16)';
    ctx.fill();
    ctx.lineWidth = 1.5;
    ctx.strokeStyle = pill.stroke ?? 'rgba(80,170,255,0.55)';
    ctx.stroke();
  }
  ctx.font = font(size, weight);
  ctx.letterSpacing = `${ls}px`;
  ctx.fillStyle = color;
  ctx.textBaseline = 'middle';
  ctx.fillText(text, padX, h / 2 + size * 0.04);

  const tex = canvasTexture(canvas);
  const geo = new THREE.PlaneGeometry(w, h);
  if (align === 'left') geo.translate(w / 2, 0, 0);
  if (align === 'right') geo.translate(-w / 2, 0, 0);
  const mesh = new THREE.Mesh(geo, textMaterial(tex));
  mesh.renderOrder = 10;
  return { mesh, w, h, mat: mesh.material };
}

/**
 * Animates a label in at time a: a left-to-right reveal with a soft rise,
 * and out at time b (optional). Returns visibility 0..1.
 */
export function animateLabel(label, t, a, b = Infinity, { rise = 18, dur = 0.7, out = 0.35 } = {}) {
  const k = Math.min(1, Math.max(0, (t - a) / dur));
  const e = 1 - Math.pow(1 - k, 3);
  const o = b === Infinity ? 1 : 1 - Math.min(1, Math.max(0, (t - b + out) / out));
  label.mat.uniforms.reveal.value = e;
  label.mat.uniforms.opacity.value = Math.min(1, k * 3) * o;
  label.mesh.userData.rise = (1 - e) * -rise;
  label.mesh.visible = k > 0 && o > 0;
  return e * o;
}

// Places a label at (x, y) in HUD pixels, applying the rise offset from animateLabel.
export function place(label, x, y) {
  label.mesh.position.set(x, y + (label.mesh.userData.rise ?? 0), 0);
}

/** A dynamic canvas plane, redrawn by draw(ctx, w, h) when update() is called. */
export function makeCanvasPlane(w, h, draw, { worldWidth = w, dpr = 1 } = {}) {
  const canvas = document.createElement('canvas');
  canvas.width = Math.round(w * dpr);
  canvas.height = Math.round(h * dpr);
  const ctx = canvas.getContext('2d');
  const tex = canvasTexture(canvas);
  const update = (...args) => {
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    draw(ctx, w, h, ...args);
    tex.needsUpdate = true;
  };
  return { canvas, ctx, tex, update, worldHeight: (worldWidth * h) / w };
}

// Draws a string on a fixed character grid, which gives a terminal feel with
// a proportional typeface. colors: string or (index) => css colour.
export function drawGrid(ctx, str, x, y, cell, colors) {
  for (let i = 0; i < str.length; i++) {
    const ch = str[i];
    if (ch === ' ') continue;
    ctx.fillStyle = typeof colors === 'function' ? colors(i, ch) : colors;
    ctx.fillText(ch, x + i * cell + cell / 2, y);
  }
}
