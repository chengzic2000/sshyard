// Renders the film frame by frame in headless Chrome and pipes PNG frames
// straight into ffmpeg (no frames on disk).
//
//   node scripts/render.mjs --lang en [--from 0 --to 64] [--fps 60]
//        [--audio out/audio.wav] [--out out/sshyard-promo-en.mp4]
//        [--stills 1.2,4.5]   (write PNG stills to out/stills/ instead of a video)

import { spawn } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import puppeteer from 'puppeteer-core';
import { startServer } from './serve.mjs';
import { VIDEO } from '../src/timeline.js';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const CHROME = process.env.CHROME_PATH ?? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome';

export function parseArgs(argv) {
  const out = {};
  for (let i = 0; i < argv.length; i++) {
    if (argv[i].startsWith('--')) {
      const key = argv[i].slice(2);
      const next = argv[i + 1];
      out[key] = next === undefined || next.startsWith('--') ? true : (i++, next);
    }
  }
  return out;
}

export async function openFilm(lang) {
  const server = await startServer();
  const browser = await puppeteer.launch({
    executablePath: CHROME,
    headless: true,
    args: ['--use-angle=metal', '--enable-gpu', '--ignore-gpu-blocklist', '--enable-webgl', '--hide-scrollbars', '--force-color-profile=srgb', '--disable-background-timer-throttling'],
    defaultViewport: { width: VIDEO.width, height: VIDEO.height, deviceScaleFactor: 1 },
  });
  const page = await browser.newPage();
  const errors = [];
  page.on('console', (m) => {
    if (m.type() === 'error' || m.type() === 'warning') errors.push(`${m.type()}: ${m.text()}`);
  });
  page.on('pageerror', (e) => errors.push(`pageerror: ${e.message}`));
  await page.goto(`${server.url}/index.html?lang=${lang}`, { waitUntil: 'load' });
  await page.waitForFunction(() => window.SSHYARD_VIDEO, { timeout: 30000 });
  await page.evaluate(() => window.SSHYARD_VIDEO.ready);
  const fontOk = await page.evaluate(() => document.fonts.check('700 48px SHS', '思源'));
  if (!fontOk) throw new Error('Source Han Sans CN is not installed or did not load');
  const gl = await page.evaluate(() => {
    const c = document.querySelector('canvas').getContext('webgl2');
    const ext = c.getExtension('WEBGL_debug_renderer_info');
    return ext ? c.getParameter(ext.UNMASKED_RENDERER_WEBGL) : 'unknown';
  });
  const frame = async (t) => {
    await page.evaluate((x) => window.SSHYARD_VIDEO.seek(x), t);
    return page.screenshot({ type: 'png', optimizeForSpeed: true, captureBeyondViewport: false });
  };
  const close = async () => {
    await browser.close();
    server.close();
  };
  return { page, frame, close, errors, gl };
}

function write(stream, buf) {
  return stream.write(buf) ? Promise.resolve() : new Promise((ok) => stream.once('drain', ok));
}

export async function render({ lang = 'en', from = 0, to = VIDEO.duration, fps = VIDEO.fps, audio, out }) {
  out ??= path.join(ROOT, 'out', `sshyard-promo-${lang}${from || to !== VIDEO.duration ? `-${from}-${to}` : ''}.mp4`);
  fs.mkdirSync(path.dirname(out), { recursive: true });
  // Headless Chrome detaches the page after a few hundred screenshots, so a
  // fresh browser renders each batch. Frames are pure functions of t, so a
  // failed frame is simply rendered again in a new browser.
  const BATCH = 150;
  let film = null;
  let inBatch = 0;
  const errors = [];
  const reopen = async () => {
    if (film) {
      errors.push(...film.errors);
      await film.close().catch(() => {});
    }
    film = await openFilm(lang);
    inBatch = 0;
  };
  const capture = async (t) => {
    for (let attempt = 1; ; attempt++) {
      try {
        if (!film || inBatch >= BATCH) await reopen();
        inBatch++;
        return await film.frame(t);
      } catch (e) {
        if (attempt >= 4) throw e;
        console.warn(`\n[${lang}] frame at ${t.toFixed(3)}s failed (${e.message}); reopening`);
        film = await (film?.close().catch(() => {}), null);
      }
    }
  };
  await reopen();
  console.log(`[${lang}] renderer: ${film.gl}`);
  const first = Math.round(from * fps);
  const last = Math.round(to * fps); // exclusive
  const args = ['-y', '-hide_banner', '-loglevel', 'error', '-f', 'image2pipe', '-framerate', String(fps), '-c:v', 'png', '-i', '-'];
  if (audio) args.push('-ss', String(from), '-t', String(to - from), '-i', audio);
  args.push(
    '-vf', 'scale=out_color_matrix=bt709:out_range=tv:flags=lanczos+accurate_rnd+full_chroma_int,format=yuv420p',
    '-c:v', 'libx264', '-preset', 'slow', '-crf', '16', '-profile:v', 'high',
    '-color_primaries', 'bt709', '-color_trc', 'bt709', '-colorspace', 'bt709', '-color_range', 'tv',
  );
  if (audio) args.push('-c:a', 'aac', '-b:a', '256k', '-ar', String(VIDEO.sampleRate), '-map', '0:v', '-map', '1:a');
  args.push('-movflags', '+faststart', out);
  const ff = spawn('ffmpeg', args, { stdio: ['pipe', 'inherit', 'inherit'] });
  const done = new Promise((ok, fail) => ff.on('close', (code) => (code === 0 ? ok() : fail(new Error(`ffmpeg exited ${code}`)))));
  const started = Date.now();
  for (let f = first; f < last; f++) {
    const buf = await capture(f / fps);
    await write(ff.stdin, buf);
    const n = f - first + 1;
    if (n % 60 === 0 || f === last - 1) {
      const per = (Date.now() - started) / n;
      const eta = ((last - f - 1) * per) / 1000;
      process.stdout.write(`\r[${lang}] frame ${f + 1}/${last}  ${per.toFixed(0)} ms/frame  eta ${eta.toFixed(0)}s   `);
    }
  }
  ff.stdin.end();
  await done;
  process.stdout.write('\n');
  errors.push(...film.errors);
  await film.close();
  if (errors.length) console.warn(`[${lang}] page messages:\n  ` + [...new Set(errors)].slice(0, 20).join('\n  '));
  console.log(`[${lang}] wrote ${path.relative(process.cwd(), out)}`);
  return out;
}

export async function stills({ lang = 'en', times, dir }) {
  dir ??= path.join(ROOT, 'out', 'stills');
  fs.mkdirSync(dir, { recursive: true });
  const film = await openFilm(lang);
  console.log(`[${lang}] renderer: ${film.gl}`);
  for (const t of times) {
    const buf = await film.frame(t);
    fs.writeFileSync(path.join(dir, `${lang}-${t.toFixed(2)}.png`), buf);
  }
  if (film.errors.length) console.warn(`[${lang}] page messages:\n  ` + [...new Set(film.errors)].slice(0, 20).join('\n  '));
  await film.close();
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const a = parseArgs(process.argv.slice(2));
  if (a.stills) {
    await stills({ lang: a.lang ?? 'en', times: String(a.stills).split(',').map(Number), dir: a.dir });
  } else {
    await render({
      lang: a.lang ?? 'en',
      from: Number(a.from ?? 0),
      to: Number(a.to ?? VIDEO.duration),
      fps: Number(a.fps ?? VIDEO.fps),
      audio: a.audio,
      out: a.out,
    });
  }
}
