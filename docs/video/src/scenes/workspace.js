// 38–44 s: the system monitor, then five live tool panes fly in and dock
// in a row in front of it, on the pings.

import * as THREE from 'three';
import { stage, makeGlow } from '../env.js';
import { makePanel, setPanel } from '../panel.js';
import { makeCanvasPlane, font } from '../text.js';
import { range, easeOutCubic, easeOutBack, easeInOutCubic, noise1, clamp } from '../util.js';
import { perspective, title, show, fadeOutAt } from './common.js';

const TW = 600;
const TH = 400;

function tileBase(g, name) {
  g.clearRect(0, 0, TW, TH);
  g.fillStyle = '#0c1424';
  g.fillRect(0, 0, TW, TH);
  const grad = g.createLinearGradient(0, 0, 0, TH);
  grad.addColorStop(0, 'rgba(25,132,252,0.16)');
  grad.addColorStop(1, 'rgba(25,132,252,0)');
  g.fillStyle = grad;
  g.fillRect(0, 0, TW, TH);
  g.font = font(name.length > 9 ? 36 : 40, 700);
  g.fillStyle = '#f2f6ff';
  g.textAlign = 'left';
  g.textBaseline = 'middle';
  g.fillText(name, 32, 52);
}

const DRAW = [
  // System monitor: a live CPU line.
  (g, t) => {
    g.beginPath();
    for (let x = 0; x <= 536; x += 8) {
      const v = 0.5 + 0.35 * noise1((x / 536) * 6 + t * 2.2) + 0.1 * Math.sin(x * 0.05 + t * 4);
      const y = 350 - v * 220;
      x === 0 ? g.moveTo(32 + x, y) : g.lineTo(32 + x, y);
    }
    g.strokeStyle = '#2BB5F8';
    g.lineWidth = 4;
    g.stroke();
    g.lineTo(568, 360);
    g.lineTo(32, 360);
    g.closePath();
    const f = g.createLinearGradient(0, 130, 0, 360);
    f.addColorStop(0, 'rgba(25,132,252,0.45)');
    f.addColorStop(1, 'rgba(25,132,252,0)');
    g.fillStyle = f;
    g.fill();
  },
  // Docker: containers with state and usage.
  (g, t) => {
    ['api', 'redis', 'worker'].forEach((n, i) => {
      const y = 140 + i * 82;
      g.fillStyle = 'rgba(255,255,255,0.05)';
      g.beginPath();
      g.roundRect(32, y - 30, 536, 60, 14);
      g.fill();
      g.fillStyle = '#3ddc84';
      g.beginPath();
      g.arc(62, y, 8, 0, Math.PI * 2);
      g.fill();
      g.font = font(28, 500);
      g.fillStyle = '#dfe8f7';
      g.fillText(n, 86, y + 1);
      const v = clamp(0.3 + 0.5 * (0.5 + 0.5 * noise1(t * 2 + i * 5)));
      g.fillStyle = '#1a2638';
      g.fillRect(330, y - 7, 210, 14);
      g.fillStyle = '#1984FC';
      g.fillRect(330, y - 7, 210 * v, 14);
    });
  },
  // tmux: sessions, the active one moving.
  (g, t) => {
    const names = ['0:bash', '1:logs', '2:db'];
    const act = Math.floor((t - 38) * 1.5) % 3;
    names.forEach((n, i) => {
      const x = 32 + i * 182;
      g.fillStyle = i === act ? 'rgba(61,220,132,0.22)' : 'rgba(255,255,255,0.05)';
      g.beginPath();
      g.roundRect(x, 120, 168, 200, 16);
      g.fill();
      g.strokeStyle = i === act ? '#3ddc84' : 'rgba(255,255,255,0.12)';
      g.lineWidth = 2;
      g.stroke();
      g.font = font(28, 500);
      g.fillStyle = i === act ? '#3ddc84' : '#aebbd0';
      g.fillText(n, x + 22, 160);
      for (let k = 0; k < 4; k++) {
        g.fillStyle = 'rgba(200,220,255,0.18)';
        g.fillRect(x + 22, 200 + k * 26, 60 + ((i * 37 + k * 53) % 70), 10);
      }
    });
  },
  // Snippets: saved commands.
  (g, t) => {
    ['deploy.sh', 'backup-db', 'restart api'].forEach((n, i) => {
      const y = 140 + i * 82;
      const hl = Math.floor((t - 38) * 2) % 3 === i;
      g.fillStyle = hl ? 'rgba(25,132,252,0.25)' : 'rgba(255,255,255,0.05)';
      g.beginPath();
      g.roundRect(32, y - 30, 536, 60, 14);
      g.fill();
      g.font = font(28, 500);
      g.fillStyle = '#2BB5F8';
      g.fillText('>', 54, y + 1);
      g.fillStyle = '#dfe8f7';
      g.fillText(n, 86, y + 1);
    });
  },
  // Broadcast: one command, rings to every host.
  (g, t) => {
    const cx = 300;
    const cy = 240;
    for (let k = 0; k < 3; k++) {
      const r = (((t - 38) * 0.8 + k / 3) % 1) * 150;
      g.strokeStyle = `rgba(43,181,248,${1 - r / 150})`;
      g.lineWidth = 3;
      g.beginPath();
      g.arc(cx, cy, r, 0, Math.PI * 2);
      g.stroke();
    }
    g.fillStyle = '#2BB5F8';
    g.beginPath();
    g.arc(cx, cy, 14, 0, Math.PI * 2);
    g.fill();
    [[110, 170], [490, 170], [140, 330], [460, 330]].forEach(([x, y], i) => {
      const hit = Math.sin((t - 38) * 5 + i) > 0;
      g.fillStyle = hit ? '#3ddc84' : '#2a3a52';
      g.beginPath();
      g.arc(x, y, 12, 0, Math.PI * 2);
      g.fill();
    });
  },
];

