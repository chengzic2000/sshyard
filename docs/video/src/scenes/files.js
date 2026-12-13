// 24–30 s: the SFTP file manager, then two servers trading files directly
// along an arc of light (server-to-server copy).

import * as THREE from 'three';
import { RoundedBoxGeometry } from 'three/addons/geometries/RoundedBoxGeometry.js';
import { stage, makeGlow } from '../env.js';
import { makePanel, setPanel } from '../panel.js';
import { canvasTexture, font, makeLabel } from '../text.js';
import { range, easeOutCubic, easeInOutCubic, easeOutBack, mulberry32, clamp } from '../util.js';
import { perspective, title, chips, show, pop, fadeOutAt } from './common.js';

function makeServer(name) {
  const g = new THREE.Group();
  const body = new THREE.MeshStandardMaterial({ color: '#101826', metalness: 0.7, roughness: 0.35 });
  const leds = [];
  for (let i = 0; i < 4; i++) {
    const unit = new THREE.Mesh(new RoundedBoxGeometry(2.4, 0.52, 1.7, 3, 0.06), body);
    unit.position.y = i * 0.6;
    g.add(unit);
    const strip = new THREE.Mesh(new THREE.BoxGeometry(1.5, 0.06, 0.02), new THREE.MeshBasicMaterial({ color: new THREE.Color('#1984FC').multiplyScalar(2) }));
    strip.position.set(-0.25, i * 0.6, 0.86);
    g.add(strip);
    for (let j = 0; j < 3; j++) {
      const led = new THREE.Mesh(new THREE.CircleGeometry(0.045, 12), new THREE.MeshBasicMaterial({ color: new THREE.Color('#3ddc84') }));
      led.position.set(0.75 + j * 0.16, i * 0.6, 0.861);
      g.add(led);
      leds.push(led);
    }
  }
  const label = makeLabel(name, { size: 28, weight: 500, align: 'center', color: '#cfe3ff' });
  label.mesh.scale.setScalar(0.0105);
  label.mesh.position.set(0, -0.62, 0.9);
  label.mat.depthTest = true;
  label.mat.uniforms.tint.value.setScalar(0.7);
  g.add(label.mesh);
  g.userData.leds = leds;
  return g;
}

function fileCard(ext, color) {
  const c = document.createElement('canvas');
  c.width = 220;
  c.height = 270;
  const g = c.getContext('2d');
  g.fillStyle = 'rgba(16,28,48,0.92)';
  g.strokeStyle = color;
  g.lineWidth = 5;
  g.beginPath();
  g.moveTo(14, 14);
  g.lineTo(150, 14);
  g.lineTo(206, 70);
  g.lineTo(206, 256);
  g.lineTo(14, 256);
  g.closePath();
  g.fill();
  g.stroke();
  g.beginPath();
  g.moveTo(150, 14);
  g.lineTo(150, 70);
  g.lineTo(206, 70);
  g.stroke();
  g.fillStyle = color;
  g.font = font(40, 700);
  g.textAlign = 'center';
  g.fillText(ext, 110, 180);
  const tex = canvasTexture(c);
  const m = new THREE.Mesh(new THREE.PlaneGeometry(0.62, 0.76), new THREE.MeshBasicMaterial({ map: tex, transparent: true, depthWrite: false, side: THREE.DoubleSide }));
  return m;
}

const flowMat = () =>
  new THREE.ShaderMaterial({
    uniforms: { uTime: { value: 0 }, uOpacity: { value: 0 }, uDraw: { value: 0 } },
    vertexShader: /* glsl */ `
      varying vec2 vUv;
      void main() { vUv = uv; gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0); }`,
    fragmentShader: /* glsl */ `
      uniform float uTime, uOpacity, uDraw;
      varying vec2 vUv;
      void main() {
        if (vUv.x > uDraw) discard;
        float dash = smoothstep(0.35, 0.5, fract(vUv.x * 18.0 - uTime * 2.4));
        vec3 c = mix(vec3(0.1, 0.52, 0.99), vec3(0.6, 0.9, 1.0), dash);
        gl_FragColor = vec4(c * (0.6 + 1.4 * dash) * uOpacity, 1.0);
      }`,
    transparent: true,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
  });

