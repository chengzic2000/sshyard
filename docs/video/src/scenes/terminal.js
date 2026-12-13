// 16–24 s: the real terminal flies in, then on the glitch it splits into a
// tabbed 2 × 2 workspace of live panes: a shell, htop, vim and tmux.

import * as THREE from 'three';
import { stage, makeGlow } from '../env.js';
import { makePanel, setPanel } from '../panel.js';
import { makeCanvasPlane, font, drawGrid } from '../text.js';
import { range, easeOutCubic, easeOutBack, easeInOutCubic, noise1, clamp } from '../util.js';
import { perspective, title, chips, show, pop, fadeOutAt } from './common.js';

const PW = 960;
const PH = 600;
const FS = 21;
const CELL = 11.6;
const LH = 30;
const BG = '#0b1018';

function header(g, name, accent) {
  g.fillStyle = '#121a26';
  g.fillRect(0, 0, PW, 44);
  g.fillStyle = accent;
  g.beginPath();
  g.arc(24, 22, 6, 0, Math.PI * 2);
  g.fill();
  g.font = font(19, 500);
  g.fillStyle = '#c9d6ea';
  g.textAlign = 'left';
  g.textBaseline = 'middle';
  g.fillText(name, 40, 23);
}

const SHELL = [
  ['deploy@prod-web:~$ ', 'git pull --rebase'],
  ['', 'Updating 3f2a9c1..8d4e7b0'],
  ['', 'Fast-forward'],
  ['', ' api/server.go | 42 +++++++++++------'],
  ['', ' 2 files changed, 31 insertions(+), 11 deletions(-)'],
  ['deploy@prod-web:~$ ', 'systemctl restart api'],
  ['deploy@prod-web:~$ ', 'journalctl -u api -f'],
  ['', 'Dec 08 10:24:01 api[2231]: listening on :8080'],
  ['', 'Dec 08 10:24:02 api[2231]: health check ok'],
  ['', 'Dec 08 10:24:05 api[2231]: GET /v1/hosts 200 3ms'],
  ['', 'Dec 08 10:24:06 api[2231]: GET /v1/status 200 1ms'],
  ['', 'Dec 08 10:24:09 api[2231]: POST /v1/sync 201 12ms'],
  ['', 'Dec 08 10:24:12 api[2231]: GET /v1/hosts 200 2ms'],
  ['', 'Dec 08 10:24:15 api[2231]: health check ok'],
];

function drawShell(g, t) {
  g.fillStyle = BG;
  g.fillRect(0, 0, PW, PH);
  header(g, 'prod-web', '#3ddc84');
  g.font = font(FS, 400);
  g.textAlign = 'center';
  g.textBaseline = 'middle';
  const shown = Math.min(SHELL.length, Math.floor(6 + (t - 18) * 3.2));
  const first = Math.max(0, shown - 17);
  for (let i = first; i < shown; i++) {
    const [p, s] = SHELL[i];
    const y = 66 + (i - first) * LH;
    drawGrid(g, p, 18, y, CELL, '#3ddc84');
    drawGrid(g, s, 18 + p.length * CELL, y, CELL, (j, ch) => {
      if (s.includes('|') && ch === '+') return '#3ddc84';
      if (s.includes('|') && ch === '-') return '#ff6b6b';
      if (s.includes('200') || s.includes('201') || s.includes('ok')) return j < 15 ? '#7f8ca3' : '#d6e2f5';
      return '#d6e2f5';
    });
  }
  if (Math.floor(t * 2.4) % 2 === 0) {
    g.fillStyle = '#2BB5F8';
    g.fillRect(18, 66 + (shown - first) * LH - 12, CELL, 24);
  }
}

