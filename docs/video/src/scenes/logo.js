// 4–10 s: the arch logo is drawn in light, the real logo fills in, the name
// and tagline appear, then the camera flies through the arch.

import * as THREE from 'three';
import { stage, makeGlow } from '../env.js';
import { makePanel, setPanel } from '../panel.js';
import { mulberry32, range, easeOutCubic, easeInOutCubic, pulse } from '../util.js';
import { perspective, title, subtitle, show, fadeOutAt } from './common.js';

const S = 5; // world size of the 1024 px icon
const Y0 = 0.85;
export const iconToWorld = (px, py, size = S, y0 = Y0) => new THREE.Vector3(((px - 512) / 1024) * size, ((512 - py) / 1024) * size + y0, 0);

// Centre lines of the logo's strokes, in icon pixels (1024 × 1024).
export function logoStrokes() {
  const arch = [];
  arch.push([214, 722], [252, 722], [291, 722], [291, 640], [291, 560], [291, 495]);
  for (let i = 1; i < 40; i++) {
    const a = Math.PI - (i / 40) * Math.PI;
    arch.push([512 + Math.cos(a) * 221, 495 - Math.sin(a) * 221]);
  }
  arch.push([733, 495], [733, 560], [733, 640], [733, 722], [772, 722], [810, 722]);
  return {
    arch,
    prompt: [[437, 413], [467, 441], [497, 470], [467, 498], [437, 527]],
    under: [[532, 531], [565, 531], [598, 531]],
    road: [[452, 615], [540, 622], [602, 645], [584, 674], [520, 708], [440, 748], [393, 792]],
  };
}

function tube(points, radius, toWorld) {
  const curve = new THREE.CatmullRomCurve3(points.map(([x, y]) => toWorld(x, y)), false, 'centripetal', 0.2);
  const geo = new THREE.TubeGeometry(curve, Math.max(40, points.length * 12), radius, 10, false);
  const mat = new THREE.MeshBasicMaterial({ color: new THREE.Color('#5fc0ff').multiplyScalar(1.6), transparent: true, blending: THREE.AdditiveBlending, depthWrite: false });
  const mesh = new THREE.Mesh(geo, mat);
  mesh.userData.curve = curve;
  mesh.userData.total = geo.index.count;
  return mesh;
}

function setDraw(mesh, k) {
  const total = mesh.userData.total;
  mesh.geometry.setDrawRange(0, Math.floor((total * k) / 6) * 6);
  mesh.visible = k > 0;
}

// Sparks thrown out by the impact at `t0`.
export function makeBurst(count, seed, radius = 9) {
  const rnd = mulberry32(seed);
  const dir = new Float32Array(count * 3);
  const rand = new Float32Array(count);
  for (let i = 0; i < count; i++) {
    const u = rnd() * 2 - 1;
    const th = rnd() * Math.PI * 2;
    const s = Math.sqrt(1 - u * u);
    const r = 0.25 + rnd() * 0.75;
    dir[i * 3] = s * Math.cos(th) * r;
    dir[i * 3 + 1] = u * r;
    dir[i * 3 + 2] = s * Math.sin(th) * r * 0.4;
    rand[i] = rnd();
  }
  const geo = new THREE.BufferGeometry();
  geo.setAttribute('position', new THREE.BufferAttribute(dir, 3));
  geo.setAttribute('aRand', new THREE.BufferAttribute(rand, 1));
  const mat = new THREE.ShaderMaterial({
    uniforms: { uAge: { value: 0 }, uRadius: { value: radius }, uOpacity: { value: 1 } },
    vertexShader: /* glsl */ `
      attribute float aRand;
      uniform float uAge;
      uniform float uRadius;
      varying float vA;
      void main() {
        float k = 1.0 - exp(-uAge * (1.5 + aRand * 2.5));
        vec3 p = position * uRadius * k;
        p.y -= uAge * uAge * 0.15;
        vec4 mv = modelViewMatrix * vec4(p, 1.0);
        gl_Position = projectionMatrix * mv;
        float tw = 0.5 + 0.5 * sin(uAge * (8.0 + aRand * 20.0) + aRand * 30.0);
        vA = exp(-uAge * (0.6 + aRand * 1.2)) * (0.4 + 0.6 * tw);
        gl_PointSize = (2.0 + aRand * 5.0) * (14.0 / -mv.z);
      }`,
    fragmentShader: /* glsl */ `
      uniform float uOpacity;
      varying float vA;
      void main() {
        float a = smoothstep(0.5, 0.0, length(gl_PointCoord - 0.5));
        gl_FragColor = vec4(vec3(0.6, 0.85, 1.0) * a * vA * uOpacity * 1.8, 1.0);
      }`,
    transparent: true,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
  });
  const pts = new THREE.Points(geo, mat);
  pts.frustumCulled = false;
  return pts;
}