export function create({ hud, assets, copy, def }) {
  const scene = new THREE.Scene();
  const camera = perspective(35);
  const env = stage(scene, { gridY: -3.6, dust: { count: 1000 }, bg: { tint: '#0a1833', cy: 0.45 } });
  const glow = makeGlow('#1984FC', 24, 0.3);
  glow.position.set(0, 0, -7);
  scene.add(glow);

  const mon = makePanel(assets.monitor, { width: 9, radius: 0.14, glow: 0.45 });
  scene.add(mon);

  const W = 2.15;
  const tiles = copy.workspace.points.map((name, i) => {
    const cp = makeCanvasPlane(TW, TH, (g, w, h, t) => {
      tileBase(g, name);
      DRAW[i](g, t);
    }, { dpr: 1.25 });
    const p = makePanel(cp.tex, { width: W, radius: 0.12, margin: 0.35, glow: 0.4 });
    p.userData.cp = cp;
    scene.add(p);
    return p;
  });
  const at = [40, 40.12, 41, 41.12, 42];
  const from = [[-6, 4], [0, 6], [-8, -2], [8, -2], [6, 4]];
  const gap = 0.2;
  const total = 5 * W + 4 * gap;

  const head = title(hud, copy.workspace.title, { size: 72 });

  return {
    scene,
    camera,
    bloom: { strength: 0.7, radius: 0.5, threshold: 0.8 },
    update(t) {
      const d = easeInOutCubic(range(t, 38, 44));
      camera.position.set(-1 + d * 2, 0.8 + d * 0.3, 15.8 - d * 1.2);
      camera.lookAt(0, 0.1, 0);
      env.set(t, camera);
      const fo = fadeOutAt(t, def.end, 0.25);

      const inK = easeOutCubic(range(t, 38.4, 39.3));
      mon.position.set(0, 0.55 - (1 - inK) * 4, -(1 - inK) * 6);
      mon.rotation.set(-(1 - inK) * 0.7, 0, 0);
      setPanel(mon, { opacity: inK * fo, dim: 0.35 * range(t, 39.8, 41), sheen: -1 + range(t, 38.8, 40) * 3.5 });

      tiles.forEach((p, i) => {
        const e = range(t, at[i] - 0.25, at[i] + 0.3);
        const s = easeOutBack(e);
        const x = -total / 2 + W / 2 + i * (W + gap);
        const y = -2.55;
        p.position.set(x + from[i][0] * (1 - s), y + from[i][1] * (1 - s), 1.4 + (1 - s) * 3);
        p.rotation.set((1 - s) * 0.6, (1 - s) * -0.6 * Math.sign(from[i][0] || 1), 0);
        setPanel(p, { opacity: clamp(e * 2.5) * fo, sheen: -1 + range(t, 42.4 + i * 0.12, 43.4 + i * 0.12) * 3.5, glow: 0.4 + 0.8 * Math.exp(-Math.max(0, t - at[i]) * 4) * (t >= at[i] ? 1 : 0) });
        if (e > 0) p.userData.cp.update(t);
      });

      show(head, t, 38.3, def.end);
    },
  };
}
