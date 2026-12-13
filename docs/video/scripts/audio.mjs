// Synthesizes the film's music and every sound effect from scratch (no
// samples), following src/timeline.js, and masters it to out/audio.wav.
//
//   node scripts/audio.mjs [--out out/audio.wav]

import fs from 'node:fs';
import path from 'node:path';
import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { VIDEO, CUES, BEAT, BAR } from '../src/timeline.js';
import { mulberry32 } from '../src/util.js';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const SR = VIDEO.sampleRate;
const LEN = Math.round(VIDEO.duration * SR);
const TAU = Math.PI * 2;
const rnd = mulberry32(2026);
const noise = () => rnd() * 2 - 1;
const hz = (m) => 440 * Math.pow(2, (m - 69) / 12);
const clamp = (x, a, b) => Math.min(b, Math.max(a, x));
const range = (t, a, b) => clamp((t - a) / (b - a), 0, 1);

// ---------------------------------------------------------------- buses

function bus() {
  return [new Float32Array(LEN), new Float32Array(LEN)];
}
const drums = bus();
const bassBus = bus();
const duck = bus(); // pad + arp + bell, side-chained to the kick
const sfx = bus();
const verbSend = bus();
const delaySend = bus();

function put(b, i, x, pan = 0) {
  if (i < 0 || i >= LEN) return;
  const a = ((pan + 1) * Math.PI) / 4;
  b[0][i] += x * Math.cos(a);
  b[1][i] += x * Math.sin(a);
}

// ---------------------------------------------------------------- DSP bits

class Biquad {
  constructor() {
    this.x1 = this.x2 = this.y1 = this.y2 = 0;
    this.b0 = 1;
    this.b1 = this.b2 = this.a1 = this.a2 = 0;
  }
  set(type, f, q = 0.707) {
    const w = (TAU * clamp(f, 10, SR * 0.45)) / SR;
    const c = Math.cos(w);
    const al = Math.sin(w) / (2 * q);
    let b0, b1, b2;
    if (type === 'lp') [b0, b1, b2] = [(1 - c) / 2, 1 - c, (1 - c) / 2];
    else if (type === 'hp') [b0, b1, b2] = [(1 + c) / 2, -(1 + c), (1 + c) / 2];
    else [b0, b1, b2] = [al, 0, -al]; // band-pass, 0 dB peak
    const a0 = 1 + al;
    this.b0 = b0 / a0;
    this.b1 = b1 / a0;
    this.b2 = b2 / a0;
    this.a1 = (-2 * c) / a0;
    this.a2 = (1 - al) / a0;
    return this;
  }
  run(x) {
    const y = this.b0 * x + this.b1 * this.x1 + this.b2 * this.x2 - this.a1 * this.y1 - this.a2 * this.y2;
    this.x2 = this.x1;
    this.x1 = x;
    this.y2 = this.y1;
    this.y1 = y;
    return y;
  }
}

// Band-limited saw (polyBLEP).
function blep(t, dt) {
  if (t < dt) {
    t /= dt;
    return t + t - t * t - 1;
  }
  if (t > 1 - dt) {
    t = (t - 1) / dt;
    return t * t + t + t + 1;
  }
  return 0;
}
function sawOsc(f) {
  let ph = rnd();
  return () => {
    const dt = f / SR;
    ph += dt;
    if (ph >= 1) ph -= 1;
    return 2 * ph - 1 - blep(ph, dt);
  };
}

// Short linear attack/release so no note starts or ends with a click.
function edge(n, total, a = 0.004, r = 0.01) {
  const ta = n / SR;
  const tr = (total - n) / SR;
  return Math.min(1, ta / a, Math.max(0, tr) / r);
}

// ---------------------------------------------------------------- music

const CHORDS = {
  Am: { pad: [57, 60, 64], bass: 33 },
  F: { pad: [57, 60, 65], bass: 29 },
  C: { pad: [55, 60, 64], bass: 36 },
  G: { pad: [55, 59, 62], bass: 31 },
};
const PROG = ['Am', 'F', 'C', 'G'];
const chordAt = (t) => CHORDS[PROG[Math.floor(t / BAR) % 4]];

