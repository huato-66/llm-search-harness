// Playwright scrape service for llm-search-harness (browserless-compatible /scrape on port 3001).
// Runs without Docker: uses local playwright-core + local Node.js / Google Chrome.
// Requests are serialized (launching a fresh browser per request). Supports Shadow DOM
// expansion and maxHtmlChars truncation.
// Waits for networkidle after navigation so XHR/SPA results finish rendering
// (domcontentloaded alone returns empty shells on SPA search pages).
// Uses locale "en-US" by default + a single reload retry on bot-challenge detection.
//
// Environment variables (populated in services.env by install.sh):
//   PORT                         - default 3001
//   PLAYWRIGHT_CORE_PATH         - path to playwright-core/index.mjs (auto-resolved if unset)
//   PLAYWRIGHT_CHROME_EXECUTABLE - absolute path to Chrome/Chromium binary (overrides channel)
//   PLAYWRIGHT_BROWSER_CHANNEL   - default "chromium" (full binary avoids headless-shell bot walls)
//   PLAYWRIGHT_USER_AGENT        - custom User-Agent string
//   SCRAPE_LOCALE                - default "en-US"
//   SCRAPE_NETWORKIDLE_MS        - default 8000 (0 disables networkidle wait)
import http from "node:http";
import { pathToFileURL } from "node:url";
import { existsSync } from "node:fs";
import { dirname, join } from "node:path";

const HERE = dirname(decodeURIComponent(new URL(import.meta.url).pathname));

// Resolution order: env -> local node_modules -> ~/.local/share/llm-search-harness
function resolveCore() {
  const candidates = [
    process.env.PLAYWRIGHT_CORE_PATH,
    join(HERE, "node_modules", "playwright-core", "index.mjs"),
    process.env.HOME ? join(process.env.HOME, ".local/share/llm-search-harness/node_modules/playwright-core/index.mjs") : null,
  ].filter(Boolean);
  for (const c of candidates) if (existsSync(c)) return c;
  return candidates[0];
}

const CORE_PATH = resolveCore();
const EXECUTABLE_PATH = process.env.PLAYWRIGHT_CHROME_EXECUTABLE || "";
const CHANNEL = process.env.PLAYWRIGHT_BROWSER_CHANNEL || "chromium";
const USER_AGENT = process.env.PLAYWRIGHT_USER_AGENT
  || "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/153.0.0.0 Safari/537.36";
// Default locale: en-US. Non-English system locales can trigger bot-challenge interstitials
// more frequently in headless mode.
const LOCALE = process.env.SCRAPE_LOCALE || "en-US";
const PORT = Number(process.env.PORT || 3001);

// Serialization chain (concurrent requests execute sequentially)
let chain = Promise.resolve();

// Inline shadow roots into the serialized HTML so downstream parsers can inspect shadow content.
const EXPAND_SHADOW = `(() => {
  const walk = (node) => {
    const kids = node instanceof Document ? node.childNodes : node.shadowRoot ? node.shadowRoot.childNodes : node.childNodes;
    if (node.shadowRoot) {
      const frag = Array.from(node.shadowRoot.childNodes).map(serialize).join("");
      node.setAttribute("data-shadow-expanded", frag);
    }
    for (const c of (node.shadowRoot ? node.shadowRoot.childNodes : [])) walk(c);
    for (const c of node.childNodes) { if (c.nodeType === 1) walk(c); }
  };
  const serialize = (n) => {
    if (n.nodeType === 3) return n.textContent;
    if (n.nodeType !== 1) return "";
    const tag = n.tagName.toLowerCase();
    const attrs = Array.from(n.attributes).map(a => " " + a.name + '="' + a.value + '"').join("");
    const inner = n.shadowRoot
      ? Array.from(n.shadowRoot.childNodes).map(serialize).join("")
      : Array.from(n.childNodes).map(serialize).join("");
    const voidTags = new Set(["area","base","br","col","embed","hr","img","input","link","meta","param","source","track","wbr"]);
    if (voidTags.has(tag)) return "<" + tag + attrs + ">";
    return "<" + tag + attrs + ">" + inner + "</" + tag + ">";
  };
  walk(document);
  return serialize(document.documentElement);
})()`;

// Extract main text: strip chrome (scripts/styles/nav/footer/forms) and pick the densest main container.
const MAIN_TEXT = `(() => {
  const kill = "script,style,noscript,header,footer,nav,aside,form";
  document.querySelectorAll(kill).forEach(n => n.remove());
  const cands = Array.from(document.querySelectorAll("main,article,[role=main],body"));
  let best = null, bestLen = -1;
  for (const c of cands) { const L = (c.innerText || "").length; if (L > bestLen) { bestLen = L; best = c; } }
  return best ? (best.innerText || "") : "";
})()`;

