// 0–4 s: a cursor in the dark types `ssh sshyard`, Return, a glitch, then a
// warp of light streaks accelerates with the riser into the logo.

import * as THREE from 'three';
import { INTRO_COMMAND, INTRO_TYPING } from '../timeline.js';
import { makeCanvasPlane, font, textMaterial } from '../text.js';
import { stage, makeGlow } from '../env.js';
import { mulberry32, range, easeInCubic, pulse } from '../util.js';
import { perspective } from './common.js';

const WARP_START = 2.5;
const DEPTH = 220;

function warpDistance(t) {
  const x = Math.max(0, t - WARP_START);
  return 6 * x + (115 / 3) * x * x * x;
}
function warpSpeed(t) {
  const x = Math.max(0, t - WARP_START);
  return 6 + 115 * x * x;
}

function makeWarp(count = 1600) {
  const rnd = mulberry32(42);
  const pos = new Float32Array(count * 2 * 3);
  const seed = new Float32Array(count * 2 * 4);
  for (let i = 0; i < count; i++) {
    const th = rnd() * Math.PI * 2;
    const r = 1.2 + Math.pow(rnd(), 0.7) * 14;
    const z0 = rnd() * DEPTH;
    const hue = rnd();
    for (let e = 0; e < 2; e++) {
      const k = (i * 2 + e) * 4;
      seed[k] = th;
      seed[k + 1] = r;
      seed[k + 2] = z0;
      seed[k + 3] = e + hue * 0.5; // integer part: tail/head; fraction: hue
    }
  }
  const geo = new THREE.BufferGeometry();
  geo.setAttribute('position', new THREE.BufferAttribute(pos, 3));
  geo.setAttribute('aSeed', new THREE.BufferAttribute(seed, 4));
  const mat = new THREE.ShaderMaterial({
    uniforms: { uDist: { value: 0 }, uLen: { value: 0.2 }, uOpacity: { value: 0 } },
    vertexShader: /* glsl */ `
      attribute vec4 aSeed;
      uniform float uDist;
      uniform float uLen;
      varying float vA;
      varying float vHue;
      void main() {
        float head = floor(aSeed.w + 0.01);
        vHue = fract(aSeed.w) * 2.0;
        float z = mod(aSeed.z + uDist, ${DEPTH.toFixed(1)}) - ${(DEPTH - 8).toFixed(1)};
        z -= (1.0 - head) * uLen;
        vec3 p = vec3(cos(aSeed.x) * aSeed.y, sin(aSeed.x) * aSeed.y, z);
        vA = smoothstep(-${DEPTH.toFixed(1)}, -60.0, z) * (0.35 + 0.65 * head);
        gl_Position = projectionMatrix * modelViewMatrix * vec4(p, 1.0);
      }`,
    fragmentShader: /* glsl */ `
      uniform float uOpacity;
      varying float vA;
      varying float vHue;
      void main() {
        vec3 c = mix(vec3(0.10, 0.52, 0.99), vec3(0.55, 0.85, 1.0), vHue);
        gl_FragColor = vec4(c * vA * uOpacity * 1.6, 1.0);
      }`,
    transparent: true,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
  });
  const lines = new THREE.LineSegments(geo, mat);
  lines.frustumCulled = false;
  return lines;
}

export function create({ hud }) {
  const scene = new THREE.Scene();
  const camera = perspective(55);
  const env = stage(scene, { grid: false, dust: { count: 900, size: 1.6, speed: 0.3 }, bg: { tint: '#07101f', r: 0.9 } });
  const warp = makeWarp();
  scene.add(warp);
  const core = makeGlow('#8fd0ff', 1, 0);
  core.position.set(0, 0, -30);
  scene.add(core);

  // The command line, redrawn every frame.
  const W = 980;
  const H = 140;
  const size = 64;
  let typed = 0;
  let cursorOn = true;
  let flash = 0;
  const line = makeCanvasPlane(W, H, (ctx) => {
    ctx.clearRect(0, 0, W, H);
    ctx.font = font(size, 500);
    ctx.textBaseline = 'middle';
    const y = H / 2 + 4;
    ctx.fillStyle = '#1984FC';
    ctx.fillText('>', 20, y);
    const x0 = 20 + size * 0.95;
    const s = INTRO_COMMAND.slice(0, typed);
    ctx.fillStyle = flash > 0.01 ? `rgba(${200 + 55 * flash},${235 + 20 * flash},255,1)` : '#eef3ff';
    ctx.fillText(s, x0, y);
    const cx = x0 + ctx.measureText(s).width + 6;
    if (cursorOn) {
      ctx.fillStyle = '#2BB5F8';
      ctx.fillRect(cx, y - size * 0.48, size * 0.5, size * 0.9);
    }
  }, { dpr: 2 });
  const lineMesh = new THREE.Mesh(new THREE.PlaneGeometry(W, H), textMaterial(line.tex));
  hud.add(lineMesh);
  const measure = document.createElement('canvas').getContext('2d');
  measure.font = font(size, 500);
  const fullW = size * 0.95 + measure.measureText(INTRO_COMMAND).width + size * 0.5;

  return {
    scene,
    camera,
    bloom: { strength: 1.25, radius: 0.7, threshold: 0.55 },
    update(t) {
      camera.position.set(0, 0, 10);
      camera.lookAt(0, 0, -100);
      camera.rotation.z = range(t, 2.5, 4) * 0.25;
      env.set(t, camera, { dustOpacity: 1 - range(t, 2.6, 3.2) });

      // Typing: a character per key cue, cursor blinks while idle.
      typed = 0;
      for (let i = 0; i < INTRO_COMMAND.length; i++) if (t >= INTRO_TYPING.start + i * INTRO_TYPING.step) typed = i + 1;
      const typingEnd = INTRO_TYPING.start + INTRO_COMMAND.length * INTRO_TYPING.step;
      cursorOn = (t > INTRO_TYPING.start - 0.05 && t < typingEnd + 0.15) || Math.floor(t * 2.2) % 2 === 0;
      if (t >= 2.4) cursorOn = false;
      flash = pulse(t, 2.4, 6);
      line.update();

      const gone = range(t, 2.45, 2.95);
      lineMesh.material.uniforms.opacity.value = Math.min(1, t / 0.4) * (1 - gone);
      lineMesh.visible = gone < 1;
      const s = 1 + easeInCubic(gone) * 1.8;
      lineMesh.scale.set(s, s * (1 - gone * 0.6), 1);
      lineMesh.position.set(-fullW / 2 + W / 2 - 20, 10, 0);

      // Warp streaks.
      const u = warp.material.uniforms;
      u.uDist.value = warpDistance(t);
      u.uLen.value = Math.min(40, 0.3 + warpSpeed(t) * 0.07);
      u.uOpacity.value = range(t, 2.5, 2.9) * (0.6 + 0.6 * range(t, 3, 4));
      warp.visible = t > 2.45;

      const k = range(t, 3.2, 4.0);
      core.material.opacity = k * k;
      core.scale.setScalar(4 + k * k * 60);
    },
  };
}