const drumsOn = (t) => (t >= 10 && t < 50) || (t >= 54 && t < 60);

function kick(t0, vel = 1) {
  const n0 = Math.round(t0 * SR);
  const N = Math.round(0.5 * SR);
  let ph = 0;
  const hp = new Biquad().set('hp', 2000);
  for (let n = 0; n < N; n++) {
    const t = n / SR;
    const f = 44 + 120 * Math.exp(-t * 30);
    ph += (TAU * f) / SR;
    const body = Math.sin(ph) * Math.exp(-t * 6.5);
    const click = hp.run(noise()) * Math.exp(-t * 260) * 0.35;
    const x = (Math.tanh(body * 1.6) * 0.9 + click) * vel * edge(n, N, 0.0005, 0.02);
    put(drums, n0 + n, x * 0.62);
  }
}

function clap(t0, vel = 1) {
  const n0 = Math.round(t0 * SR);
  const N = Math.round(0.4 * SR);
  const bp = new Biquad().set('bp', 1350, 1.1);
  const hp = new Biquad().set('hp', 600);
  for (let n = 0; n < N; n++) {
    const t = n / SR;
    let env = Math.exp(-Math.max(0, t - 0.022) * 16) * (t >= 0.022 ? 1 : 0);
    for (const o of [0, 0.011, 0.02]) if (t >= o) env += Math.exp(-(t - o) * 190) * 0.9;
    const x = hp.run(bp.run(noise())) * env * vel * 1.6 * edge(n, N);
    put(drums, n0 + n, x * 0.75, -0.08);
    put(drums, n0 + n + 90, x * 0.4, 0.25);
    put(verbSend, n0 + n, x * 0.25);
  }
}

function hat(t0, vel, open, pan) {
  const n0 = Math.round(t0 * SR);
  const dec = open ? 5.5 : 42;
  const N = Math.round((open ? 0.35 : 0.08) * SR);
  const hp = new Biquad().set('hp', 7600, 0.8);
  const bp = new Biquad().set('bp', 10500, 0.9);
  for (let n = 0; n < N; n++) {
    const t = n / SR;
    const x = (hp.run(noise()) * 0.6 + bp.run(noise()) * 0.5) * Math.exp(-t * dec) * vel * edge(n, N, 0.0007, 0.01);
    put(drums, n0 + n, x * 0.55, pan);
  }
}

function snareRoll(a, b) {
  // Accelerating claps from 8ths to 32nds with a rising level.
  let t = a;
  while (t < b - 0.02) {
    const k = (t - a) / (b - a);
    clap(t, 0.25 + 0.75 * k * k);
    t += BEAT / (k < 0.5 ? 2 : k < 0.8 ? 4 : 8);
  }
}

function bassNote(t0, dur, midi, vel = 1) {
  const n0 = Math.round(t0 * SR);
  const N = Math.round(dur * SR);
  const f = hz(midi);
  const saw = sawOsc(f * 2);
  const lp = new Biquad();
  let ph = 0;
  for (let n = 0; n < N; n++) {
    const t = n / SR;
    if (n % 32 === 0) lp.set('lp', 160 + 1100 * Math.exp(-t * 14), 1.2);
    ph += (TAU * f) / SR;
    const x = (Math.sin(ph) * 0.6 + lp.run(saw()) * 0.55) * vel * edge(n, N, 0.003, 0.025);
    put(bassBus, n0 + n, x * 0.4);
  }
}