async function scrape({ url, timeout = 15000, waitForSelector, maxHtmlChars, userAgent, networkIdleMs, locale }) {
  const { chromium } = await import(pathToFileURL(CORE_PATH).href);
  let browser;
  try {
    // channel:"chromium" uses the full Chrome binary (new headless) to avoid headless-shell bot walls.
    // If PLAYWRIGHT_CHROME_EXECUTABLE is set, executablePath takes precedence over channel.
    const launchOpts = EXECUTABLE_PATH
      ? { executablePath: EXECUTABLE_PATH, headless: true }
      : { channel: CHANNEL, headless: true };
    browser = await chromium.launch({ ...launchOpts,
      args: ["--disable-blink-features=AutomationControlled"] });
    const ctx = await browser.newContext({ userAgent: userAgent || USER_AGENT, locale: locale || LOCALE });
    const page = await ctx.newPage();
    await page.goto(url, { waitUntil: "domcontentloaded", timeout });
    // Wait for XHR/SPA rendering to settle; gracefully fall back if the page never reaches networkidle.
    // Client timeout (30s) > goto (15s) + networkidle (8s).
    const nidle = typeof networkIdleMs === "number" ? networkIdleMs
      : Number(process.env.SCRAPE_NETWORKIDLE_MS || 8000);
    const waitIdle = async (budget) => {
      if (nidle <= 0) return;
      try { await page.waitForLoadState("networkidle", { timeout: Math.min(budget, timeout) }); }
      catch { /* proceed with current DOM if networkidle times out */ }
    };
    if (waitForSelector) {
      await page.waitForSelector(waitForSelector, { timeout });
    } else {
      await waitIdle(nidle);
      // Bot-challenge detection -> single reload retry.
      // Short body text + captcha/challenge markers indicate a challenge interstitial.
      const challenge = await page.evaluate(() => {
        try {
          const t = (document.body && document.body.innerText) || "";
          const rec = !!document.querySelector(
            'iframe[title*="reCAPTCHA"], .g-recaptcha, .h-captcha, iframe[src*="turnstile"], iframe[src*="captcha"]');
          return t.length < 600 && (rec || /prove your humanity|complete the challenge|are you a human|verify you are human/i.test(t));
        } catch { return false; }
      }).catch(() => false);
      if (challenge) {
        await page.reload({ waitUntil: "domcontentloaded", timeout: 10000 }).catch(() => {});
        await waitIdle(Math.min(nidle, 5000));
      }
    }
    let html = await page.evaluate(EXPAND_SHADOW);
    if (maxHtmlChars && html.length > maxHtmlChars) html = html.slice(0, maxHtmlChars);
    // Downstream fetchViaPlaywright expects content/mainContent.
    const content = await page.evaluate(MAIN_TEXT);
    return { success: true, html, content, mainContent: content };
  } catch (e) {
    return { success: false, msg: String(e && e.message ? e.message : e) };
  } finally {
    if (browser) await browser.close().catch(() => {});
  }
}

function readBody(req) {
  return new Promise((resolve) => {
    let body = "";
    req.on("data", (c) => { body += c; if (body.length > 4e6) req.destroy(); });
    req.on("end", () => resolve(body));
  });
}

const server = http.createServer((req, res) => {
  if (req.method === "GET") { res.writeHead(200, { "Content-Type": "text/plain" }); res.end("ok\n"); return; }
  const run = async () => {
    const t0 = Date.now();
    const body = await readBody(req);
    let p = {};
    try { p = JSON.parse(body); } catch { /* empty body -> defaults */ }
    if (!p.url) {
      console.error(`POST ${req.method} -> 400 (url required)`);
      res.writeHead(400, { "Content-Type": "application/json" }); res.end(JSON.stringify({ success: false, msg: "url required" })); return;
    }
    const result = await scrape(p);
    const status = result.success ? `content=${(result.content || "").length}chars` : `FAIL ${result.msg}`;
    console.error(`POST /scrape url=${p.url} -> ${status} (${Date.now() - t0}ms)`);
    res.writeHead(200, { "Content-Type": "application/json" });
    res.end(JSON.stringify(result));
  };
  chain = chain.then(run).catch((e) => console.error("queue error:", e));
});

server.listen(PORT, "127.0.0.1", () => {
  console.error(`scrape-server listening on 127.0.0.1:${PORT}`);
  console.error(`  core: ${CORE_PATH}`);
  console.error(`  browser: ${EXECUTABLE_PATH ? EXECUTABLE_PATH : `channel:${CHANNEL}`}`);
});
