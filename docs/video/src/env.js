// Shared scenery: backdrop, drifting dust, a receding grid floor and glows.

import * as THREE from 'three';
import { mulberry32 } from './util.js';

export const BG = new THREE.Color('#04060c');
export const BRAND = new THREE.Color('#1984FC');
export const CYAN = new THREE.Color('#2BB5F8');

let backdropCache = new Map();
// A screen-space gradient behind everything; cx/cy in 0..1, tint as css.
export function backdrop({ cx = 0.5, cy = 0.42, tint = '#0b1a36', edge = '#04060c', r = 0.85 } = {}) {
  const key = [cx, cy, tint, edge, r].join();
  if (backdropCache.has(key)) return backdropCache.get(key);
  const c = document.createElement('canvas');
  c.width = 960;
  c.height = 540;
  const g = c.getContext('2d');
  const grad = g.createRadialGradient(cx * 960, cy * 540, 0, cx * 960, cy * 540, r * 960);
  grad.addColorStop(0, tint);
  grad.addColorStop(1, edge);
  g.fillStyle = grad;
  g.fillRect(0, 0, 960, 540);
  const tex = new THREE.CanvasTexture(c);
  tex.colorSpace = THREE.SRGBColorSpace;
  backdropCache.set(key, tex);
  return tex;
}

const dustVert = /* glsl */ `
attribute float aRand;
uniform float uTime;
uniform float uSize;
uniform float uSpeed;
uniform vec3 uBox;
varying float vAlpha;
void main() {
  vec3 p = position;
  p.y += sin(uTime * 0.35 + aRand * 40.0) * 0.25;
  p.x += cos(uTime * 0.27 + aRand * 23.0) * 0.25;
  p.z = mod(p.z + uTime * uSpeed + uBox.z * 0.5, uBox.z) - uBox.z * 0.5;
  vec4 mv = modelViewMatrix * vec4(p, 1.0);
  gl_Position = projectionMatrix * mv;
  float tw = 0.55 + 0.45 * sin(uTime * (1.0 + aRand * 2.0) + aRand * 50.0);
  gl_PointSize = uSize * (0.4 + aRand) * (30.0 / -mv.z);
  vAlpha = tw * smoothstep(80.0, 10.0, -mv.z) * smoothstep(0.5, 3.0, -mv.z);
}`;
const dustFrag = /* glsl */ `
uniform vec3 uColor;
uniform float uOpacity;
varying float vAlpha;
void main() {
  vec2 d = gl_PointCoord - 0.5;
  float a = smoothstep(0.5, 0.0, length(d));
  gl_FragColor = vec4(uColor * a * vAlpha * uOpacity, 1.0);
}`;

export function makeDust({ count = 1400, box = [60, 34, 70], seed = 7, size = 2.2, color = '#6fb7ff', speed = 0.6 } = {}) {
  const rnd = mulberry32(seed);
  const pos = new Float32Array(count * 3);
  const rand = new Float32Array(count);
  for (let i = 0; i < count; i++) {
    pos[i * 3] = (rnd() - 0.5) * box[0];
    pos[i * 3 + 1] = (rnd() - 0.5) * box[1];
    pos[i * 3 + 2] = (rnd() - 0.5) * box[2];
    rand[i] = rnd();
  }
  const geo = new THREE.BufferGeometry();
  geo.setAttribute('position', new THREE.BufferAttribute(pos, 3));
  geo.setAttribute('aRand', new THREE.BufferAttribute(rand, 1));
  const mat = new THREE.ShaderMaterial({
    uniforms: {
      uTime: { value: 0 },
      uSize: { value: size },
      uSpeed: { value: speed },
      uBox: { value: new THREE.Vector3(...box) },
      uColor: { value: new THREE.Color(color) },
      uOpacity: { value: 1 },
    },
    vertexShader: dustVert,
    fragmentShader: dustFrag,
    transparent: true,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
  });
  const pts = new THREE.Points(geo, mat);
  pts.frustumCulled = false;
  pts.userData.set = (t, opacity = 1) => {
    mat.uniforms.uTime.value = t;
    mat.uniforms.uOpacity.value = opacity;
  };
  return pts;
}

