// Browser checks for the dashboard: starts a throwaway NestNAS, opens every tab
// at phone and desktop widths in both themes, and saves screenshots.
// Fails on script errors and content cut off at the right. Accessibility findings and small
// tap targets are listed as warnings.
//
//   make build && cd tests/ui && npm ci && npx playwright install chromium && npm run check
const { chromium } = require("playwright");
const { spawn } = require("child_process");
const fs = require("fs");
const os = require("os");
const path = require("path");

const BIN = path.resolve(process.env.NESTNAS_BIN || path.join(__dirname, "../../nestnas"));
const PORT = Number(process.env.PORT || 18700);
const URL = `http://127.0.0.1:${PORT}/`;
const OUT = path.join(__dirname, "screenshots");
const TABS = ["files", "search", "people", "movies", "backup", "shares", "trash", "snapshots", "health", "connect", "network", "users", "account"];
const SIZES = { phone: { width: 360, height: 780 }, tablet: { width: 810, height: 1080 }, desktop: { width: 1280, height: 800 } };
const AXE = require.resolve("axe-core/axe.min.js");

const home = fs.mkdtempSync(path.join(os.tmpdir(), "nestnas-ui-"));
const failures = [];
const warnings = new Set();

async function waitForServer() {
  for (let i = 0; i < 50; i++) {
    try { if ((await fetch(URL + "api/status")).ok) return; } catch {}
    await new Promise(r => setTimeout(r, 200));
  }
  throw new Error("NestNAS did not start: " + BIN);
}

async function post(request, api, data) {
  const r = await request.post(URL + api, { data });
  if (!r.ok()) throw new Error(`${api}: ${r.status()} ${await r.text()}`);
}

async function checkView(browser, size, theme) {
  const context = await browser.newContext({
    viewport: SIZES[size], colorScheme: theme, reducedMotion: "reduce",
    hasTouch: size !== "desktop", isMobile: size !== "desktop", bypassCSP: true,
  });
  const page = await context.newPage();
  let tab = "";
  page.on("pageerror", e => failures.push(`${size} ${theme} ${tab}: script error: ${e.message}`));
  await post(page.request, "api/login", { username: "tester", password: "ui-check-password" });

  for (tab of TABS) {
    await page.goto(URL + "#" + tab);
    await page.reload();
    await page.waitForSelector("main *");
    await page.waitForTimeout(500);
    // The dashboard clips sideways overflow, so the page width never grows:
    // look for elements that end past the right edge instead.
    const cut = await page.evaluate(() => {
      const width = document.documentElement.clientWidth;
      const scrolls = e => { for (let p = e.parentElement; p && p !== document.body; p = p.parentElement) if (/auto|scroll/.test(getComputedStyle(p).overflowX)) return true; return false; };
      return [...document.querySelectorAll("body *:not(svg *)")]
        .filter(e => { const r = e.getBoundingClientRect(); return r.width && r.right > width + 1 && getComputedStyle(e).visibility !== "hidden" && !scrolls(e); })
        .map(e => `${e.tagName.toLowerCase()}.${e.getAttribute("class") || ""} by ${Math.round(e.getBoundingClientRect().right - width)}px`);
    });
    if (cut.length) failures.push(`${size} ${theme} ${tab}: ${cut.length} element(s) cut off at the right: ${cut.slice(0, 3).join(", ")}`);
    // And the same inside cards, which also clip their contents.
    const clipped = await page.evaluate(() => [...document.querySelectorAll(".card")]
      .filter(c => c.scrollWidth > c.clientWidth + 1).map(c => `${c.scrollWidth - c.clientWidth}px in "${c.textContent.trim().slice(0, 30)}"`));
    if (clipped.length) failures.push(`${size} ${theme} ${tab}: card content cut off: ${clipped.slice(0, 3).join(", ")}`);
    await page.screenshot({ path: path.join(OUT, `${size}-${theme}-${tab}.png`) });

    if (size === "phone") {
      const small = await page.evaluate(() => [...document.querySelectorAll("button, a[href], select")]
        .filter(e => { const r = e.getBoundingClientRect(); return r.width && getComputedStyle(e).opacity !== "0" && (r.width < 44 || r.height < 44); })
        .map(e => `${e.tagName.toLowerCase()}.${e.className} "${(e.getAttribute("aria-label") || e.textContent).trim().slice(0, 30)}"`));
      small.forEach(s => warnings.add(`${tab}: tap target under 44px: ${s}`));
    }
    await page.addScriptTag({ path: AXE });
    const found = await page.evaluate(() => axe.run(document, { runOnly: ["wcag2a", "wcag2aa"] }));
    found.violations.forEach(v => warnings.add(`${tab} (${theme}): ${v.id}: ${v.help} [${v.nodes.length}]`));
  }
  await context.close();
}

(async () => {
  fs.rmSync(OUT, { recursive: true, force: true });
  fs.mkdirSync(OUT);
  const server = spawn(BIN, ["serve", "--home", path.join(home, "home"), "--port", String(PORT),
    "--tls-port", String(PORT + 1), "--setup-port", String(PORT + 2), "--listen", "127.0.0.1"], { stdio: "ignore" });
  let browser;
  try {
    await waitForServer();
    browser = await chromium.launch();
    const setup = await browser.newContext();
    const store = path.join(home, "store");
    await post(setup.request, "api/setup", { username: "tester", password: "ui-check-password", quota_gb: 1, storage_path: store });
    await setup.close();
    const files = path.join(store, "users", "tester");
    fs.mkdirSync(path.join(files, "documents"), { recursive: true });
    fs.writeFileSync(path.join(files, "a-long-file-name-to-test-narrow-screens-without-spaces.txt"), "hello\n");

    // Each size and theme gets its own browser context, so they can run together.
    await Promise.all(Object.keys(SIZES).flatMap(size => ["light", "dark"].map(theme => checkView(browser, size, theme))));
  } finally {
    if (browser) await browser.close();
    server.kill();
    fs.rmSync(home, { recursive: true, force: true });
  }
  [...warnings].sort().forEach(w => console.log("WARN " + w));
  failures.forEach(f => console.log("FAIL " + f));
  console.log(`${failures.length} failure(s), ${warnings.size} warning(s). Screenshots: ${OUT}`);
  process.exit(failures.length ? 1 : 0);
})().catch(e => { console.error(e); process.exit(1); });