function padChord(t0, dur, midis, cutoff, vel) {
  const n0 = Math.round(t0 * SR);
  const N = Math.round((dur + 0.6) * SR);
  const voices = [];
  for (const m of midis) {
    for (const [cents, pan] of [[-13, -0.7], [-5, -0.25], [5, 0.25], [13, 0.7]]) {
      voices.push({ osc: sawOsc(hz(m) * Math.pow(2, cents / 1200)), pan });
    }
  }
  const lpL = new Biquad();
  const lpR = new Biquad();
  const g = vel / voices.length;
  for (let n = 0; n < N; n++) {
    const t = n / SR;
    if (n % 64 === 0) {
      const c = cutoff(t0 + t);
      lpL.set('lp', c, 0.8);
      lpR.set('lp', c * 1.04, 0.8);
    }
    const env = Math.min(1, t / 0.18) * (t > dur ? Math.exp(-(t - dur) * 7) : 1) * edge(n, N, 0.001, 0.05);
    let l = 0;
    let r = 0;
    for (const v of voices) {
      const s = v.osc();
      l += s * (1 - v.pan) * 0.5;
      r += s * (1 + v.pan) * 0.5;
    }
    const i = n0 + n;
    if (i >= LEN) break;
    const yl = lpL.run(l * g) * env;
    const yr = lpR.run(r * g) * env;
    duck[0][i] += yl;
    duck[1][i] += yr;
    verbSend[0][i] += yl * 0.25;
    verbSend[1][i] += yr * 0.25;
  }
}

function pluck(t0, midi, vel, cutoff, pan) {
  const n0 = Math.round(t0 * SR);
  const N = Math.round(0.32 * SR);
  const f = hz(midi);
  const a = sawOsc(f);
  const b = sawOsc(f * 1.004);
  const lp = new Biquad();
  for (let n = 0; n < N; n++) {
    const t = n / SR;
    if (n % 32 === 0) lp.set('lp', 250 + cutoff * Math.exp(-t * 16), 1.6);
    const x = lp.run((a() + b()) * 0.5) * Math.exp(-t * 9) * vel * edge(n, N, 0.002, 0.03);
    put(duck, n0 + n, x * 0.75, pan);
    put(delaySend, n0 + n, x * 0.4, pan);
  }
}

function bell(t0, midi, vel, dur = 1.6) {
  const n0 = Math.round(t0 * SR);
  const N = Math.round(dur * SR);
  const f = hz(midi);
  let pc = 0;
  let pm = 0;
  for (let n = 0; n < N; n++) {
    const t = n / SR;
    pm += (TAU * f * 3.5) / SR;
    pc += (TAU * f) / SR + Math.sin(pm) * 2.2 * Math.exp(-t * 6) * ((TAU * f) / SR);
    const x = Math.sin(pc) * Math.exp(-t * 2.6) * vel * edge(n, N, 0.003, 0.2);
    put(duck, n0 + n, x * 0.22, 0.15);
    put(verbSend, n0 + n, x * 0.12);
    put(delaySend, n0 + n, x * 0.08, -0.3);
  }
}

function drone() {
  // Intro bed: a low A with slow filter motion, fading into the build.
  const lp = new Biquad();
  const s1 = sawOsc(hz(33));
  const s2 = sawOsc(hz(45) * 1.003);
  let ph = 0;
  const N = Math.round(10.5 * SR);
  for (let n = 0; n < N; n++) {
    const t = n / SR;
    if (n % 64 === 0) lp.set('lp', 180 + 260 * (0.5 + 0.5 * Math.sin(t * 0.9)) + 900 * range(t, 4, 10), 1.4);
    ph += (TAU * hz(33)) / SR;
    const env = Math.min(1, t / 1.5) * (1 - range(t, 9.5, 10.5));
    const x = (lp.run(s1() * 0.5 + s2() * 0.5) * 0.5 + Math.sin(ph) * 0.35) * env;
    put(bassBus, n, x * 0.5);
    put(verbSend, n, x * 0.15);
  }
}

