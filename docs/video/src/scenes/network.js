// 50–54 s: this computer → jump host → proxy → server, pulses racing along
// the route; on the riser the camera pulls back to a whole web of servers.

import * as THREE from 'three';
import { stage, makeGlow, glowTexture } from '../env.js';
import { makeLabel } from '../text.js';
import { range, easeOutCubic, easeInExpo, mulberry32, pulse } from '../util.js';
import { perspective, title, chips, show, pop, fadeOutAt } from './common.js';

function makeWeb(count = 420, radius = 26) {
  const rnd = mulberry32(17);
  const pts = [];
  for (let i = 0; i < count; i++) {
    const u = rnd() * 2 - 1;
    const th = rnd() * Math.PI * 2;
    const r = radius * (0.55 + rnd() * 0.45);
    const s = Math.sqrt(1 - u * u);
    pts.push(new THREE.Vector3(s * Math.cos(th) * r, u * r * 0.6, s * Math.sin(th) * r - 6));
  }
  const seg = [];
  pts.forEach((p, i) => {
    const near = pts.map((q, j) => [p.distanceToSquared(q), j]).sort((a, b) => a[0] - b[0]).slice(1, 3);
    near.forEach(([, j]) => seg.push(p, pts[j]));
  });
  const lines = new THREE.LineSegments(new THREE.BufferGeometry().setFromPoints(seg), new THREE.LineBasicMaterial({ color: new THREE.Color('#1984FC').multiplyScalar(0.7), transparent: true, blending: THREE.AdditiveBlending, depthWrite: false }));
  const dots = new THREE.Points(new THREE.BufferGeometry().setFromPoints(pts), new THREE.PointsMaterial({ map: glowTexture(), color: new THREE.Color('#7fc8ff').multiplyScalar(1.4), size: 0.9, transparent: true, blending: THREE.AdditiveBlending, depthWrite: false }));
  const g = new THREE.Group();
  g.add(lines, dots);
  return { g, lines, dots };
}

function makeNode() {
  const g = new THREE.Group();
  const core = new THREE.Mesh(new THREE.IcosahedronGeometry(0.42, 1), new THREE.MeshBasicMaterial({ color: new THREE.Color('#1984FC').multiplyScalar(1.3), wireframe: true, transparent: true }));
  const inner = new THREE.Mesh(new THREE.IcosahedronGeometry(0.22, 2), new THREE.MeshBasicMaterial({ color: new THREE.Color('#bfe6ff').multiplyScalar(1.6), transparent: true }));
  const glow = makeGlow('#2BB5F8', 2.6, 0.7);
  g.add(core, inner, glow);
  g.userData = { core, inner, glow };
  return g;
}

export function create({ hud, copy, def }) {
  const scene = new THREE.Scene();
  const camera = perspective(38);
  const env = stage(scene, { gridY: -3.2, dust: { count: 1000 }, bg: { tint: '#091733', cy: 0.5 } });

  const P = [new THREE.Vector3(-6.2, -0.7, 0), new THREE.Vector3(-2.1, 1.0, -0.8), new THREE.Vector3(2.1, -0.9, -0.4), new THREE.Vector3(6.2, 0.7, 0)];
  const nodes = P.map((p) => {
    const n = makeNode();
    n.position.copy(p);
    scene.add(n);
    return n;
  });
  const curve = new THREE.CatmullRomCurve3(P, false, 'centripetal');
  const path = new THREE.Mesh(new THREE.TubeGeometry(curve, 200, 0.03, 8, false), new THREE.MeshBasicMaterial({ color: new THREE.Color('#1984FC').multiplyScalar(1.2), transparent: true, blending: THREE.AdditiveBlending, depthWrite: false }));
  scene.add(path);
  const pulses = Array.from({ length: 5 }, () => {
    const s = makeGlow('#cfeeff', 1.1, 0);
    scene.add(s);
    return s;
  });
  const web = makeWeb();
  scene.add(web.g);

  const labels = copy.network.nodes.map((s) => {
    const l = makeLabel(s, { size: 34, weight: 500, align: 'center', color: '#dce9ff' });
    l.mesh.scale.setScalar(0.0115);
    l.mat.uniforms.tint.value.setScalar(0.62);
    scene.add(l.mesh);
    return l;
  });

  const head = title(hud, copy.network.title);
  const pts = chips(hud, copy.network.points);

  return {
    scene,
    camera,
    bloom: { strength: 1.0, radius: 0.6, threshold: 0.68 },
    update(t) {
      const back = easeInExpo(range(t, 52, 54));
      camera.position.set(0.6 - back * 0.6, 1.2 + back * 10, 13 + back * 34);
      camera.lookAt(0, 0, -back * 6);
      camera.rotation.z += back * 0.25;
      env.set(t, camera, { gridOpacity: 1 - back });
      const fo = 1 - range(t, 53.6, 54);

      nodes.forEach((n, i) => {
        const k = easeOutCubic(range(t, 50 + i * 0.12, 50.5 + i * 0.12));
        n.scale.setScalar(k * (1 + pulse(t, 50.5 + i * 0.25, 6) * 0.5));
        n.userData.core.rotation.set(t * 0.6 + i, t * 0.8, 0);
        n.visible = k > 0;
      });
      const draw = easeOutCubic(range(t, 50.1, 50.6));
      path.geometry.setDrawRange(0, Math.floor((path.geometry.index.count * draw) / 6) * 6);
      path.material.opacity = fo;

      pulses.forEach((s, i) => {
        const k = (t - 50.5 - i * 0.28) / 1.1;
        const on = k > 0;
        const u = ((k % 1) + 1) % 1;
        curve.getPointAt(u, s.position);
        s.material.opacity = on ? Math.sin(Math.PI * u) * fo : 0;
      });

      labels.forEach((l, i) => {
        const k = range(t, 50.3 + i * 0.12, 50.7 + i * 0.12);
        l.mesh.position.copy(P[i]).add(new THREE.Vector3(0, -0.95, 0.3));
        l.mesh.quaternion.copy(camera.quaternion);
        l.mat.uniforms.opacity.value = k * (1 - back);
        l.mat.uniforms.reveal.value = 1;
        l.mesh.visible = k > 0;
      });

      web.g.rotation.y = t * 0.05;
      web.lines.material.opacity = 0.15 + 0.6 * range(t, 51.8, 53.5);
      web.dots.material.opacity = 0.3 + 0.7 * range(t, 51.8, 53.5);

      const hudOut = fadeOutAt(t, 52.6, 0.4);
      show(head, t, 50.2);
      head.mat.uniforms.opacity.value *= hudOut;
      pts.forEach((l, i) => {
        pop(l, t, 50.6 + i * 0.5);
        l.mat.uniforms.opacity.value *= hudOut;
      });
    },
  };
}
