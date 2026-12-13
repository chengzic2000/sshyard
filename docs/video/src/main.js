// Film controller: builds every scene once, then renders any time t on demand.
// window.SSHYARD_VIDEO = { ready, seek(t) } is the contract the renderer uses.

import * as THREE from 'three';
import { VIDEO, SCENES, CUES, TEXT } from './timeline.js';
import { loadFonts } from './text.js';
import { createPost } from './post.js';
import { pulse, range, noise1, clamp } from './util.js';

import * as intro from './scenes/intro.js';
import * as logo from './scenes/logo.js';
import * as native from './scenes/native.js';
import * as terminal from './scenes/terminal.js';
import * as files from './scenes/files.js';
import * as ai from './scenes/ai.js';
import * as workspace from './scenes/workspace.js';
import * as security from './scenes/security.js';
import * as network from './scenes/network.js';
import * as finale from './scenes/finale.js';

const MODULES = { intro, logo, native, terminal, files, ai, workspace, security, network, finale };

const params = new URLSearchParams(location.search);
const lang = TEXT[params.get('lang')] ? params.get('lang') : 'en';
document.documentElement.lang = lang === 'zh' ? 'zh-Hans' : 'en';

const renderer = new THREE.WebGLRenderer({ antialias: true, preserveDrawingBuffer: true, powerPreference: 'high-performance' });
renderer.setPixelRatio(1);
renderer.setSize(VIDEO.width, VIDEO.height);
renderer.toneMapping = THREE.NoToneMapping;
renderer.outputColorSpace = THREE.SRGBColorSpace;
document.body.appendChild(renderer.domElement);

const hudScene = new THREE.Scene();
const hudCamera = new THREE.OrthographicCamera(-VIDEO.width / 2, VIDEO.width / 2, VIDEO.height / 2, -VIDEO.height / 2, -1000, 1000);
const post = createPost(renderer, hudScene, hudCamera);

// Screenshots in the film's language, from docs/screenshots/<lang>/.
const ASSETS = {
  term: `/assets/screenshots/${lang}/terminal-ai-assistant.webp`,
  sftp: `/assets/screenshots/${lang}/split-workspace.webp`,
  monitor: `/assets/screenshots/${lang}/system-monitor.webp`,
  aiSettings: `/assets/screenshots/${lang}/acp-agents.webp`,
  icon: '/assets/icon.png',
};

async function loadAssets() {
  const loader = new THREE.TextureLoader();
  const maxAniso = renderer.capabilities.getMaxAnisotropy();
  const out = {};
  await Promise.all(
    Object.entries(ASSETS).map(async ([k, url]) => {
      const tex = await loader.loadAsync(url);
      tex.colorSpace = THREE.SRGBColorSpace;
      tex.anisotropy = maxAniso;
      tex.minFilter = THREE.LinearMipmapLinearFilter;
      out[k] = tex;
    }),
  );
  return out;
}

const IMPACTS = CUES.filter((c) => c.type === 'impact').map((c) => c.t);
const SWIPES = CUES.filter((c) => c.type === 'swipe').map((c) => c.t);
const GLITCHES = CUES.filter((c) => c.type === 'glitch').map((c) => c.t);
const RISERS = CUES.filter((c) => c.type === 'riser');

// Global lens state driven by the sound-effect cues, so picture and sound hit together.
function lensAt(t) {
  let flash = 0;
  let aberr = 0.0025;
  let zoom = 0;
  let glitch = 0;
  let shake = 0;
  for (const c of IMPACTS) {
    flash += pulse(t, c, 7) * 0.8;
    aberr += pulse(t, c, 5) * 0.03;
    zoom += pulse(t, c, 6) * 0.12;
    shake += pulse(t, c, 3.5);
  }
  for (const c of SWIPES) {
    flash += pulse(t, c, 14) * 0.18;
    aberr += pulse(t, c, 7) * 0.02;
    zoom += pulse(t, c, 8) * 0.09;
  }
  for (const r of RISERS) {
    const k = range(t, r.t, r.t + r.len);
    if (k > 0 && k < 1) {
      aberr += k * k * 0.012;
      zoom += k * k * k * 0.06;
    }
  }
  for (const g of GLITCHES) {
    if (t >= g && t < g + 0.4) {
      const k = 1 - (t - g) / 0.4;
      glitch = Math.max(glitch, k * (0.6 + 0.4 * Math.abs(noise1(t * 40))));
    }
  }
  flash += pulse(t, 2.4, 12) * 0.15; // the Return key
  const fade = range(t, 62, 63.9);
  return { flash: clamp(flash, 0, 1), aberr, zoom, glitch, shake, fade };
}

let built = [];
let current = null;

function sceneAt(t) {
  for (const s of built) if (t >= s.start && t < s.end) return s;
  return built[built.length - 1];
}

function renderAt(t) {
  t = clamp(t, 0, VIDEO.duration - 1e-6);
  const s = sceneAt(t);
  if (current !== s) {
    for (const b of built) b.hud.visible = b === s;
    current = s;
  }
  const lens = lensAt(t);
  s.update(t, lens);
  // Camera shake from impacts, applied after the scene placed its camera.
  if (lens.shake > 0.001) {
    const a = lens.shake * 0.12;
    s.camera.position.x += noise1(t * 31 + 1) * a;
    s.camera.position.y += noise1(t * 29 + 7) * a;
    s.camera.updateMatrixWorld();
  }
  post.render.scene = s.scene;
  post.render.camera = s.camera;
  const b = s.bloom ?? {};
  post.bloom.strength = b.strength ?? 0.9;
  post.bloom.radius = b.radius ?? 0.55;
  post.bloom.threshold = b.threshold ?? 0.7;
  const u = post.lens;
  u.uTime.value = t;
  u.uFlash.value = lens.flash;
  u.uAberr.value = lens.aberr;
  u.uZoom.value = lens.zoom;
  u.uGlitch.value = lens.glitch;
  u.uFade.value = lens.fade;
  post.composer.render();
}

async function init() {
  await loadFonts();
  const assets = await loadAssets();
  const copy = TEXT[lang];
  for (const def of SCENES) {
    const hud = new THREE.Group();
    hudScene.add(hud);
    const s = MODULES[def.id].create({ assets, copy, lang, hud, def, renderer });
    built.push({ ...def, hud, ...s });
  }
  // Compile every scene's shaders and upload textures before the first frame.
  for (const s of built) {
    s.update(s.start + 0.01, lensAt(s.start));
    renderer.compile(s.scene, s.camera);
  }
  for (const s of built) renderAt(s.start + (s.end - s.start) / 2);
  renderAt(0);
}

const ready = init();

window.SSHYARD_VIDEO = {
  lang,
  ready,
  async seek(t) {
    await ready;
    renderAt(t);
  },
};

ready.then(() => {
  if (params.has('t')) renderAt(parseFloat(params.get('t')));
  if (params.has('play')) {
    const t0 = performance.now() - (parseFloat(params.get('t') ?? '0') || 0) * 1000;
    const loop = () => {
      renderAt(((performance.now() - t0) / 1000) % VIDEO.duration);
      requestAnimationFrame(loop);
    };
    loop();
  }
}).catch((e) => {
  console.error(e);
  document.body.dataset.error = String(e?.message ?? e);
});