function arrangeMusic() {
  drone();
  const bars = Math.round(VIDEO.duration / BAR);
  for (let b = 0; b < bars; b++) {
    const t = b * BAR;
    const ch = CHORDS[PROG[b % 4]];
    // Pad: from the build on, filter opening through the build and lift.
    if (t >= 2 && t < 60) {
      const cutoff = (x) => {
        if (x < 10) return 350 + 2600 * Math.pow(range(x, 2, 10), 2);
        if (x >= 50 && x < 54) return 2200 - 1500 * range(x, 50, 51.5) + 2500 * Math.pow(range(x, 51.5, 54), 2);
        return 3000;
      };
      padChord(t, BAR, ch.pad, cutoff, t < 4 ? 0.3 : 0.5);
    }
    // Arpeggio of chord tones, 16ths.
    if (t >= 4 && t < 60) {
      const notes = [ch.pad[0] + 12, ch.pad[1] + 12, ch.pad[2] + 12, ch.pad[0] + 24];
      const pat = [0, 1, 2, 3, 2, 1, 0, 1, 2, 3, 2, 1, 0, 2, 1, 3];
      for (let s = 0; s < 16; s++) {
        const ts = t + (s * BEAT) / 4;
        let cut = ts < 10 ? 600 + 2400 * range(ts, 4, 10) : 3600;
        if (ts >= 50 && ts < 54) cut = 1200 + 2800 * range(ts, 50, 54);
        const vel = (s % 4 === 0 ? 0.6 : 0.42) * (ts < 6 ? range(ts, 4, 6) : 1);
        pluck(ts, notes[pat[s]], vel, cut, s % 2 ? 0.35 : -0.35);
      }
    }
    // Bell motif from the AI scene on, and in the finale.
    if ((t >= 30 && t < 50) || (t >= 54 && t < 60)) {
      bell(t, ch.pad[2] + 24, 0.9);
      bell(t + BEAT * 2.5, ch.pad[1] + 24, 0.6);
    }
  }
  // Drums.
  for (let i = 0; i < VIDEO.duration / BEAT; i++) {
    const t = i * BEAT;
    if (drumsOn(t)) {
      kick(t);
      if (i % 2 === 1) clap(t, 0.9);
      bassNote(t + BEAT / 2, BEAT / 2 - 0.02, chordAt(t).bass, 1);
      bassNote(t + (BEAT * 3) / 4, BEAT / 4 - 0.02, chordAt(t).bass + 12, 0.55);
      hat(t + BEAT / 2, 0.75, true, 0.2);
    }
    // Heartbeat kicks through the build.
    if (t >= 4 && t < 8 && i % 4 === 0) kick(t, 0.8);
    for (let s = 0; s < 4; s++) {
      const ts = t + (s * BEAT) / 4;
      const lift = ts >= 50 && ts < 54;
      if ((drumsOn(ts) || lift) && s !== 2) hat(ts, s === 0 ? 0.5 : 0.85, false, s % 2 ? 0.3 : -0.3);
    }
  }
  snareRoll(8, 10);
  snareRoll(52, 54);
  // Final chord, Am(add9), held into silence.
  padChord(60, 3.2, [57, 59, 60, 64], () => 2600, 0.36);
  bell(60, 81, 1.1, 3.8);
  bell(60.75, 76, 0.7, 3.2);
  bassNote(60, 3.2, 33, 0.9);
}

// ---------------------------------------------------------------- sound effects

function sfxKey(t0, heavy = false) {
  const n0 = Math.round(t0 * SR);
  const N = Math.round((heavy ? 0.16 : 0.07) * SR);
  const bp = new Biquad().set('bp', 3200 * (0.9 + rnd() * 0.2), 2.5);
  const res = new Biquad().set('bp', 1700 * (0.9 + rnd() * 0.2), 9);
  let ph = 0;
  const pan = (rnd() - 0.5) * 0.4;
  for (let n = 0; n < N; n++) {
    const t = n / SR;
    const nz = noise();
    let x = bp.run(nz) * Math.exp(-t * 900) * 1.4 + res.run(nz) * Math.exp(-t * 90) * 0.9;
    if (heavy) {
      ph += (TAU * 140) / SR;
      x += Math.sin(ph) * Math.exp(-t * 28) * 0.8;
    }
    put(sfx, n0 + n, x * (heavy ? 0.55 : 0.4) * edge(n, N, 0.0004, 0.01), pan);
  }
}

function sfxGlitch(t0, len = 0.38) {
  const n0 = Math.round(t0 * SR);
  const N = Math.round(len * SR);
  let seg = 0;
  let f = 400;
  let on = 1;
  let ph = 0;
  let hold = 0;
  let held = 0;
  for (let n = 0; n < N; n++) {
    if (n >= seg) {
      seg = n + Math.round((0.012 + rnd() * 0.04) * SR);
      f = 80 + Math.pow(rnd(), 2) * 2400;
      on = rnd() > 0.25 ? 1 : 0;
      hold = 2 + Math.floor(rnd() * 24);
    }
    ph += f / SR;
    const sq = ph % 1 < 0.5 ? 1 : -1;
    if (n % hold === 0) held = noise();
    const x = (sq * 0.5 + held * 0.6) * on * (1 - n / N) * edge(n, N, 0.001, 0.01);
    put(sfx, n0 + n, x * 0.22, (rnd() - 0.5) * 0.8);
  }
}

