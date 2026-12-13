// 30–38 s: the AI assistant beside the terminal, wrapped in a pulsing
// network; three hubs light up for the open API, MCP and Skill.

import * as THREE from 'three';
import { stage, makeGlow, glowTexture } from '../env.js';
import { makePanel, setPanel } from '../panel.js';
import { makeLabel } from '../text.js';
import { range, easeOutCubic, easeInOutCubic, mulberry32, pulse, clamp } from '../util.js';
import { perspective, title, chips, show, pop, fadeOutAt } from './common.js';

function makeNetwork(seed = 3, count = 70) {
  const rnd = mulberry32(seed);
  const nodes = [];
  while (nodes.length < count) {
    const v = new THREE.Vector3((rnd() - 0.5) * 2, (rnd() - 0.5) * 2, (rnd() - 0.5) * 2);
    if (v.length() > 1 || v.length() < 0.45) continue;
    v.multiply(new THREE.Vector3(8.5, 4.2, 4));
    if (Math.abs(v.x) < 2.8 && Math.abs(v.y) < 3.4 && v.z > -1.5) continue; // keep the panel clear
    nodes.push(v);
  }
  const edges = [];
  nodes.forEach((n, i) => {
    const near = nodes.map((m, j) => [n.distanceTo(m), j]).filter(([d, j]) => j !== i).sort((x, y) => x[0] - y[0]).slice(0, 3);
    for (const [, j] of near) if (i < j || !edges.some(([x, y]) => x === j && y === i)) edges.push([i, j]);
  });
  const pos = new Float32Array(edges.length * 6);
  const aT = new Float32Array(edges.length * 2);
  const aPh = new Float32Array(edges.length * 2);
  edges.forEach(([i, j], k) => {
    nodes[i].toArray(pos, k * 6);
    nodes[j].toArray(pos, k * 6 + 3);
    aT[k * 2] = 0;
    aT[k * 2 + 1] = 1;
    aPh[k * 2] = aPh[k * 2 + 1] = rnd();
  });
  const geo = new THREE.BufferGeometry();
  geo.setAttribute('position', new THREE.BufferAttribute(pos, 3));
  geo.setAttribute('aT', new THREE.BufferAttribute(aT, 1));
  geo.setAttribute('aPh', new THREE.BufferAttribute(aPh, 1));
  const lines = new THREE.LineSegments(
    geo,
    new THREE.ShaderMaterial({
      uniforms: { uTime: { value: 0 }, uFlow: { value: 0.3 }, uOpacity: { value: 0 } },
      vertexShader: /* glsl */ `
        attribute float aT;
        attribute float aPh;
        varying float vT;
        varying float vPh;
        void main() { vT = aT; vPh = aPh; gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0); }`,
      fragmentShader: /* glsl */ `
        uniform float uTime, uFlow, uOpacity;
        varying float vT;
        varying float vPh;
        void main() {
          float head = fract(vPh + uTime * (0.35 + vPh * 0.5));
          float d = vT - head;
          float p = exp(-d * d * 220.0) * uFlow;
          vec3 c = vec3(0.08, 0.35, 0.8) * 0.35 + vec3(0.5, 0.85, 1.0) * p * 2.2;
          gl_FragColor = vec4(c * uOpacity, 1.0);
        }`,
      transparent: true,
      depthWrite: false,
      blending: THREE.AdditiveBlending,
    }),
  );
  const ppos = new Float32Array(nodes.length * 3);
  const prand = new Float32Array(nodes.length);
  nodes.forEach((n, i) => {
    n.toArray(ppos, i * 3);
    prand[i] = rnd();
  });
  const pgeo = new THREE.BufferGeometry();
  pgeo.setAttribute('position', new THREE.BufferAttribute(ppos, 3));
  pgeo.setAttribute('aRand', new THREE.BufferAttribute(prand, 1));
  const points = new THREE.Points(
    pgeo,
    new THREE.ShaderMaterial({
      uniforms: { uTime: { value: 0 }, uFlare: { value: 0 }, uOpacity: { value: 0 }, map: { value: glowTexture() } },
      vertexShader: /* glsl */ `
        attribute float aRand;
        uniform float uTime, uFlare;
        varying float vA;
        void main() {
          vec4 mv = modelViewMatrix * vec4(position, 1.0);
          gl_Position = projectionMatrix * mv;
          vA = 0.55 + 0.45 * sin(uTime * (1.5 + aRand * 3.0) + aRand * 20.0) + uFlare;
          gl_PointSize = (7.0 + aRand * 9.0) * (1.0 + uFlare * 0.6) * (18.0 / -mv.z);
        }`,
      fragmentShader: /* glsl */ `
        uniform sampler2D map;
        uniform float uOpacity;
        varying float vA;
        void main() {
          float a = texture2D(map, gl_PointCoord).r;
          gl_FragColor = vec4(vec3(0.45, 0.78, 1.0) * a * vA * uOpacity * 1.5, 1.0);
        }`,
      transparent: true,
      depthWrite: false,
      blending: THREE.AdditiveBlending,
    }),
  );
  const group = new THREE.Group();
  group.add(lines, points);
  return { group, lines, points, nodes };
}