function drawTop(g, t) {
  g.fillStyle = BG;
  g.fillRect(0, 0, PW, PH);
  header(g, 'db-01 · htop', '#ffb547');
  g.font = font(FS - 1, 500);
  g.textBaseline = 'middle';
  for (let i = 0; i < 8; i++) {
    const y = 74 + i * 27;
    const v = clamp(0.35 + 0.5 * noise1(t * 1.7 + i * 3.1) * 0.9 + 0.25 * Math.sin(t * 2 + i));
    g.textAlign = 'right';
    g.fillStyle = '#7fb8ff';
    g.fillText(String(i + 1), 40, y);
    const x0 = 52;
    const w = 380;
    g.fillStyle = '#1a2433';
    g.fillRect(x0, y - 8, w, 16);
    // A true-colour ramp from green through amber to red.
    const grad = g.createLinearGradient(x0, 0, x0 + w, 0);
    grad.addColorStop(0, '#2fd67a');
    grad.addColorStop(0.55, '#ffcf3a');
    grad.addColorStop(1, '#ff4d5e');
    g.fillStyle = grad;
    g.fillRect(x0, y - 8, w * v, 16);
    g.textAlign = 'left';
    g.fillStyle = '#9fb0c8';
    g.fillText(`${(v * 100).toFixed(1)}%`, x0 + w + 12, y);
  }
  const mem = 0.62 + 0.04 * Math.sin(t * 1.3);
  g.fillStyle = '#9fb0c8';
  g.textAlign = 'left';
  g.fillText('Mem', 540, 74);
  g.fillStyle = '#1a2433';
  g.fillRect(600, 66, 330, 16);
  g.fillStyle = '#1984FC';
  g.fillRect(600, 66, 330 * mem, 16);
  g.fillStyle = '#9fb0c8';
  g.fillText('Swp', 540, 101);
  g.fillStyle = '#1a2433';
  g.fillRect(600, 93, 330, 16);
  g.fillStyle = '#b48cff';
  g.fillRect(600, 93, 330 * 0.08, 16);
  g.fillStyle = '#9fb0c8';
  g.fillText(`Load ${(1.2 + 0.3 * Math.sin(t)).toFixed(2)} 0.98 0.87`, 540, 136);
  g.fillText('Tasks 182, 6 running', 540, 163);
  g.fillStyle = '#1984FC';
  g.fillRect(0, 300, PW, 30);
  g.font = font(FS - 2, 700);
  g.fillStyle = '#04101f';
  drawGrid(g, '  PID USER      CPU%  MEM%  COMMAND', 10, 315, CELL, '#04101f');
  g.font = font(FS - 2, 400);
  const procs = [
    ['2231', 'deploy', 'api'],
    ['1874', 'mysql', 'mysqld'],
    ['911', 'root', 'dockerd'],
    ['3310', 'redis', 'redis-server'],
    ['412', 'root', 'sshd'],
    ['77', 'root', 'systemd-journald'],
    ['2290', 'deploy', 'node worker.js'],
  ];
  procs.forEach(([pid, user, cmd], i) => {
    const cpu = clamp(0.5 + noise1(t * 2 + i * 7) * 0.5) * (i === 0 ? 38 : 14 / (i + 1));
    const row = `${pid.padStart(5)} ${user.padEnd(9)} ${cpu.toFixed(1).padStart(5)} ${(4 + i * 1.7).toFixed(1).padStart(5)}  ${cmd}`;
    drawGrid(g, row, 10, 350 + i * 33, CELL, (j) => (j < 6 ? '#7fb8ff' : j > 28 ? '#eef3ff' : '#c4d0e3'));
  });
}

const CODE = [
  ['package', ' main'],
  ['', ''],
  ['import', ' "net/http"'],
  ['', ''],
  ['func', ' main() {'],
  ['', '    mux := http.NewServeMux()'],
  ['', '    mux.HandleFunc("/v1/hosts", listHosts)'],
  ['', '    mux.HandleFunc("/v1/status", status)'],
  ['', '    log.Println("listening on :8080")'],
  ['return', ' http.ListenAndServe(":8080", mux)'],
  ['', '}'],
];

