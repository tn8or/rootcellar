// SPDX-License-Identifier: MPL-2.0

// What the tests of the page share.
const assert = require("node:assert/strict");
const { after, before } = require("node:test");
const { chromium } = require("playwright");
const { about, serve } = require("./server.cjs");

let browser;
before(async () => { browser = await chromium.launch(); });
after(() => browser.close());

// windowSize is what the page has of the window at first on Windows, where the title bar takes
// more than on a Mac. See windowWidth in window.go. Most tests use less, as on a small screen.
const windowSize = { width: 904, height: 761 };

// open shows the page. answers has what the bridge says, by name: a value, or a function of
// the arguments.
async function open(t, answers, options = {}) {
  const calls = [];
  const server = await serve((name, args) => {
    calls.push({ name, args });
    const answer = { about, ready: null, suggestions: [], ...answers }[name];
    return typeof answer === "function" ? answer(args) : answer;
  });
  const own = `http://127.0.0.1:${server.address().port}`;
  const context = await browser.newContext({ viewport: { width: 860, height: 600 }, ...options });
  const page = await context.newPage();
  page.setDefaultTimeout(10000);
  const wrong = [];
  page.on("pageerror", (error) => wrong.push(String(error)));
  page.on("console", (message) => {
    // The page tries an inline script itself, to see that it is refused.
    if (message.type() === "error" && !/inline script/.test(message.text())) wrong.push(message.text());
  });
  page.on("request", (request) => { if (!request.url().startsWith(`${own}/`)) wrong.push(`asked for ${request.url()}`); });
  t.after(async () => {
    await context.close();
    server.closeAllConnections();
    server.close();
    if (!options.faulty) assert.deepEqual(wrong, []);
  });
  if (options.clock) await page.clock.install();
  if (options.now) await page.clock.setFixedTime(options.now); // the timers go on
  await page.goto(own);
  await page.waitForFunction(() => ["#headline", "#begin-title", "#setup-title"].some((id) => document.querySelector(id).textContent));
  return { page, calls, count: (name) => calls.filter((c) => c.name === name).length };
}

// noneTooWide checks that nothing is wider than the window, or is cut off without a sign.
async function noneTooWide(page) {
  const wide = await page.evaluate(() => {
    const right = document.documentElement.clientWidth;
    const all = Array.from(document.querySelectorAll("main *")).filter((e) => !e.closest(".unseen, .seen, svg") && e.getClientRects().length);
    const main = document.querySelector("main");
    return [main, ...all].filter((e) => e.getBoundingClientRect().right > right + 1 || (e.scrollWidth > e.clientWidth + 1 && getComputedStyle(e).display !== "inline"))
      .map((e) => `${e.tagName}#${e.id}.${e.className}`);
  });
  assert.deepEqual(wide, []);
}

// endIsClear checks that the last of a page can be scrolled out from under the fade above its
// buttons, which stay at the bottom of the window.
async function endIsClear(page) {
  const gap = await page.evaluate(() => {
    const foot = Array.from(document.querySelectorAll("#setup-foot, #edit-foot, #offer-foot, #past-foot")).find((e) => e.getClientRects().length);
    if (!foot) return null;
    const main = document.querySelector("main");
    main.scrollTop = main.scrollHeight;
    const body = foot.parentElement.querySelector("[id$=-body]");
    const end = body.getBoundingClientRect().bottom - parseFloat(getComputedStyle(body).paddingBottom);
    return foot.getBoundingClientRect().top - parseFloat(getComputedStyle(foot, "::before").height) - end;
  });
  assert.ok(gap === null || gap >= 0, `the fade covers ${-gap} px of the end`);
}

// tooPale lists the texts that are hard to read on what is behind them.
const tooPale = (page) => page.evaluate(() => {
  const canvas = document.createElement("canvas").getContext("2d", { willReadFrequently: true });
  const over = (colours) => {
    canvas.clearRect(0, 0, 1, 1);
    for (const colour of colours) { canvas.fillStyle = colour; canvas.fillRect(0, 0, 1, 1); }
    const [r, g, b] = Array.from(canvas.getImageData(0, 0, 1, 1).data, (v) => (v / 255 <= 0.04045 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4));
    return 0.2126 * r + 0.7152 * g + 0.0722 * b;
  };
  const found = [];
  for (const e of document.querySelectorAll("main *")) {
    const hasText = Array.from(e.childNodes).some((n) => n.nodeType === 3 && n.textContent.trim());
    if (!e.getClientRects().length || (!hasText && !e.matches(".symbol"))) continue;
    const behind = [];
    for (let at = e; at; at = at.parentElement) behind.unshift(getComputedStyle(at).backgroundColor);
    const [a, b] = [over(behind), over([...behind, getComputedStyle(e).color])].sort((x, y) => y - x);
    const contrast = (a + 0.05) / (b + 0.05);
    if (contrast < (e.matches(".symbol") ? 3 : 4.5)) found.push(`${e.tagName}.${e.className}#${e.id}: ${contrast.toFixed(2)}`);
  }
  return found;
});

// seen shows or hides the window, as the page is told it.
const seen = (page, state) => page.evaluate((state) => {
  Object.defineProperty(document, "visibilityState", { value: state, configurable: true });
  document.dispatchEvent(new Event("visibilitychange", { bubbles: true }));
}, state);

module.exports = { windowSize, endIsClear, noneTooWide, open, seen, tooPale };
