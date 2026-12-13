// 54–64 s: the app icon lands on the last impact inside a ring of light,
// then name, tagline, platforms and link; the film fades to black.

import * as THREE from 'three';
import { stage, makeGlow, glowTexture } from '../env.js';
import { makeLabel } from '../text.js';
import { range, easeOutCubic, easeOutBack, mulberry32, pulse } from '../util.js';
import { perspective, title, subtitle, show, pop } from './common.js';
import { makeBurst } from './logo.js';

function makeRing(count = 1400) {
  const rnd = mulberry32(64);
  const pos = new Float32Array(count * 3);
  const rand = new Float32Array(count);
  for (let i = 0; i < count; i++) {
    const a = rnd() * Math.PI * 2;
    const r = 2.6 + (rnd() - 0.5) * 0.5 + Math.pow(rnd(), 3) * 1.2;
    pos[i * 3] = Math.cos(a) * r;
    pos[i * 3 + 1] = (rnd() - 0.5) * 0.12;
    pos[i * 3 + 2] = Math.sin(a) * r;
    rand[i] = rnd();
  }
  const geo = new THREE.BufferGeometry();
  geo.setAttribute('position', new THREE.BufferAttribute(pos, 3));
  geo.setAttribute('aRand', new THREE.BufferAttribute(rand, 1));
  const mat = new THREE.ShaderMaterial({
    uniforms: { uTime: { value: 0 }, uOpacity: { value: 0 }, map: { value: glowTexture() } },
    vertexShader: /* glsl */ `
      attribute float aRand;
      uniform float uTime;
      varying float vA;
      void main() {
        float a = uTime * (0.25 + aRand * 0.25);
        mat2 r = mat2(cos(a), -sin(a), sin(a), cos(a));
        vec3 p = position;
        p.xz = r * p.xz;
        vec4 mv = modelViewMatrix * vec4(p, 1.0);
        gl_Position = projectionMatrix * mv;
        vA = 0.5 + 0.5 * sin(uTime * 3.0 + aRand * 40.0);
        gl_PointSize = (3.0 + aRand * 7.0) * (14.0 / -mv.z);
      }`,
    fragmentShader: /* glsl */ `
      uniform sampler2D map;
      uniform float uOpacity;
      varying float vA;
      void main() {
        float a = texture2D(map, gl_PointCoord).r;
        gl_FragColor = vec4(vec3(0.4, 0.75, 1.0) * a * vA * uOpacity * 1.4, 1.0);
      }`,
    transparent: true,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
  });
  const pts = new THREE.Points(geo, mat);
  pts.frustumCulled = false;
  return pts;
}

function makeRays(n = 9) {
  const g = new THREE.Group();
  const rnd = mulberry32(8);
  const c = document.createElement('canvas');
  c.width = 64;
  c.height = 512;
  const x = c.getContext('2d');
  const grad = x.createLinearGradient(0, 0, 0, 512);
  grad.addColorStop(0, 'rgba(255,255,255,0)');
  grad.addColorStop(0.5, 'rgba(255,255,255,0.8)');
  grad.addColorStop(1, 'rgba(255,255,255,0)');
  x.fillStyle = grad;
  x.fillRect(0, 0, 64, 512);
  const h = x.createLinearGradient(0, 0, 64, 0);
  h.addColorStop(0, 'rgba(0,0,0,1)');
  h.addColorStop(0.5, 'rgba(0,0,0,0)');
  h.addColorStop(1, 'rgba(0,0,0,1)');
  x.globalCompositeOperation = 'destination-out';
  x.fillStyle = h;
  x.fillRect(0, 0, 64, 512);
  const tex = new THREE.CanvasTexture(c);
  for (let i = 0; i < n; i++) {
    const m = new THREE.Mesh(new THREE.PlaneGeometry(0.5 + rnd() * 0.9, 22), new THREE.MeshBasicMaterial({ map: tex, color: new THREE.Color('#1984FC'), transparent: true, opacity: 0.25, blending: THREE.AdditiveBlending, depthWrite: false }));
    m.rotation.z = (i / n) * Math.PI + rnd() * 0.3;
    m.userData.speed = (rnd() - 0.5) * 0.12;
    m.userData.base = m.rotation.z;
    g.add(m);
  }
  return g;
}