const gridVert = /* glsl */ `
varying vec3 vWorld;
void main() {
  vec4 w = modelMatrix * vec4(position, 1.0);
  vWorld = w.xyz;
  gl_Position = projectionMatrix * viewMatrix * w;
}`;
const gridFrag = /* glsl */ `
uniform vec3 uColor;
uniform float uScroll;
uniform float uOpacity;
uniform float uCell;
uniform vec3 uCam;
varying vec3 vWorld;
float line(float x) {
  float w = fwidth(x);
  float f = abs(fract(x - 0.5) - 0.5);
  return 1.0 - smoothstep(0.0, w * 1.2, f);
}
void main() {
  vec2 p = vWorld.xz / uCell;
  p.y += uScroll;
  float g = max(line(p.x), line(p.y));
  float dist = length(vWorld.xz - uCam.xz);
  float fade = smoothstep(70.0, 6.0, dist);
  gl_FragColor = vec4(uColor * g * fade * uOpacity, 1.0);
}`;

export function makeGrid({ size = 200, y = -4, color = '#1984FC', cell = 2 } = {}) {
  const mat = new THREE.ShaderMaterial({
    uniforms: {
      uColor: { value: new THREE.Color(color).multiplyScalar(0.55) },
      uScroll: { value: 0 },
      uOpacity: { value: 1 },
      uCell: { value: cell },
      uCam: { value: new THREE.Vector3() },
    },
    vertexShader: gridVert,
    fragmentShader: gridFrag,
    transparent: true,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
  });
  const mesh = new THREE.Mesh(new THREE.PlaneGeometry(size, size), mat);
  mesh.rotation.x = -Math.PI / 2;
  mesh.position.y = y;
  mesh.userData.set = (scroll, camera, opacity = 1) => {
    mat.uniforms.uScroll.value = scroll;
    mat.uniforms.uCam.value.copy(camera.position);
    mat.uniforms.uOpacity.value = opacity;
  };
  return mesh;
}

let glowTex;
export function glowTexture() {
  if (glowTex) return glowTex;
  const c = document.createElement('canvas');
  c.width = c.height = 256;
  const g = c.getContext('2d');
  const grad = g.createRadialGradient(128, 128, 0, 128, 128, 128);
  grad.addColorStop(0, 'rgba(255,255,255,1)');
  grad.addColorStop(0.2, 'rgba(255,255,255,0.45)');
  grad.addColorStop(0.5, 'rgba(255,255,255,0.12)');
  grad.addColorStop(1, 'rgba(255,255,255,0)');
  g.fillStyle = grad;
  g.fillRect(0, 0, 256, 256);
  glowTex = new THREE.CanvasTexture(c);
  return glowTex;
}

export function makeGlow(color = '#1984FC', size = 6, opacity = 1) {
  const mat = new THREE.SpriteMaterial({
    map: glowTexture(),
    color: new THREE.Color(color),
    transparent: true,
    opacity,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
  });
  const s = new THREE.Sprite(mat);
  s.scale.setScalar(size);
  return s;
}

// The standard dark stage: backdrop, dust and an optional grid floor.
export function stage(scene, { grid = true, gridY = -4, dust = {}, bg = {} } = {}) {
  scene.background = backdrop(bg);
  const d = makeDust(dust);
  scene.add(d);
  let g = null;
  if (grid) {
    g = makeGrid({ y: gridY });
    scene.add(g);
  }
  return {
    dust: d,
    grid: g,
    set(t, camera, { scroll = t * 0.8, gridOpacity = 1, dustOpacity = 1 } = {}) {
      d.userData.set(t, dustOpacity);
      if (g) g.userData.set(scroll, camera, gridOpacity);
    },
  };
}
