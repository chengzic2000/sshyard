// 44–50 s: a lock slams shut, ciphertext streams around it, a shield ring
// closes, and the backup destinations orbit the sealed vault.

import * as THREE from 'three';
import { RoundedBoxGeometry } from 'three/addons/geometries/RoundedBoxGeometry.js';
import { RoomEnvironment } from 'three/addons/environments/RoomEnvironment.js';
import { stage, makeGlow } from '../env.js';
import { canvasTexture, font, makeLabel } from '../text.js';
import { range, easeOutCubic, easeInCubic, easeInOutCubic, mulberry32, pulse, clamp } from '../util.js';
import { perspective, title, chips, show, pop, fadeOutAt } from './common.js';
import { makeBurst } from './logo.js';

function hexTexture() {
  const c = document.createElement('canvas');
  c.width = 2048;
  c.height = 1024;
  const g = c.getContext('2d');
  const rnd = mulberry32(99);
  g.font = font(26, 500);
  g.textBaseline = 'top';
  const hex = '0123456789abcdef';
  for (let col = 0; col < 2048 / 30; col++) {
    for (let row = 0; row < 1024 / 32; row++) {
      const a = rnd();
      if (a < 0.35) continue;
      g.fillStyle = `rgba(${a > 0.93 ? '190,230,255' : '43,150,248'},${0.25 + a * 0.6})`;
      g.fillText(hex[Math.floor(rnd() * 16)], col * 30 + 6, row * 32);
    }
  }
  const tex = canvasTexture(c);
  tex.wrapS = tex.wrapT = THREE.RepeatWrapping;
  tex.repeat.set(3, 1);
  return tex;
}

function makeLock() {
  const g = new THREE.Group();
  const metal = new THREE.MeshPhysicalMaterial({ color: '#1b2a44', metalness: 0.9, roughness: 0.22, clearcoat: 1, clearcoatRoughness: 0.1 });
  const body = new THREE.Mesh(new RoundedBoxGeometry(2.6, 2.1, 0.9, 6, 0.28), metal);
  g.add(body);
  const edge = new THREE.Mesh(new RoundedBoxGeometry(2.66, 2.16, 0.6, 6, 0.3), new THREE.MeshBasicMaterial({ color: new THREE.Color('#1984FC').multiplyScalar(1.4), transparent: true, opacity: 0.35, blending: THREE.AdditiveBlending, depthWrite: false }));
  g.add(edge);
  const keyMat = new THREE.MeshBasicMaterial({ color: new THREE.Color('#2BB5F8').multiplyScalar(2) });
  const hole = new THREE.Mesh(new THREE.CircleGeometry(0.2, 32), keyMat);
  hole.position.set(0, 0.12, 0.46);
  const slot = new THREE.Mesh(new THREE.PlaneGeometry(0.14, 0.42), keyMat);
  slot.position.set(0, -0.18, 0.46);
  g.add(hole, slot);
  const shackle = new THREE.Group();
  const shMat = new THREE.MeshPhysicalMaterial({ color: '#9fb6d6', metalness: 1, roughness: 0.18 });
  const arc = new THREE.Mesh(new THREE.TorusGeometry(0.78, 0.17, 20, 48, Math.PI), shMat);
  arc.position.y = 0.95;
  const legL = new THREE.Mesh(new THREE.CylinderGeometry(0.17, 0.17, 0.95, 20), shMat);
  legL.position.set(-0.78, 0.48, 0);
  const legR = legL.clone();
  legR.position.x = 0.78;
  shackle.add(arc, legL, legR);
  // Pivot about the left leg so it can swing open.
  const pivot = new THREE.Group();
  pivot.position.set(-0.78, 0.7, 0);
  shackle.position.set(0.78, 0, 0);
  pivot.add(shackle);
  g.add(pivot);
  g.userData = { pivot, keyMat, edge };
  return g;
}

