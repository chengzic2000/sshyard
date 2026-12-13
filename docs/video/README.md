# SSHYard promo film

A 64-second promo film for SSHYard, without dialogue, in two separate cuts: English and Chinese. All of it is code:

- **Picture:** three.js scenes, rendered frame by frame in headless Chrome.
- **Music and sound effects:** synthesized from scratch in JavaScript. No samples are used.
- **Type:** every line of text is set in Source Han Sans (思源黑体), loaded from the fonts installed on this computer.

## Build

Requirements: Node.js 20+, ffmpeg, Google Chrome, and Source Han Sans CN installed as a system font (Light, Regular, Medium, Bold and Heavy weights).

```sh
cd docs/video
npm install
npm run build                       # out/audio.wav, out/sshyard-promo-en.mp4, out/sshyard-promo-zh.mp4
node scripts/build.mjs --lang zh    # one language only
node scripts/build.mjs --skip-audio # reuse out/audio.wav
```

Output: 1920×1080, 60 fps, H.264 (CRF 16) with AAC 256 kbps at 48 kHz, mastered to about -14 LUFS with a true peak of at most -1 dBTP. `out/` and `node_modules/` are not committed.

## Preview and stills

```sh
npm run serve                       # then open http://127.0.0.1:5173/index.html?lang=zh&play=1
                                    # ?t=12.5 shows a single frame at that time
node scripts/render.mjs --lang en --stills 4.5,18,54.2   # PNG stills to out/stills/
node scripts/render.mjs --lang zh --from 8 --to 12        # a short clip
node scripts/audio.mjs                                    # soundtrack only
```

## Layout

| Path | Purpose |
| --- | --- |
| `src/timeline.js` | The single source of truth: frame size, tempo, scenes, music sections, sound cues and all on-screen text in both languages |
| `src/main.js` | Builds the scenes and exposes `window.SSHYARD_VIDEO = { ready, seek(t) }`; impact, swipe, riser and glitch cues drive the lens effects |
| `src/scenes/*.js` | One module per scene |
| `src/post.js` | Bloom, HUD text pass, and a lens pass for aberration, zoom blur, glitch, vignette, grain, flash and fade |
| `src/text.js`, `src/panel.js`, `src/env.js` | Canvas-texture text, glass panels for screenshots, and shared scenery |
| `scripts/audio.mjs` | Synthesizer, arrangement, effects (delay, reverb, side-chain), limiter and loudness pass |
| `scripts/render.mjs` | Headless Chrome → PNG frames piped into ffmpeg |
| `scripts/serve.mjs` | Static server; maps the app screenshots (`docs/screenshots/<lang>/*.webp`, in the cut's language) and icon (`resources/icon.png`) to `/assets/` |

Every frame is a pure function of the film time: there is no wall clock and no `Math.random`, so any frame can be rendered in any order. Sound and picture use the same cue list in `timeline.js`. To retime a moment, change it in that file and rebuild.