function drawVim(g, t) {
  g.fillStyle = '#0d1320';
  g.fillRect(0, 0, PW, PH);
  header(g, 'edge-sg · vim', '#2BB5F8');
  g.font = font(FS, 400);
  g.textBaseline = 'middle';
  CODE.forEach(([kw, rest], i) => {
    const y = 70 + i * LH;
    g.textAlign = 'right';
    g.fillStyle = '#4b5a73';
    g.fillText(String(i + 1), 46, y);
    g.textAlign = 'center';
    const x = 64 + (kw === 'return' ? 4 * CELL : 0);
    drawGrid(g, kw, x, y, CELL, '#ff7ab6');
    drawGrid(g, rest, x + kw.length * CELL, y, CELL, (j, ch) => {
      const s = rest;
      const q1 = s.indexOf('"');
      const q2 = s.lastIndexOf('"');
      if (q1 >= 0 && j >= q1 && j <= q2) return '#9be37f';
      if (/[A-Z]/.test(ch) && s[j - 1] === '.') return '#7fc8ff';
      return '#dbe5f5';
    });
  });
  const row = 6 + (Math.floor((t - 16) * 1.5) % 4);
  g.fillStyle = 'rgba(25,132,252,0.18)';
  g.fillRect(0, 70 + row * LH - 14, PW, 28);
  g.fillStyle = '#2a3550';
  g.fillRect(0, PH - 40, PW, 40);
  g.fillStyle = '#1984FC';
  g.fillRect(0, PH - 40, 120, 40);
  g.font = font(18, 700);
  g.fillStyle = '#ffffff';
  g.textAlign = 'center';
  g.fillText('NORMAL', 60, PH - 19);
  g.font = font(18, 400);
  g.textAlign = 'left';
  g.fillStyle = '#c9d6ea';
  g.fillText(`main.go   utf-8   ${row + 1}:5`, 140, PH - 19);
}

function drawTmux(g, t) {
  g.fillStyle = BG;
  g.fillRect(0, 0, PW, PH);
  header(g, 'edge-sg · tmux', '#b48cff');
  // 24-bit colour test strip.
  for (let x = 0; x < PW - 36; x += 4) {
    const h = (x / (PW - 36)) * 360 + t * 40;
    g.fillStyle = `hsl(${h % 360}, 85%, 58%)`;
    g.fillRect(18 + x, 62, 4, 26);
  }
  g.font = font(FS, 400);
  g.textBaseline = 'middle';
  g.textAlign = 'center';
  const lines = [
    '$ docker compose ps',
    'NAME      STATUS         PORTS',
    'api       Up 3 hours     0.0.0.0:8080->8080',
    'redis     Up 3 hours     6379/tcp',
    'worker    Up 12 minutes',
    '$ tail -f /var/log/nginx/access.log',
  ];
  lines.forEach((s, i) => drawGrid(g, s, 18, 118 + i * LH, CELL, i === 0 || i === 5 ? '#3ddc84' : i === 1 ? '#7fb8ff' : '#d6e2f5'));
  const n = Math.floor((t - 16) * 4);
  for (let i = 0; i < 6; i++) {
    const k = n + i;
    const code = [200, 200, 304, 200, 201, 200, 404][k % 7];
    const s = `10.0.${k % 9}.${(k * 37) % 250} "GET /v1/${['hosts', 'status', 'sync', 'files'][k % 4]}" ${code}`;
    drawGrid(g, s, 18, 300 + i * LH, CELL, (j) => (j > s.length - 4 ? (code >= 400 ? '#ff6b6b' : '#3ddc84') : '#aebbd0'));
  }
  g.fillStyle = '#3ddc84';
  g.fillRect(0, PH - 38, PW, 38);
  g.font = font(18, 500);
  g.textAlign = 'left';
  g.fillStyle = '#05210f';
  g.fillText('[edge] 0:bash  1:logs*  2:docker', 14, PH - 18);
  g.textAlign = 'right';
  g.fillText(`10:24:${String(10 + Math.floor(t - 16)).padStart(2, '0')}`, PW - 14, PH - 18);
}

function drawTabs(g, w, h) {
  g.clearRect(0, 0, w, h);
  g.fillStyle = 'rgba(14,20,32,0.92)';
  g.beginPath();
  g.roundRect(0, 0, w, h, 18);
  g.fill();
  const tabs = ['prod-web', 'db-01', 'edge-sg'];
  g.font = font(24, 500);
  g.textBaseline = 'middle';
  let x = 18;
  tabs.forEach((s, i) => {
    const tw = g.measureText(s).width + 64;
    g.fillStyle = i === 0 ? 'rgba(25,132,252,0.22)' : 'rgba(255,255,255,0.05)';
    g.beginPath();
    g.roundRect(x, 12, tw, h - 24, 12);
    g.fill();
    g.fillStyle = i === 0 ? '#3ddc84' : '#7f8ca3';
    g.beginPath();
    g.arc(x + 22, h / 2, 5, 0, Math.PI * 2);
    g.fill();
    g.fillStyle = i === 0 ? '#ffffff' : '#aebbd0';
    g.fillText(s, x + 38, h / 2 + 1);
    x += tw + 12;
  });
  g.fillStyle = '#7f8ca3';
  g.fillText('+', x + 10, h / 2);
}