export function create({ hud, copy, def, renderer }) {
  const scene = new THREE.Scene();
  const camera = perspective(35);
  const env = stage(scene, { gridY: -3.4, dust: { count: 900 }, bg: { tint: '#0a1530', cy: 0.5 } });
  const pmrem = new THREE.PMREMGenerator(renderer);
  scene.environment = pmrem.fromScene(new RoomEnvironment(), 0.04).texture;
  scene.environmentIntensity = 0.9;
  const key = new THREE.DirectionalLight('#cfe4ff', 2.5);
  key.position.set(4, 6, 6);
  scene.add(key);
  const blue = new THREE.PointLight('#1984FC', 80, 20);
  blue.position.set(-3, -1, 3);
  scene.add(blue);

  const lock = makeLock();
  scene.add(lock);
  const halo = makeGlow('#1984FC', 10, 0.4);
  halo.position.set(0, 0.3, -1.5);
  scene.add(halo);

  const cyl = new THREE.Mesh(
    new THREE.CylinderGeometry(7.5, 7.5, 9, 64, 1, true),
    new THREE.MeshBasicMaterial({ map: hexTexture(), transparent: true, side: THREE.BackSide, blending: THREE.AdditiveBlending, depthWrite: false, opacity: 0 }),
  );
  scene.add(cyl);

  // Shield ring: six arcs that close in on the second latch.
  const ring = new THREE.Group();
  const segs = [];
  for (let i = 0; i < 6; i++) {
    const m = new THREE.Mesh(new THREE.TorusGeometry(2.35, 0.05, 8, 40, (Math.PI * 2) / 6 - 0.12), new THREE.MeshBasicMaterial({ color: new THREE.Color('#2BB5F8').multiplyScalar(1.8), transparent: true, blending: THREE.AdditiveBlending, depthWrite: false }));
    m.rotation.z = (i * Math.PI * 2) / 6;
    ring.add(m);
    segs.push(m);
  }
  ring.position.set(0, 0.3, 0);
  scene.add(ring);
  const shock = new THREE.Mesh(new THREE.RingGeometry(0.98, 1, 96), new THREE.MeshBasicMaterial({ color: new THREE.Color('#8fd0ff').multiplyScalar(1.5), transparent: true, blending: THREE.AdditiveBlending, depthWrite: false, side: THREE.DoubleSide }));
  shock.position.set(0, 0.3, 0.5);
  scene.add(shock);
  const burst = makeBurst(500, 21, 6);
  burst.position.set(0, 0.3, 0.5);
  scene.add(burst);

  const targets = copy.security.targets.map((s) => {
    const l = makeLabel(s, { size: 34, weight: 500, align: 'center', pill: { fill: 'rgba(10,40,90,0.85)', stroke: 'rgba(120,200,255,0.75)' } });
    l.mesh.scale.setScalar(0.0105);
    l.mat.depthTest = true;
    l.mat.uniforms.tint.value.setScalar(0.64);
    scene.add(l.mesh);
    return l;
  });

  const head = title(hud, copy.security.title, { size: 72 });
  const pts = chips(hud, copy.security.points);

  return {
    scene,
    camera,
    bloom: { strength: 0.9, radius: 0.55, threshold: 0.72 },
    update(t) {
      const d = easeInOutCubic(range(t, 44, 50));
      camera.position.set(Math.sin(-0.35 + d * 0.6) * 14, 1.2 - d * 0.5, Math.cos(-0.35 + d * 0.6) * 14);
      camera.lookAt(0, 0.6, 0);
      env.set(t, camera);
      const fo = fadeOutAt(t, def.end, 0.25);

      // The lock rises in, swings shut and slams down exactly on the cue at 45.0.
      const inK = easeOutCubic(range(t, 44, 44.6));
      lock.position.set(0, -0.2 - (1 - inK) * 3, 0);
      lock.rotation.y = (1 - inK) * 1.2 + Math.sin(t * 0.6) * 0.08;
      const swing = easeInOutCubic(range(t, 44.3, 44.75));
      const slam = easeInCubic(range(t, 44.75, 45.0));
      const settle = t > 45 ? Math.sin((t - 45) * 30) * Math.exp(-(t - 45) * 10) * 0.05 : 0;
      lock.userData.pivot.rotation.y = (1 - swing) * 1.6;
      lock.userData.pivot.position.y = 0.7 + (1 - slam) * 0.5 - settle;
      const glowK = pulse(t, 45, 3) + pulse(t, 48, 3);
      lock.userData.keyMat.color.setScalar(1).multiply(new THREE.Color('#2BB5F8')).multiplyScalar(1.6 + glowK * 3);
      lock.userData.edge.material.opacity = 0.25 + glowK * 0.6;
      lock.visible = fo > 0.01;
      halo.material.opacity = (0.35 + glowK * 0.8) * fo;

      const sk = Math.max(0, t - 45);
      shock.visible = t >= 45 && sk < 1.2;
      shock.scale.setScalar(1 + easeOutCubic(clamp(sk / 1.2)) * 7);
      shock.material.opacity = 1 - clamp(sk / 1.2);
      burst.visible = t >= 48;
      burst.material.uniforms.uAge.value = Math.max(0, t - 48);

      const hexK = range(t, 45.2, 46) * (0.35 + 0.65 * range(t, 45.9, 46.3));
      cyl.material.opacity = hexK * 0.75 * fo;
      cyl.material.map.offset.set(t * 0.01, t * 0.12 + range(t, 46, 47.5) * 0.4);
      cyl.rotation.y = t * 0.03;

      ring.quaternion.copy(camera.quaternion);
      segs.forEach((m, i) => {
        const e = easeInCubic(range(t, 47.3 + i * 0.03, 48));
        const a = (i * Math.PI * 2) / 6;
        const r = (1 - e) * 2.5;
        m.position.set(Math.cos(a + 0.5) * r, Math.sin(a + 0.5) * r, 0);
        m.rotation.z = a + (1 - e) * 1.2;
        m.material.opacity = range(t, 47.2, 47.6) * (1 + pulse(t, 48, 4) * 1.5) * fo;
      });
      ring.visible = t > 47.2;

      targets.forEach((l, i) => {
        const k = range(t, 46.4 + i * 0.2, 46.8 + i * 0.2);
        const a = (i / targets.length) * Math.PI * 2 + (t - 46) * 0.45;
        l.mesh.position.set(Math.cos(a) * 4.3, 0.3 + Math.sin(a * 2) * 0.3 + (i % 2 ? 1.1 : -1.0), Math.sin(a) * 2.6);
        l.mesh.quaternion.copy(camera.quaternion);
        l.mat.uniforms.opacity.value = k * fo;
        l.mat.uniforms.reveal.value = 1;
        l.mesh.visible = k > 0;
      });

      show(head, t, 44.3, def.end);
      pop(pts[0], t, 45.2, def.end);
      pop(pts[1], t, 46.2, def.end);
    },
  };
}