export function create({ hud, assets, copy, def }) {
  const scene = new THREE.Scene();
  const camera = perspective(35);
  const env = stage(scene, { grid: false, dust: { count: 1100 }, bg: { tint: '#0b1a3a', cy: 0.5, r: 0.8 } });

  const settings = makePanel(assets.aiSettings, { width: 8.4, radius: 0.12, glow: 0.25 });
  settings.position.set(-3.6, 0.2, -5);
  settings.rotation.y = 0.35;
  scene.add(settings);
  const chat = makePanel(assets.term, { width: 3.25, crop: [1969, 90, 933, 1663], radius: 0.16, glow: 0.55 });
  scene.add(chat);

  const net = makeNetwork();
  scene.add(net.group);

  const hubNames = copy.ai.points[2].split(' · ');
  const hubPos = [new THREE.Vector3(-5.2, 1.8, 0.8), new THREE.Vector3(5.4, 1.4, 0.6), new THREE.Vector3(4.6, -2.1, 1.2)];
  const hubs = hubPos.map((p, i) => {
    const g = makeGlow('#2BB5F8', 2.4, 0);
    g.position.copy(p);
    scene.add(g);
    const l = makeLabel(hubNames[i], { size: 34, weight: 700, align: 'center', pill: { fill: 'rgba(10,40,90,0.85)', stroke: 'rgba(120,200,255,0.8)' } });
    l.mesh.scale.setScalar(0.0115);
    l.mat.depthTest = false;
    l.mat.uniforms.tint.value.setScalar(0.64);
    scene.add(l.mesh);
    return { g, l, p };
  });
  // Beams from each hub to the assistant.
  const beamGeo = new THREE.BufferGeometry().setFromPoints(hubPos.flatMap((p) => [p, new THREE.Vector3(0, 0, 0.2)]));
  const beams = new THREE.LineSegments(beamGeo, new THREE.LineBasicMaterial({ color: new THREE.Color('#2BB5F8').multiplyScalar(1.4), transparent: true, blending: THREE.AdditiveBlending, depthWrite: false }));
  scene.add(beams);

  const head = title(hud, copy.ai.title);
  const pts = chips(hud, copy.ai.points);

  return {
    scene,
    camera,
    bloom: { strength: 0.95, radius: 0.6, threshold: 0.7 },
    update(t) {
      const d = easeInOutCubic(range(t, 30, 38));
      const ang = -0.28 + d * 0.5;
      camera.position.set(Math.sin(ang) * 15.5, 0.6 - d * 0.4, Math.cos(ang) * 15.5);
      camera.lookAt(0, -0.35, 0);
      env.set(t, camera);
      const fo = fadeOutAt(t, def.end, 0.25);

      const inK = easeOutCubic(range(t, 30, 30.8));
      chat.position.set(0, -0.35 - (1 - inK) * 1.5, (1 - inK) * 4);
      chat.rotation.set((1 - inK) * 0.4, 0, 0);
      setPanel(chat, { opacity: inK * fo, sheen: -1 + range(t, 30.5, 32) * 3.5 });
      setPanel(settings, { opacity: easeOutCubic(range(t, 30.3, 31.2)) * 0.75 * fo, dim: 0.35 });

      net.group.rotation.y = (t - 30) * 0.05;
      const lu = net.lines.material.uniforms;
      lu.uTime.value = t;
      lu.uOpacity.value = range(t, 30.2, 31) * fo;
      lu.uFlow.value = 0.35 + 0.9 * (range(t, 31.8, 32.2) - range(t, 33.6, 34.5)) + 0.4 * range(t, 35.8, 36.3);
      const pu = net.points.material.uniforms;
      pu.uTime.value = t;
      pu.uOpacity.value = range(t, 30.1, 30.7) * fo;
      pu.uFlare.value = pulse(t, 30.5, 2.5) * 1.2;

      hubs.forEach(({ g, l, p }, i) => {
        const k = range(t, 36 + i * 0.12, 36.4 + i * 0.12);
        g.material.opacity = k * (0.45 + 0.1 * Math.sin(t * 6 + i)) * fo;
        g.scale.setScalar(1.8 + pulse(t, 36 + i * 0.12, 4) * 2.5);
        l.mesh.position.copy(p).add(new THREE.Vector3(0, 0.85, 0));
        l.mesh.quaternion.copy(camera.quaternion);
        l.mat.uniforms.opacity.value = k * fo;
        l.mat.uniforms.reveal.value = 1;
        l.mesh.visible = k > 0;
      });
      beams.material.opacity = range(t, 36.2, 36.7) * (0.5 + 0.2 * Math.sin(t * 10)) * fo;
      beams.visible = t > 36.2;

      show(head, t, 30.4, def.end);
      pop(pts[0], t, 32, def.end);
      pop(pts[1], t, 34, def.end);
      pop(pts[2], t, 36, def.end);
    },
  };
}