export function create({ hud, assets, copy }) {
  const scene = new THREE.Scene();
  const camera = perspective(35);
  const env = stage(scene, { grid: false, dust: { count: 1300, size: 2 }, bg: { tint: '#0c1f44', cy: 0.36, r: 0.75 } });

  const rays = makeRays();
  rays.position.set(0, 2.0, -4);
  scene.add(rays);
  const halo = makeGlow('#1984FC', 12, 0.5);
  halo.position.set(0, 2.0, -1);
  scene.add(halo);
  const ring = makeRing();
  ring.position.set(0, 2.0, 0);
  ring.rotation.x = 0.32;
  scene.add(ring);
  const icon = new THREE.Mesh(new THREE.PlaneGeometry(2.8, 2.8), new THREE.MeshBasicMaterial({ map: assets.icon, transparent: true, depthWrite: false }));
  icon.position.set(0, 2.0, 0);
  scene.add(icon);
  const burst = makeBurst(1100, 77, 11);
  burst.position.set(0, 2.0, 0.2);
  scene.add(burst);

  const f = copy.finale;
  const name = title(hud, f.name, { y: -92, size: 120, weight: 900 });
  const tag = subtitle(hud, f.tagline, { y: -188, size: 42 });
  tag.mat.uniforms.tint.value.set('#ffffff');
  const plat = makeLabel(f.platforms, { size: 32, weight: 500, align: 'center', color: '#cfe0f7', letterSpacing: 2 });
  plat.mesh.userData.y = -262;
  hud.add(plat.mesh);
  const meta = makeLabel(f.meta, { size: 30, weight: 500, align: 'center', color: '#eaf4ff', pill: { fill: 'rgba(25,132,252,0.35)', stroke: 'rgba(120,200,255,0.9)' } });
  meta.mesh.userData.y = -345;
  hud.add(meta.mesh);
  const link = makeLabel(f.link, { size: 30, weight: 400, align: 'center', color: '#8fb4e0', letterSpacing: 1 });
  link.mesh.userData.y = -410;
  hud.add(link.mesh);

  return {
    scene,
    camera,
    bloom: { strength: 0.9, radius: 0.65, threshold: 1.0 },
    update(t) {
      const push = range(t, 54, 64);
      camera.position.set(0, 0.35 + push * 0.2, 14.5 - push * 1.4);
      camera.lookAt(0, 0.35, 0);
      env.set(t, camera);

      const land = easeOutBack(range(t, 54, 54.7));
      icon.scale.setScalar(0.55 + 0.45 * land);
      icon.rotation.set((1 - land) * 0.6 + Math.sin(t * 0.7) * 0.04, Math.sin(t * 0.5) * 0.08, 0);
      icon.material.opacity = Math.min(1, range(t, 54, 54.25) * 1.0);
      halo.material.opacity = 0.22 + pulse(t, 54, 3) * 0.35 + 0.05 * Math.sin(t * 2);
      halo.scale.setScalar(10 + pulse(t, 54, 2) * 6);
      ring.material.uniforms.uTime.value = t;
      ring.material.uniforms.uOpacity.value = easeOutCubic(range(t, 54.1, 55.2));
      ring.scale.setScalar(0.7 + 0.3 * easeOutCubic(range(t, 54, 55.4)));
      rays.children.forEach((m) => {
        m.rotation.z = m.userData.base + t * m.userData.speed;
        m.material.opacity = 0.2 * easeOutCubic(range(t, 54.2, 55.5));
      });
      burst.material.uniforms.uAge.value = Math.max(0, t - 54);
      burst.visible = t >= 54;

      show(name, t, 55.0);
      show(tag, t, 55.6);
      pop(plat, t, 57);
      pop(meta, t, 59);
      show(link, t, 59.25);
    },
  };
}