export function create({ hud, assets, copy, def }) {
  const scene = new THREE.Scene();
  const camera = perspective(35);
  const env = stage(scene, { grid: false, dust: { count: 1200, size: 1.8, speed: 0.5 }, bg: { tint: '#0b1d3d', cy: 0.4, r: 0.8 } });

  const halo = makeGlow('#1984FC', 14, 0);
  halo.position.copy(iconToWorld(512, 560));
  halo.position.z = -1;
  scene.add(halo);

  const strokes = logoStrokes();
  const toW = (x, y) => iconToWorld(x, y);
  const tubes = {
    arch: tube(strokes.arch, 0.05, toW),
    prompt: tube(strokes.prompt, 0.045, toW),
    under: tube(strokes.under, 0.045, toW),
    road: tube(strokes.road, 0.045, toW),
  };
  Object.values(tubes).forEach((m) => scene.add(m));
  const sparks = Object.keys(tubes).map(() => {
    const g = makeGlow('#bfe6ff', 0.9, 0);
    scene.add(g);
    return g;
  });
  const timing = { arch: [4.05, 5.25], prompt: [4.55, 5.2], under: [5.05, 5.35], road: [4.85, 5.6] };

  const icon = makePanel(assets.icon, { width: S, keyWhite: true, radius: 0.001, margin: 0.001, glow: 0, rim: '#000000' });
  icon.position.set(0, Y0, 0.01);
  scene.add(icon);

  const burst = makeBurst(900, 11, 10);
  burst.position.copy(iconToWorld(512, 560));
  scene.add(burst);

  const name = title(hud, copy.logo.name, { y: -150, size: 124, weight: 900 });
  const tag = subtitle(hud, copy.logo.tagline, { y: -262, size: 42 });

  return {
    scene,
    camera,
    bloom: { strength: 1.1, radius: 0.6, threshold: 0.6 },
    update(t) {
      // Slow push in, then a fast flight through the arch on the riser.
      const target = iconToWorld(512, 576);
      const push = easeInOutCubic(range(t, 4, 8));
      const fly = Math.pow(range(t, 8.1, 10), 2.6);
      const z = 15.5 - push * 1.5 - fly * 13.6;
      camera.position.set(target.x * fly, Y0 - 0.9 + (target.y - Y0 + 0.9) * fly - 0.6 * (1 - fly), z);
      camera.lookAt(target.x * fly, Y0 - 0.9 + (target.y - Y0 + 0.9) * fly, 0);
      env.set(t, camera);

      for (const [k, m] of Object.entries(tubes)) {
        const [a, b] = timing[k];
        const p = easeOutCubic(range(t, a, b));
        setDraw(m, p);
        m.material.opacity = 1 - range(t, 5.9, 6.8) * 0.85;
        const spark = sparks[Object.keys(tubes).indexOf(k)];
        spark.position.copy(m.userData.curve.getPointAt(Math.min(0.999, Math.max(0.001, p))));
        spark.material.opacity = p > 0 && p < 1 ? 1 : Math.max(0, 1 - (t - b) * 4) * (p >= 1 ? 1 : 0);
      }

      const fill = easeOutCubic(range(t, 5.3, 6.3));
      setPanel(icon, { opacity: fill, sheen: -1 + range(t, 6.2, 7.6) * 3.4 });
      halo.material.opacity = 0.18 + 0.35 * fill + pulse(t, 4, 2) * 0.6;
      halo.scale.setScalar(10 + 6 * pulse(t, 4, 1.5) + fill * 2);

      burst.material.uniforms.uAge.value = Math.max(0, t - 4);
      burst.visible = t >= 4;

      const out = 1 - range(t, 8.3, 8.9);
      show(name, t, 6.5);
      name.mat.uniforms.opacity.value *= out;
      show(tag, t, 7.0);
      tag.mat.uniforms.opacity.value *= out;
      if (fadeOutAt(t, def.end) <= 0) name.mesh.visible = false;
    },
  };
}
