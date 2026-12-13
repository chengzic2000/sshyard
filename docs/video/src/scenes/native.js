// 10–16 s: one native app on macOS, Windows and Linux. Three windows, each
// with its platform's title bar around the real app, land on the beat.

import * as THREE from 'three';
import { stage, makeGlow } from '../env.js';
import { makePanel, setPanel } from '../panel.js';
import { canvasTexture, font, makeLabel } from '../text.js';
import { range, easeOutCubic, easeOutBack, easeInOutCubic, clamp } from '../util.js';
import { perspective, title, subtitle, show, pop, fadeOutAt } from './common.js';

const CROP_Y = 80; // skip the screenshot's own tab row, which carries macOS controls

function windowTexture(img, platform) {
  const W = 1600;
  const bar = 54;
  const bodyH = Math.round((W * (img.height - CROP_Y)) / img.width);
  const c = document.createElement('canvas');
  c.width = W;
  c.height = bar + bodyH;
  const g = c.getContext('2d');
  g.fillStyle = { mac: '#2a2a2e', win: '#202124', linux: '#2c2c2c' }[platform];
  g.fillRect(0, 0, W, bar);
  g.drawImage(img, 0, CROP_Y, img.width, img.height - CROP_Y, 0, bar, W, bodyH);
  g.fillStyle = 'rgba(255,255,255,0.06)';
  g.fillRect(0, bar - 1, W, 1);
  g.font = font(19, 500);
  g.fillStyle = '#a8adb7';
  g.textAlign = 'center';
  g.textBaseline = 'middle';
  g.fillText('SSHYard', W / 2, bar / 2 + 1);
  const cy = bar / 2;
  if (platform === 'mac') {
    ['#ff5f57', '#febc2e', '#28c840'].forEach((col, i) => {
      g.beginPath();
      g.arc(28 + i * 26, cy, 8.5, 0, Math.PI * 2);
      g.fillStyle = col;
      g.fill();
    });
  } else if (platform === 'win') {
    g.strokeStyle = '#d5d8de';
    g.lineWidth = 1.6;
    const x0 = W - 3 * 66;
    g.beginPath();
    g.moveTo(x0 + 26, cy);
    g.lineTo(x0 + 40, cy);
    g.stroke();
    g.strokeRect(x0 + 66 + 26, cy - 7, 14, 14);
    g.beginPath();
    g.moveTo(x0 + 132 + 26, cy - 7);
    g.lineTo(x0 + 132 + 40, cy + 7);
    g.moveTo(x0 + 132 + 40, cy - 7);
    g.lineTo(x0 + 132 + 26, cy + 7);
    g.stroke();
  } else {
    g.strokeStyle = '#e4e6ea';
    g.lineWidth = 1.8;
    [0, 1, 2].forEach((i) => {
      const x = W - 112 + i * 38;
      g.beginPath();
      g.arc(x, cy, 12, 0, Math.PI * 2);
      g.fillStyle = '#45474c';
      g.fill();
      g.beginPath();
      if (i === 0) {
        g.moveTo(x - 5, cy + 3);
        g.lineTo(x + 5, cy + 3);
      } else if (i === 1) {
        g.rect(x - 4.5, cy - 4.5, 9, 9);
      } else {
        g.moveTo(x - 4.5, cy - 4.5);
        g.lineTo(x + 4.5, cy + 4.5);
        g.moveTo(x + 4.5, cy - 4.5);
        g.lineTo(x - 4.5, cy + 4.5);
      }
      g.stroke();
    });
  }
  return canvasTexture(c);
}

export function create({ hud, assets, copy, def }) {
  const scene = new THREE.Scene();
  const camera = perspective(35);
  const env = stage(scene, { gridY: -3.3, dust: { count: 1000 }, bg: { tint: '#0a1a38', cy: 0.55 } });
  const img = assets.term.image;
  const panels = ['mac', 'win', 'linux'].map((k) => {
    const p = makePanel(windowTexture(img, k), { width: 4.7, radius: 0.12, margin: 0.5, glow: 0.4 });
    scene.add(p);
    return p;
  });
  const glow = makeGlow('#1984FC', 22, 0.35);
  glow.position.set(0, -1, -6);
  scene.add(glow);

  const head = title(hud, copy.native.title, { size: 72 });
  const sub = subtitle(hud, copy.native.sub);
  const labels = copy.native.platforms.map((s) => {
    const l = makeLabel(s, { size: 30, weight: 500, align: 'center', pill: {} });
    hud.add(l.mesh);
    return l;
  });

  // Final arc positions: centre (macOS) first, then left and right.
  const finalPos = [new THREE.Vector3(0, 0, 0), new THREE.Vector3(-5.15, 0, -1.3), new THREE.Vector3(5.15, 0, -1.3)];
  const finalRot = [0, 0.38, -0.38];
  const times = [11.0, 11.5, 12.0];
  const v = new THREE.Vector3();

  return {
    scene,
    camera,
    bloom: { strength: 0.7, radius: 0.5, threshold: 0.8 },
    update(t) {
      const orbit = easeInOutCubic(range(t, 10, 16));
      camera.position.set(Math.sin(orbit * 0.5 - 0.25) * 3, 1.2 - orbit * 0.6, 15.5 - orbit * 1.2);
      camera.lookAt(0, -0.25, -0.6);
      camera.updateMatrixWorld();
      env.set(t, camera);

      panels.forEach((p, i) => {
        let k;
        if (i === 0) {
          // Lands big on the impact, then settles back into the arc.
          const a = easeOutCubic(range(t, 10, 10.35));
          const b = easeInOutCubic(range(t, 10.4, 11.1));
          p.position.set(0, (1 - a) * 3, 6 - b * 6);
          p.rotation.set((1 - a) * -0.5, 0, 0);
          k = a;
        } else {
          const e = range(t, times[i] - 0.1, times[i] + 0.45);
          const s = easeOutBack(e);
          const side = i === 1 ? -1 : 1;
          p.position.copy(finalPos[i]);
          p.position.x += side * (1 - s) * 7;
          p.position.z += (1 - easeOutCubic(e)) * -4;
          p.rotation.set(0, finalRot[i] + side * (1 - easeOutCubic(e)) * -0.9, 0);
          k = clamp(e * 2);
        }
        p.updateMatrixWorld();
        setPanel(p, { opacity: k * fadeOutAt(t, def.end, 0.25), sheen: -1.5 + range(t, 12.4 + i * 0.25, 14 + i * 0.25) * 4 });
      });

      labels.forEach((l, i) => {
        const p = panels[i];
        v.set(0, -p.userData.size.y / 2 - 0.5, 0).applyMatrix4(p.matrixWorld).project(camera);
        l.mesh.userData.x = v.x * 960;
        l.mesh.userData.y = v.y * 540;
        pop(l, t, times[i], def.end);
      });

      show(head, t, 10.2, def.end);
      show(sub, t, 10.6, def.end);
    },
  };
}
