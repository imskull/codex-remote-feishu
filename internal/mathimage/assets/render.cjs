'use strict';
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright');
let browser;
let closing = false;
let inputEnded = false;
async function close() {
  if (closing) return;
  closing = true;
  if (browser) await browser.close().catch(() => {});
}
process.on('SIGTERM', () => close().finally(() => process.exit(1)));
process.on('SIGINT', () => close().finally(() => process.exit(1)));
// The parent closes this pipe on cancellation. Unlike process termination this
// also allows Playwright to reap Chromium and delete its temporary profile.
process.stdin.on('end', () => { inputEnded = true; if (browser) close().finally(() => process.exit(1)); });
const watchdog = setTimeout(() => close().finally(() => process.exit(1)), 14500);
watchdog.unref();
let input = '';
process.stdin.setEncoding('utf8');
process.stdin.on('data', async chunk => {
  input += chunk;
  if (Buffer.byteLength(input) > 600000) process.exit(1);
  const newline = input.indexOf('\n');
  if (newline < 0 || browser) return;
  try {
    const formulas = JSON.parse(input.slice(0, newline));
    if (!Array.isArray(formulas) || formulas.length > 64) throw Error('invalid batch');
    browser = await chromium.launch({ headless: true, executablePath: process.env.CODEX_MATHIMAGE_CHROMIUM || undefined });
    if (inputEnded) { await close(); process.exit(1); }
    const context = await browser.newContext({ deviceScaleFactor: 2, offline: true, viewport: { width: 1600, height: 1200 } });
    await context.route('**/*', route => route.abort());
    const page = await context.newPage();
    const katexRoot = path.dirname(require.resolve('katex/package.json'));
    let css = fs.readFileSync(path.join(katexRoot, 'dist/katex.min.css'), 'utf8');
    css = css.replace(/url\(([^)]+)\)/g, (_, name) => {
      const file = path.join(katexRoot, 'dist', name.replace(/["']/g, ''));
      return `url(data:font/woff2;base64,${fs.readFileSync(file).toString('base64')})`;
    });
    // Lark presents markdown images as full-width blocks. Give every formula a
    // card-width white canvas so Lark preserves the requested one-fifth scale.
    await page.setContent('<!doctype html><meta charset="utf-8"><style>body{margin:0;background:white;color:#172b4d}#math{display:inline-block;box-sizing:border-box;min-width:580px;max-width:1600px;line-height:1.2}#math.display{padding:1.6px;font-size:4px;text-align:center}#math.inline{padding:0.8px;font-size:3.2px;text-align:left}.katex-display{margin:0}</style><div id="math"></div>');
    await page.addStyleTag({ content: css });
    await page.addScriptTag({ path: path.join(katexRoot, 'dist/katex.min.js') });
    const results = [];
    for (const f of formulas) {
      try {
        if (typeof f.source !== 'string' || Buffer.byteLength(f.source) > 8192) throw Error('formula too large');
        await page.evaluate(f => {
          const element = document.getElementById('math');
          element.className = f.display ? 'display' : 'inline';
          katex.render(f.source, element, { displayMode: !!f.display, throwOnError: true, trust: false, strict: 'error', maxExpand: 1000, maxSize: 20 });
        }, f);
        await page.evaluate(() => document.fonts.ready);
        const box = await page.locator('#math').boundingBox();
        const overflow = await page.locator('#math').evaluate(el => el.scrollWidth > 1600 || el.scrollHeight > 1200);
        if (!box || overflow || box.width > 1600 || box.height > 1200) throw Error('formula dimensions exceed limit');
        results.push({ png: (await page.locator('#math').screenshot({ timeout: 3000 })).toString('base64') });
      } catch (error) { results.push({ error: String(error.message).slice(0, 300) }); }
    }
    process.stdout.write(JSON.stringify(results) + '\n');
  } catch (error) { process.stderr.write(String(error.message)); process.exitCode = 1; }
  finally { await close(); process.exit(); }
});