function sfxRiser(t0, len) {
  const n0 = Math.round(t0 * SR);
  const N = Math.round(len * SR);
  const bpL = new Biquad();
  const bpR = new Biquad();
  let ph = 0;
  for (let n = 0; n < N; n++) {
    const k = n / N;
    if (n % 32 === 0) {
      const f = 250 * Math.pow(28, k);
      bpL.set('bp', f, 2.2);
      bpR.set('bp', f * 1.08, 2.2);
    }
    ph += (TAU * (180 * Math.pow(6, k) * (1 + 0.01 * Math.sin(n / SR * 30)))) / SR;
    const env = Math.pow(k, 2.2) * edge(n, N, 0.05, 0.004);
    const tone = Math.sin(ph) * 0.18 * k;
    const l = (bpL.run(noise()) * 0.9 + tone) * env;
    const r = (bpR.run(noise()) * 0.9 + tone) * env;
    const i = n0 + n;
    if (i >= LEN) break;
    sfx[0][i] += l * 0.5;
    sfx[1][i] += r * 0.5;
    verbSend[0][i] += l * 0.2;
    verbSend[1][i] += r * 0.2;
  }
}

function sfxImpact(t0) {
  const n0 = Math.round(t0 * SR);
  const N = Math.round(3.2 * SR);
  let ph = 0;
  const lp = new Biquad();
  for (let n = 0; n < N; n++) {
    const t = n / SR;
    if (n % 32 === 0) lp.set('lp', 200 + 4000 * Math.exp(-t * 7), 0.7);
    ph += (TAU * (26 + 70 * Math.exp(-t * 3.2))) / SR;
    const sub = Math.sin(ph) * Math.exp(-t * 1.5) * 0.9;
    const crack = lp.run(noise()) * Math.exp(-t * 5) * 0.75;
    const x = (Math.tanh(sub * 1.4) + crack) * edge(n, N, 0.001, 0.3);
    put(sfx, n0 + n, x * 0.7);
    put(verbSend, n0 + n, crack * 0.5);
  }
}

function sfxWhoosh(t0, len, hi = 1) {
  const n0 = Math.round(t0 * SR);
  const N = Math.round(len * SR);
  const bp = new Biquad();
  const bp2 = new Biquad();
  for (let n = 0; n < N; n++) {
    const k = n / N;
    if (n % 32 === 0) {
      const f = (350 + 2600 * Math.sin(Math.PI * Math.pow(k, 0.8))) * hi;
      bp.set('bp', f, 1.4);
      bp2.set('bp', f * 1.7, 2.5);
    }
    const env = Math.pow(Math.sin(Math.PI * Math.pow(k, 0.7)), 2) * edge(n, N, 0.005, 0.01);
    const x = (bp.run(noise()) + bp2.run(noise()) * 0.5) * env;
    put(sfx, n0 + n, x * 0.55, -0.8 + 1.6 * k);
    put(verbSend, n0 + n, x * 0.15);
  }
}

let pingCount = 0;
function sfxPing(t0) {
  const tones = chordAt(t0).pad.map((m) => m + 24);
  const m = tones[pingCount++ % tones.length];
  const n0 = Math.round(t0 * SR);
  const N = Math.round(0.7 * SR);
  const f = hz(m);
  let pc = 0;
  let pm = 0;
  const pan = ((pingCount % 3) - 1) * 0.35;
  for (let n = 0; n < N; n++) {
    const t = n / SR;
    pm += (TAU * f * 2) / SR;
    pc += ((TAU * f) / SR) * (1 + Math.sin(pm) * 0.6 * Math.exp(-t * 30));
    const x = (Math.sin(pc) + Math.sin(pc * 2.0) * 0.25 * Math.exp(-t * 14)) * Math.exp(-t * 7) * edge(n, N, 0.002, 0.05);
    put(sfx, n0 + n, x * 0.2, pan);
    put(delaySend, n0 + n, x * 0.1, -pan);
    put(verbSend, n0 + n, x * 0.08);
  }
}

