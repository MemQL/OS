// Serves the page as it was put together, from the folder PAGE, to this machine only.
// As a program, which `make artifact-preview` runs, it puts the stand-in in front of the
// page's scripts. In the address, ?today shows an instance of an earlier release,
// ?big a large company, ?plain one without a brand, ?empty one without a machine.
// "Approve with your passkey" then opens approve.html beside this file, which stands in
// for the instance's own page.
import { createServer } from 'node:http';
import { readFile } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import path from 'node:path';

const here = path.dirname(fileURLToPath(import.meta.url)), root = path.resolve(process.env.PAGE);
const TYPES = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.png': 'image/png', '.json': 'application/json' };

export function serve(port = 0, { look = false } = {}) {
  const server = createServer(async (req, res) => {
    const { pathname } = new URL(req.url, 'http://x');
    // The page has no test/ of its own: what is looked for there is what lies here.
    const [from, name] = look && pathname.startsWith('/test/') ? [here, pathname.slice(6)] : [root, pathname === '/' ? 'index.html' : pathname];
    const file = path.normalize(path.join(from, decodeURIComponent(name)));
    try {
      if (!file.startsWith(from + path.sep)) throw new Error('outside');
      let body = await readFile(file);
      if (look && pathname === '/') body = String(body).replace('<head>', '<head><script src="test/door.js"></script><script src="test/look.js"></script>');
      res.writeHead(200, { 'content-type': `${TYPES[path.extname(file)] ?? 'application/octet-stream'}; charset=utf-8`, 'cache-control': 'no-store' }).end(body);
    } catch { res.writeHead(404).end('not here'); }
  });
  return new Promise(go => server.listen(port, '127.0.0.1', () => go({ url: `http://127.0.0.1:${server.address().port}/`, close: () => server.close() })));
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const { url } = await serve(Number(process.argv[2] ?? 4173), { look: true });
  console.log(`${url}\n${url}?today\n${url}?empty\n${url}?big\n${url}?plain`);
}