export function create({ hud, assets, copy, def }) {
  const scene = new THREE.Scene();
  const camera = perspective(35);
  const env = stage(scene, { gridY: -2.6, dust: { count: 1000 }, bg: { tint: '#0a1833', cy: 0.45 } });
  scene.add(new THREE.HemisphereLight('#9cc8ff', '#05070d', 1.2));
  const key = new THREE.DirectionalLight('#ffffff', 2.2);
  key.position.set(3, 6, 8);
  scene.add(key);
  const rim = new THREE.PointLight('#1984FC', 60, 30);
  rim.position.set(0, 3, -3);
  scene.add(rim);

  const hero = makePanel(assets.sftp, { width: 10.6, radius: 0.14, glow: 0.45 });
  scene.add(hero);

  const left = makeServer('prod-web');
  const right = makeServer('backup-01');
  scene.add(left, right);

  const a = new THREE.Vector3(-4.6, 1.0, 0.6);
  const b = new THREE.Vector3(4.6, 1.0, 0.6);
  const curve = new THREE.CatmullRomCurve3([a, new THREE.Vector3(-2.6, 3.0, 0.8), new THREE.Vector3(0, 3.6, 0.9), new THREE.Vector3(2.6, 3.0, 0.8), b]);
  const arc = new THREE.Mesh(new THREE.TubeGeometry(curve, 160, 0.035, 8, false), flowMat());
  scene.add(arc);
  const ends = [makeGlow('#2BB5F8', 1.6, 0), makeGlow('#2BB5F8', 1.6, 0)];
  ends[0].position.copy(a);
  ends[1].position.copy(b);
  scene.add(...ends);

  const exts = ['.sql', '.tar.gz', '.log', '.conf', '.env', '.json'];
  const cards = exts.map((e, i) => {
    const m = fileCard(e, i % 2 ? '#7fc8ff' : '#2BB5F8');
    scene.add(m);
    return m;
  });

  // Data motes streaming along the arc.
  const N = 260;
  const rnd = mulberry32(5);
  const offs = Array.from({ length: N }, () => [rnd(), (rnd() - 0.5) * 0.25, (rnd() - 0.5) * 0.25, 0.6 + rnd() * 0.8]);
  const pos = new Float32Array(N * 3);
  const motesGeo = new THREE.BufferGeometry();
  motesGeo.setAttribute('position', new THREE.BufferAttribute(pos, 3));
  const motes = new THREE.Points(motesGeo, new THREE.PointsMaterial({ color: new THREE.Color('#8fd0ff').multiplyScalar(1.6), size: 0.07, transparent: true, blending: THREE.AdditiveBlending, depthWrite: false }));
  motes.frustumCulled = false;
  scene.add(motes);
  const tmp = new THREE.Vector3();

  const head = title(hud, copy.files.title);
  const pts = chips(hud, copy.files.points);

  return {
    scene,
    camera,
    bloom: { strength: 0.8, radius: 0.5, threshold: 0.75 },
    update(t) {
      const d = easeInOutCubic(range(t, 24, 30));
      camera.position.set(1.2 - d * 2.4, 1.4 + d * 0.5, 15 - d * 1.5);
      camera.lookAt(0, 0.9, 0);
      env.set(t, camera, { scroll: t * 0.8 });

      // The file manager slides in, then steps back behind the servers.
      const inK = easeOutCubic(range(t, 24, 24.7));
      const back = easeInOutCubic(range(t, 25, 25.9));
      hero.position.set((1 - inK) * 12 + back * 0, 0.7 + back * 1.6, -back * 9);
      hero.rotation.set(0, -0.25 * (1 - inK) - 0.15 * back, 0);
      setPanel(hero, { opacity: inK * (1 - back * 0.55) * fadeOutAt(t, def.end, 0.25), dim: back * 0.5, sheen: -1 + range(t, 24.3, 25.4) * 3.5 });

      const rise = easeOutBack(range(t, 25, 25.8));
      left.position.set(-4.6, -1.9 + rise * 1.0 - (1 - rise) * 2 - 0.3, 0);
      right.position.set(4.6, -1.9 + rise * 1.0 - (1 - rise) * 2 - 0.3, 0);
      left.rotation.y = 0.35;
      right.rotation.y = -0.35;
      const sv = rise > 0.01 && t < def.end - 0.02;
      left.visible = right.visible = sv;
      for (const [k, s] of [left, right].entries()) {
        s.userData.leds.forEach((led, i) => {
          const on = Math.sin(t * (9 + i * 1.7) + i * 2 + k) > (t > 26 && t < 28.3 ? -0.2 : 0.6);
          led.material.color.set(on ? '#3ddc84' : '#11331f');
        });
      }

      // The arc draws itself, then carries files and data.
      const draw = easeOutCubic(range(t, 25.6, 26.1));
      const u = arc.material.uniforms;
      u.uTime.value = t;
      u.uDraw.value = draw;
      u.uOpacity.value = draw * fadeOutAt(t, def.end, 0.3);
      ends.forEach((e, i) => (e.material.opacity = draw * (0.6 + 0.4 * Math.sin(t * 8 + i)) * fadeOutAt(t, def.end, 0.3)));

      cards.forEach((c, i) => {
        const s0 = 26 + i * 0.33;
        const k = range(t, s0, s0 + 1.1);
        const e = easeInOutCubic(k);
        c.visible = k > 0 && k < 1;
        curve.getPointAt(clamp(e, 0, 1), c.position);
        c.position.z += 0.2;
        c.quaternion.copy(camera.quaternion);
        const sc = Math.sin(Math.PI * k);
        c.scale.setScalar(0.6 + 0.6 * sc);
        c.material.opacity = Math.min(1, sc * 3);
      });

      const flow = clamp(range(t, 25.9, 26.3) - range(t, 28.6, 29.4));
      for (let i = 0; i < N; i++) {
        const [o, dx, dy, sp] = offs[i];
        const k = (((o + (t - 25) * 0.35 * sp) % 1) + 1) % 1;
        curve.getPointAt(k, tmp);
        pos[i * 3] = tmp.x + dx;
        pos[i * 3 + 1] = tmp.y + dy;
        pos[i * 3 + 2] = tmp.z + dx * 0.5;
      }
      motesGeo.attributes.position.needsUpdate = true;
      motes.material.opacity = flow;
      motes.visible = flow > 0;

      show(head, t, 24.3, def.end);
      pop(pts[0], t, 25.5, def.end);
      pop(pts[1], t, 27, def.end);
    },
  };
}