function sfxData(t0, len) {
  let t = t0;
  while (t < t0 + len) {
    const n0 = Math.round(t * SR);
    const N = Math.round((0.008 + rnd() * 0.02) * SR);
    const f = 700 + rnd() * 3800;
    const pan = (rnd() - 0.5) * 1.4;
    const vel = 0.5 + rnd() * 0.5;
    let ph = 0;
    for (let n = 0; n < N; n++) {
      ph += f / SR;
      const x = (ph % 1 < 0.5 ? 1 : -1) * edge(n, N, 0.001, 0.003) * vel;
      put(sfx, n0 + n, x * 0.06, pan);
    }
    t += 0.025 + rnd() * 0.045;
  }
}

function sfxLock(t0) {
  const hit = (ts, vel) => {
    const n0 = Math.round(ts * SR);
    const N = Math.round(0.3 * SR);
    const hp = new Biquad().set('hp', 2800);
    const partials = [1180, 2210, 3470, 5030].map((f) => ({ f, ph: 0 }));
    let thump = 0;
    for (let n = 0; n < N; n++) {
      const t = n / SR;
      let x = hp.run(noise()) * Math.exp(-t * 380) * 1.2;
      for (const p of partials) {
        p.ph += (TAU * p.f) / SR;
        x += Math.sin(p.ph) * Math.exp(-t * (22 + p.f / 300)) * 0.22;
      }
      thump += (TAU * 95) / SR;
      x += Math.sin(thump) * Math.exp(-t * 30) * 0.9;
      put(sfx, n0 + n, x * vel * 0.5 * edge(n, N, 0.0003, 0.02));
      put(verbSend, n0 + n, x * vel * 0.12);
    }
  };
  hit(t0, 1);
  hit(t0 + 0.065, 0.45);
}

function sfxShimmer(t0, len) {
  const tones = [69, 72, 76, 79, 81, 84, 88, 91, 93];
  const grains = Math.round(len * 26);
  for (let g = 0; g < grains; g++) {
    const ts = t0 + Math.pow(rnd(), 1.4) * len;
    const f = hz(tones[Math.floor(rnd() * tones.length)] + 12 * Math.floor(rnd() * 2));
    const dur = 0.25 + rnd() * 0.6;
    const n0 = Math.round(ts * SR);
    const N = Math.round(dur * SR);
    const pan = (rnd() - 0.5) * 1.6;
    let ph = rnd() * TAU;
    for (let n = 0; n < N; n++) {
      const t = n / SR;
      ph += (TAU * f) / SR;
      const x = Math.sin(ph) * Math.exp(-t * 6) * edge(n, N, 0.004, 0.02) * (1 - (ts - t0) / len * 0.6);
      put(sfx, n0 + n, x * 0.045, pan);
      put(verbSend, n0 + n, x * 0.06);
    }
  }
}

function arrangeSfx() {
  for (const c of CUES) {
    switch (c.type) {
      case 'key': sfxKey(c.t); break;
      case 'enter': sfxKey(c.t, true); break;
      case 'glitch': sfxGlitch(c.t); break;
      case 'riser': sfxRiser(c.t, c.len); break;
      case 'impact': sfxImpact(c.t); break;
      case 'whoosh': sfxWhoosh(c.t - 0.25, 0.9); break;
      case 'swipe': sfxWhoosh(c.t - 0.22, 0.42, 1.5); break;
      case 'ping': sfxPing(c.t); break;
      case 'data': sfxData(c.t, c.len); break;
      case 'lock': sfxLock(c.t); break;
      case 'shimmer': sfxShimmer(c.t, c.len); break;
      default: throw new Error(`unknown cue ${c.type}`);
    }
  }
}

// ---------------------------------------------------------------- effects & mix