export function create({ hud, assets, copy, def }) {
  const scene = new THREE.Scene();
  const camera = perspective(35);
  const env = stage(scene, { gridY: -4.2, dust: { count: 1000 }, bg: { tint: '#0a1730', cy: 0.5 } });
  const glow = makeGlow('#1984FC', 26, 0.3);
  glow.position.set(0, 0, -8);
  scene.add(glow);

  const hero = makePanel(assets.term, { width: 11.2, radius: 0.14, glow: 0.5 });
  scene.add(hero);

  const W = 4.7;
  const drawers = [drawShell, drawTop, drawVim, drawTmux];
  const panes = drawers.map((d) => {
    const cp = makeCanvasPlane(PW, PH, (g, w, h, t) => d(g, t), { dpr: 1.5 });
    const p = makePanel(cp.tex, { width: W, radius: 0.1, margin: 0.4, glow: 0.3 });
    p.userData.cp = cp;
    scene.add(p);
    return p;
  });
  const tabsCp = makeCanvasPlane(1500, 72, drawTabs, { dpr: 1.5 });
  const tabs = makePanel(tabsCp.tex, { width: 2 * W + 0.24, radius: 0.001, margin: 0.2, glow: 0.15, rim: '#000000' });
  scene.add(tabs);
  tabsCp.update();

  const PHW = (W * PH) / PW;
  const gx = W / 2 + 0.12;
  const gy = PHW / 2 + 0.12;
  const slots = [[-gx, gy], [gx, gy], [-gx, -gy], [gx, -gy]];

  const head = title(hud, copy.terminal.title);
  const pts = chips(hud, copy.terminal.points);
  const pingAt = [19, 20, 21];

  return {
    scene,
    camera,
    bloom: { strength: 0.65, radius: 0.5, threshold: 0.82 },
    update(t) {
      const drift = easeInOutCubic(range(t, 16, 24));
      camera.position.set(-1.6 + drift * 3.2, 0.5 + drift * 0.6, 17.5 - drift * 1.4);
      camera.lookAt(0, -0.35, 0);
      env.set(t, camera);

      // The real terminal flies in, then gives way on the glitch.
      const a = easeOutCubic(range(t, 16.05, 16.95));
      hero.position.set(0, -0.35, -24 * (1 - a));
      hero.rotation.set(-0.35 * (1 - a), 0.9 * (1 - a), 0.12 * (1 - a));
      setPanel(hero, { opacity: Math.min(1, a * 2) * (t < 18 ? 1 : 0), sheen: -1 + range(t, 16.6, 17.8) * 3.5 });

      const split = t >= 18;
      panes.forEach((p, i) => {
        const e = range(t, 18 + i * 0.06, 18.75 + i * 0.06);
        const s = easeOutBack(e);
        const [x, y] = slots[i];
        p.position.set(x * s, -0.6 + y * s, -1.5 * (1 - s) + i * 0.02);
        p.rotation.set(0, (1 - easeOutCubic(e)) * (x > 0 ? -0.6 : 0.6), 0);
        const vis = split ? clamp(e * 3) : 0;
        setPanel(p, { opacity: vis * fadeOutAt(t, def.end, 0.25), sheen: -1.2 + range(t, 19.5 + i * 0.3, 21 + i * 0.3) * 3.8 });
        if (split) p.userData.cp.update(t);
      });
      const te = easeOutCubic(range(t, 18.5, 19.1));
      tabs.position.set(0, -0.6 + PHW + 0.45 + (1 - te) * 0.6, 0.05);
      setPanel(tabs, { opacity: te * fadeOutAt(t, def.end, 0.25) });

      show(head, t, 16.3, def.end);
      pts.forEach((l, i) => pop(l, t, pingAt[i], def.end));
    },
  };
}
