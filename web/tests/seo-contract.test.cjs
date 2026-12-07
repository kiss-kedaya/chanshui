const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");

const WEB_ROOT = path.join(__dirname, "..");

test("SEO assets exist in web/public with valid robots, sitemap, llms, manifest, and icons", () => {
  const pub = path.join(WEB_ROOT, "public");
  const robots = fs.readFileSync(path.join(pub, "robots.txt"), "utf8");
  assert.match(robots, /Sitemap:\s*https:\/\/chanshui\.dev\/sitemap\.xml/);
  assert.match(robots, /Disallow:\s*\/admin/);
  assert.match(robots, /Disallow:\s*\/api\//);

  const sitemap = fs.readFileSync(path.join(pub, "sitemap.xml"), "utf8");
  assert.match(sitemap, /<loc>https:\/\/chanshui\.dev\/<\/loc>/);
  assert.match(sitemap, /<loc>https:\/\/chanshui\.dev\/docs<\/loc>/);
  assert.match(sitemap, /<loc>https:\/\/chanshui\.dev\/history<\/loc>/);

  const llms = fs.readFileSync(path.join(pub, "llms.txt"), "utf8");
  assert.match(llms, /chanshui\.dev/);
  assert.match(llms, /kiss-kedaya\/chanshui/);

  const manifest = JSON.parse(fs.readFileSync(path.join(pub, "manifest.webmanifest"), "utf8"));
  assert.ok(manifest.name && manifest.icons && manifest.icons.length >= 2);

  for (const asset of ["favicon.ico", "apple-touch-icon.png", "icon-192.png", "icon-512.png", "og-image.png"]) {
    const stat = fs.statSync(path.join(pub, asset));
    assert.ok(stat.size > 1000, `${asset} should be non-empty (${stat.size} bytes)`);
  }
});

test("Every route layout has unique, non-short titles and descriptions, canonical URLs, and JSON-LD", () => {
  const files = {
    root: fs.readFileSync(path.join(WEB_ROOT, "app/layout.tsx"), "utf8"),
    docs: fs.readFileSync(path.join(WEB_ROOT, "app/docs/layout.tsx"), "utf8"),
    history: fs.readFileSync(path.join(WEB_ROOT, "app/history/layout.tsx"), "utf8"),
    admin: fs.readFileSync(path.join(WEB_ROOT, "app/admin/layout.tsx"), "utf8"),
  };
  const titles = new Set();
  for (const [name, src] of Object.entries(files)) {
    const tMatch = src.match(/(?:default|absolute):\s*"([^"]+)"/);
    assert.ok(tMatch, `${name} layout missing title`);
    assert.ok(tMatch[1].length >= 25, `${name} title too short for Bing (${tMatch[1].length} chars): ${tMatch[1]}`);
    assert.ok(!titles.has(tMatch[1]), `duplicate title across routes: ${tMatch[1]}`);
    titles.add(tMatch[1]);

    const dMatch = src.match(/description:\s*\n?\s*"([^"]+)"/);
    assert.ok(dMatch, `${name} layout missing description`);
    assert.ok(dMatch[1].length >= 60, `${name} description too short for Bing (${dMatch[1].length} chars): ${dMatch[1]}`);
  }
  assert.match(files.root, /application\/ld\+json/);
  assert.match(files.root, /og-image\.png/);
  assert.match(files.root, /summary_large_image/);
  assert.match(files.docs, /canonical:\s*"https:\/\/chanshui\.dev\/docs"/);
  assert.match(files.history, /canonical:\s*"https:\/\/chanshui\.dev\/history"/);
  assert.match(files.admin, /index:\s*false/);

  // History static boot fallback must include an <h1> so SSR HTML never lacks an h1 tag.
  const historyPage = fs.readFileSync(path.join(WEB_ROOT, "app/history/page.tsx"), "utf8");
  const bootSection = historyPage.slice(0, historyPage.indexOf("function ReportIndex"));
  assert.match(bootSection, /<h1[\s>]/, "ReportBoot SSR fallback must render an <h1> tag");
});