function sidechain() {
  const kicks = [];
  for (let i = 0; i < VIDEO.duration / BEAT; i++) if (drumsOn(i * BEAT)) kicks.push(i * BEAT);
  let k = 0;
  for (let n = 0; n < LEN; n++) {
    const t = n / SR;
    while (k + 1 < kicks.length && kicks[k + 1] <= t) k++;
    let g = 1;
    if (kicks.length && t >= kicks[k]) {
      const d = t - kicks[k];
      g = 1 - 0.55 * (d < 0.005 ? d / 0.005 : Math.exp(-(d - 0.005) * 9));
    }
    duck[0][n] *= g;
    duck[1][n] *= g;
  }
}

function delay([inL, inR], out) {
  const D = Math.round(BEAT * 0.75 * SR);
  const bufL = new Float32Array(D);
  const bufR = new Float32Array(D);
  const lpL = new Biquad().set('lp', 3500);
  const lpR = new Biquad().set('lp', 3500);
  let p = 0;
  for (let n = 0; n < LEN; n++) {
    const dl = bufL[p];
    const dr = bufR[p];
    // Ping-pong: each side feeds the other.
    bufL[p] = inL[n] + lpR.run(dr) * 0.42;
    bufR[p] = inR[n] * 0.3 + lpL.run(dl) * 0.42;
    out[0][n] += dl * 0.55;
    out[1][n] += dr * 0.55;
    p = (p + 1) % D;
  }
}

function reverb([inL, inR], out, wet = 0.9) {
  // Freeverb: eight damped combs and four all-passes per side.
  const combs = [1116, 1188, 1277, 1356, 1422, 1491, 1557, 1617].map((x) => Math.round((x * SR) / 44100));
  const aps = [556, 441, 341, 225].map((x) => Math.round((x * SR) / 44100));
  const make = (spread) => ({
    c: combs.map((l) => ({ b: new Float32Array(l + spread), p: 0, s: 0 })),
    a: aps.map((l) => ({ b: new Float32Array(l + spread), p: 0 })),
  });
  const sides = [make(0), make(23)];
  const fb = 0.86;
  const damp = 0.3;
  const pre = new Biquad().set('hp', 220);
  const pre2 = new Biquad().set('hp', 220);
  for (let n = 0; n < LEN; n++) {
    const ins = [pre.run(inL[n]), pre2.run(inR[n])];
    for (let s = 0; s < 2; s++) {
      const x = (ins[0] + ins[1]) * 0.5 * 0.03;
      let y = 0;
      for (const c of sides[s].c) {
        const o = c.b[c.p];
        c.s = o * (1 - damp) + c.s * damp;
        c.b[c.p] = x + c.s * fb;
        c.p = (c.p + 1) % c.b.length;
        y += o;
      }
      for (const a of sides[s].a) {
        const o = a.b[a.p];
        a.b[a.p] = y + o * 0.5;
        a.p = (a.p + 1) % a.b.length;
        y = o - y;
      }
      out[s][n] += y * wet;
    }
  }
}

function loudness(file) {
  const r = execFileSync('sh', ['-c', `ffmpeg -hide_banner -nostats -i "${file}" -af loudnorm=I=-14:TP=-1:print_format=json -f null - 2>&1`]).toString();
  const j = JSON.parse(r.slice(r.lastIndexOf('{'), r.lastIndexOf('}') + 1));
  return { I: parseFloat(j.input_i), TP: parseFloat(j.input_tp), LRA: parseFloat(j.input_lra) };
}

function limiter([L, R], ceilingDb = -1.5) {
  const ceil = Math.pow(10, ceilingDb / 20);
  const LA = Math.round(0.004 * SR);
  const req = new Float32Array(LEN);
  for (let n = 0; n < LEN; n++) {
    const p = Math.max(Math.abs(L[n]), Math.abs(R[n]));
    req[n] = p > ceil ? ceil / p : 1;
  }
  // Sliding minimum over the look-ahead window, then a moving average so the
  // gain is already down when the peak arrives.
  const mins = new Float32Array(LEN);
  const dq = [];
  for (let n = LEN - 1; n >= 0; n--) {
    while (dq.length && req[dq[dq.length - 1]] >= req[n]) dq.pop();
    dq.push(n);
    while (dq[0] > n + LA) dq.shift();
    mins[n] = req[dq[0]];
  }
  let acc = LA;
  let g = 1;
  const rel = 1 - Math.exp(-1 / (0.08 * SR));
  for (let n = 0; n < LEN; n++) {
    acc += mins[n] - (n >= LA ? mins[n - LA] : 1);
    const s = Math.min(1, acc / LA);
    g = s < g ? s : g + (s - g) * rel;
    L[n] *= g;
    R[n] *= g;
  }
}

