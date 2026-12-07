// Static file server for the production build with SPA fallback. The API is
// not served here: the tests intercept /api with Playwright routes (see mock-api.ts).
import { createReadStream, existsSync, statSync } from 'node:fs';
import { createServer } from 'node:http';
import { extname, join, normalize, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = fileURLToPath(new URL('.', import.meta.url));
const base = resolve(process.env.E2E_DIST ?? join(here, '..', 'dist', 'e2e'));
const root = existsSync(join(base, 'browser', 'index.html')) ? join(base, 'browser') : base;
const port = Number(process.env.E2E_PORT ?? 4310);

if (!existsSync(join(root, 'index.html'))) {
  console.error(
    `No build in ${root}. Run "npm run e2e" or build with --output-path=dist/e2e first.`,
  );
  process.exit(1);
}

const types = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.json': 'application/json',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.ico': 'image/x-icon',
  '.woff': 'font/woff',
  '.woff2': 'font/woff2',
  '.ttf': 'font/ttf',
  '.txt': 'text/plain; charset=utf-8',
};

createServer((req, res) => {
  const path = decodeURIComponent(new URL(req.url ?? '/', 'http://localhost').pathname);
  if (path.startsWith('/api/')) {
    res.writeHead(502, { 'Content-Type': 'application/json' });
    res.end(
      JSON.stringify({
        error: { code: 'not_mocked', message: `Not mocked: ${req.method} ${path}` },
      }),
    );
    return;
  }
  let file = normalize(join(root, path));
  if (!file.startsWith(root) || !existsSync(file) || statSync(file).isDirectory()) {
    file = join(root, 'index.html');
  }
  res.writeHead(200, { 'Content-Type': types[extname(file)] ?? 'application/octet-stream' });
  createReadStream(file).pipe(res);
}).listen(port, '127.0.0.1', () =>
  console.log(`e2e server on http://127.0.0.1:${port} serving ${root}`),
);
