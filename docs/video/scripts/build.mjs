// Builds both films: synthesizes the soundtrack, then renders and muxes the
// English and Chinese videos.
//
//   node scripts/build.mjs [--lang en|zh] [--skip-audio]

import path from 'node:path';
import fs from 'node:fs';
import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { synthesize } from './audio.mjs';
import { render, parseArgs } from './render.mjs';
import { VIDEO, LANGS } from '../src/timeline.js';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const OUT = path.join(ROOT, 'out');
const args = parseArgs(process.argv.slice(2));
const audio = path.join(OUT, 'audio.wav');

if (!args['skip-audio'] || !fs.existsSync(audio)) synthesize(audio);

for (const lang of args.lang ? [args.lang] : LANGS) {
  const out = path.join(OUT, `sshyard-promo-${lang}.mp4`);
  await render({ lang, audio, out });
  const probe = execFileSync('ffprobe', ['-v', 'error', '-count_frames', '-select_streams', 'v:0', '-show_entries', 'stream=nb_read_frames,width,height,r_frame_rate:format=duration', '-of', 'default=nw=1', out]).toString();
  const frames = Number(/nb_read_frames=(\d+)/.exec(probe)?.[1]);
  const expected = VIDEO.duration * VIDEO.fps;
  if (frames !== expected) throw new Error(`${out}: ${frames} frames, expected ${expected}`);
  console.log(probe.trim().split('\n').join('  '));
}