function writeWav(file, [L, R]) {
  const bytes = 3;
  const data = Buffer.alloc(LEN * 2 * bytes);
  let o = 0;
  for (let n = 0; n < LEN; n++) {
    for (const ch of [L, R]) {
      const dither = (rnd() - rnd()) / 8388608;
      const v = Math.round(clamp(ch[n] + dither, -1, 1) * 8388607);
      data.writeIntLE(v, o, 3);
      o += 3;
    }
  }
  const h = Buffer.alloc(44);
  h.write('RIFF', 0);
  h.writeUInt32LE(36 + data.length, 4);
  h.write('WAVE', 8);
  h.write('fmt ', 12);
  h.writeUInt32LE(16, 16);
  h.writeUInt16LE(1, 20);
  h.writeUInt16LE(2, 22);
  h.writeUInt32LE(SR, 24);
  h.writeUInt32LE(SR * 2 * bytes, 28);
  h.writeUInt16LE(2 * bytes, 32);
  h.writeUInt16LE(bytes * 8, 34);
  h.write('data', 36);
  h.writeUInt32LE(data.length, 40);
  fs.writeFileSync(file, Buffer.concat([h, data]));
}

export function synthesize(out = path.join(ROOT, 'out', 'audio.wav')) {
  const t0 = Date.now();
  arrangeMusic();
  arrangeSfx();
  sidechain();
  const mix = bus();
  for (const b of [drums, bassBus, duck]) for (let c = 0; c < 2; c++) for (let n = 0; n < LEN; n++) mix[c][n] += b[c][n] * 0.9;
  for (let c = 0; c < 2; c++) for (let n = 0; n < LEN; n++) mix[c][n] += sfx[c][n];
  delay(delaySend, mix);
  delay(delaySend, verbSend);
  reverb(verbSend, mix, 1.0);
  // DC blocker, gentle bus glue, then the end fade to digital silence at 64 s.
  const dc = [new Biquad().set('hp', 22), new Biquad().set('hp', 22)];
  for (let n = 0; n < LEN; n++) {
    const t = n / SR;
    for (let c = 0; c < 2; c++) mix[c][n] = dc[c].run(mix[c][n]);
    const fade = t < 62 ? 1 : Math.pow(Math.cos((Math.PI / 2) * range(t, 62, 63.95)), 1.5);
    for (let c = 0; c < 2; c++) mix[c][n] = Math.tanh(mix[c][n] * 0.9) * fade;
  }
  fs.mkdirSync(path.dirname(out), { recursive: true });
  const tmp = out.replace(/\.wav$/, '.pre.wav');
  // Two passes: measure, set the gain for -14 LUFS, limit, measure again.
  const pre = [Float32Array.from(mix[0]), Float32Array.from(mix[1])];
  let gainDb = 0;
  let result;
  for (let pass = 0; pass < 3; pass++) {
    const g = Math.pow(10, gainDb / 20);
    const cur = [pre[0].map((x) => x * g), pre[1].map((x) => x * g)];
    limiter(cur, -1.6);
    writeWav(tmp, cur);
    result = loudness(tmp);
    const diff = -14 - result.I;
    if (Math.abs(diff) < 0.3 && result.TP <= -1) break;
    gainDb += diff;
  }
  fs.renameSync(tmp, out);
  console.log(`audio: ${path.relative(process.cwd(), out)}  ${VIDEO.duration}s  I=${result.I} LUFS  TP=${result.TP} dBTP  LRA=${result.LRA}  (${((Date.now() - t0) / 1000).toFixed(1)}s)`);
  return result;
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const i = process.argv.indexOf('--out');
  synthesize(i > 0 ? path.resolve(process.argv[i + 1]) : undefined);
}
