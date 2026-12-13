// Zero-dependency static server for the film page. Serves docs/video/ and maps
// the app's screenshots (docs/screenshots/) and icon from the repository to
// /assets/ (read-only).

import http from 'node:http';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const REPO = path.resolve(ROOT, '..', '..');

const SHOTS = path.join(REPO, 'docs', 'screenshots');
const ASSETS = {
  'icon.png': 'resources/icon.png',
  'logo-ui.png': 'icon/logo-ui.png',
};

const TYPES = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.mjs': 'text/javascript; charset=utf-8',
  '.json': 'application/json',
  '.png': 'image/png',
  '.webp': 'image/webp',
  '.wav': 'audio/wav',
};

function resolve(urlPath) {
  const p = decodeURIComponent(urlPath.split('?')[0]);
  if (p === '/' || p === '') return path.join(ROOT, 'index.html');
  if (p.startsWith('/assets/screenshots/')) {
    const file = path.resolve(SHOTS, '.' + p.slice('/assets/screenshots'.length));
    return file.startsWith(SHOTS + path.sep) ? file : null;
  }
  if (p.startsWith('/assets/')) {
    const rel = ASSETS[p.slice('/assets/'.length)];
    return rel ? path.join(REPO, rel) : null;
  }
  const file = path.resolve(ROOT, '.' + p);
  return file.startsWith(ROOT + path.sep) ? file : null;
}

export function startServer({ port = 0 } = {}) {
  const server = http.createServer((req, res) => {
    const file = resolve(req.url);
    if (!file || !fs.existsSync(file) || !fs.statSync(file).isFile()) {
      res.writeHead(404).end('not found');
      return;
    }
    res.writeHead(200, { 'content-type': TYPES[path.extname(file)] ?? 'application/octet-stream', 'cache-control': 'no-store' });
    fs.createReadStream(file).pipe(res);
  });
  return new Promise((ok) => {
    server.listen(port, '127.0.0.1', () => {
      ok({ url: `http://127.0.0.1:${server.address().port}`, close: () => server.close() });
    });
  });
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const port = Number(process.argv[2] ?? 5173);
  const { url } = await startServer({ port });
  console.log(`serving ${ROOT} at ${url}/index.html?lang=en&play=1`);
}
