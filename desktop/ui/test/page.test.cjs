// SPDX-License-Identifier: MPL-2.0

// Run with "node --test desktop/ui/test/". It needs Playwright and its Chromium. With
// PICTURES=<folder>, it also saves how each state looks.
const assert = require("node:assert/strict");
const path = require("node:path");
const { after, before, test } = require("node:test");
const { chromium } = require("playwright");
const { about, serve, states } = require("./server.cjs");

let browser;
before(async () => { browser = await chromium.launch(); });
after(() => browser.close());

// open shows the page. answers has what the bridge says, by name: a value, or a function of
// the arguments.
async function open(t, answers, options = {}) {
  const calls = [];
  const server = await serve((name, args) => {
    calls.push({ name, args });
    const answer = { about, ready: null, ...answers }[name];
    return typeof answer === "function" ? answer(args) : answer;
  });
  const own = `http://127.0.0.1:${server.address().port}`;
  const context = await browser.newContext({ viewport: { width: 860, height: 600 }, ...options });
  const page = await context.newPage();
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
  await page.goto(own);
  await page.waitForFunction(() => document.querySelector("#headline").textContent || document.querySelector("#begin-title").textContent);
  return { page, calls, count: (name) => calls.filter((c) => c.name === name).length };
}

const levels = { ok: "All is well", working: "Working", attention: "Needs attention", stopped: "Not backing up", unknown: "Not known" };

for (const [name, state] of Object.entries(states)) {
  if (["none", "unfinished", "odd"].includes(name)) continue;
  test(`the state ${name}`, async (t) => {
    const { page, calls } = await open(t, { overview: state });
    assert.equal(await page.textContent("#level"), levels[state.level]);
    assert.equal(await page.textContent("h1#headline"), state.headline);
    assert.equal(await page.getAttribute("#symbol", "href"), `#${state.level}`);
    assert.equal(await page.textContent("#announce"), `${levels[state.level]}. ${state.headline}`);
    assert.equal(await page.locator("#folders li").count(), state.folders.length);
    assert.equal(await page.locator("#problems li").count(), state.problems.filter((p) => !p.service).length);
    const text = await page.innerText("main");
    for (const folder of state.folders) {
      assert.ok(text.includes(`Last backup: ${folder.lastBackup}`));
      if (folder.progress) assert.ok(text.includes(folder.progress.done));
    }
    for (const problem of state.problems) assert.ok(text.includes(problem.do), problem.do);
    for (const note of state.notes) assert.ok(text.includes(note));
    if (state.leftOut.length > 0) {
      await page.click("#left-out summary");
      assert.ok((await page.innerText("#left-out")).includes(state.leftOut[0]));
    }
    // What is wrong comes after the folders, and the state before all.
    const order = await page.locator("#state, #folders, #problems").evaluateAll((all) => all.map((e) => e.id));
    assert.deepEqual(order, ["state", "folders", "problems"]);
    assert.ok(calls.findIndex((c) => c.name === "ready") > calls.findIndex((c) => c.name === "overview"));
  });
}

test("the progress of a backup", async (t) => {
  const { page } = await open(t, { overview: states.working });
  const bar = page.getByRole("progressbar", { name: "Backup of Documents" });
  assert.equal(await bar.getAttribute("value"), "25");
  const text = await page.innerText("#folders");
  for (const part of ["Time left: about 3 hours", "Backing up for 1 hour", "Reading 10.0 MB/s"]) assert.ok(text.includes(part), part);
  assert.equal(await page.getByRole("button", { name: "Back up Documents now" }).count(), 0);
});

test("a backup that still counts has no percent", async (t) => {
  const { page } = await open(t, { overview: states.counting });
  assert.equal(await page.getByRole("progressbar").getAttribute("value"), null);
  assert.ok(!(await page.innerText("main")).includes("%"));
});

test("what is wrong with the settings is shown at once", async (t) => {
  const { page } = await open(t, { overview: states.broken });
  assert.ok((await page.innerText("#problems")).includes('unknown setting "folder"'));
});

test("before anything is set up", async (t) => {
  for (const name of ["none", "unfinished"]) {
    const { page } = await open(t, { overview: states[name] });
    assert.equal(await page.locator("#status").isVisible(), false);
    const text = await page.innerText("#begin");
    assert.ok(text.includes(`${states[name].command} ${name === "none" ? "import <file>" : "setup"}`), text);
    assert.ok(text.includes("Terminal"));
  }
});

test("names are text, and never run", async (t) => {
  const { page } = await open(t, { overview: states.odd });
  await page.click("#left-out summary");
  for (const details of await page.locator("#problems summary").all()) await details.click();
  assert.equal(await page.title(), "Rootcellar");
  assert.equal(await page.locator("main img:visible, #status script").count(), 0);
  const names = await page.locator("#folders .where").evaluateAll((all) => all.map((e) => [e.title, e.querySelector(".unseen").textContent, e.querySelector(".seen").textContent]));
  for (const [i, folder] of states.odd.folders.entries()) assert.deepEqual(names[i], [folder.path, folder.path, folder.path]);
  const pictures = await page.locator("#folders .name .end").allTextContents();
  assert.ok(pictures[2].startsWith("👩‍👩‍👧‍👦"), pictures[2]);
  await noneTooWide(page);
});

test("a long path is shortened in the middle", async (t) => {
  const { page } = await open(t, { overview: states.ok }, { viewport: { width: 560, height: 420 } });
  const [start, end] = await page.locator("#folders .where").last().evaluate((e) =>
    [".start", ".end"].map((name) => { const part = e.querySelector(name); return { cut: part.scrollWidth > part.clientWidth, text: part.textContent }; }));
  assert.ok(start.cut && start.text.startsWith("/Users/anna/"));
  assert.deepEqual(end, { cut: false, text: "/Final version" });
});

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

test("text at 200 percent fits in the smallest window", async (t) => {
  for (const name of Object.keys(states)) {
    const { page } = await open(t, { overview: states[name] }, { viewport: { width: 560, height: 420 } });
    await page.evaluate(() => document.documentElement.style.setProperty("--size", "26px"));
    await noneTooWide(page);
  }
});

test("everything can be read, in light and dark", async (t) => {
  for (const colorScheme of ["light", "dark"]) {
    for (const system of ["darwin", "windows", "other"]) {
      for (const name of ["ok", "working", "attention", "stopped", "unknown"]) {
        const { page } = await open(t, { overview: states[name], about: { ...about, system } }, { colorScheme });
        const low = await page.evaluate(() => {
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
            // The accent colour is that of the system, with its own white.
            if (contrast < (e.matches(".symbol, button.main") ? 3 : 4.5)) found.push(`${e.tagName}.${e.className}#${e.id}: ${contrast.toFixed(2)}`);
          }
          return found;
        });
        assert.deepEqual(low, [], `${colorScheme}, ${system}, ${name}`);
      }
    }
  }
});

test("with the keyboard only", async (t) => {
  const { page, calls } = await open(t, { overview: states.attention, backUpNow: null });
  const reached = [];
  for (let i = 0; i < 20; i++) {
    await page.keyboard.press("Tab");
    const at = await page.evaluate(() => {
      const e = document.activeElement;
      if (e === document.body) return "";
      return `${e.ariaLabel ?? e.textContent}${getComputedStyle(e).outlineStyle === "none" ? " without a mark" : ""}`;
    });
    if (at === "" || reached.includes(at) && at !== "Details") break;
    reached.push(at);
  }
  // Chromium stops at a list that scrolls too, which these do not.
  assert.deepEqual(reached, ["Back up all now", "Back up Documents now", "Back up Pictures now", "Details", "Details", "What is not backed up"]);
  await page.locator("#problems summary").first().focus();
  await page.keyboard.press("Enter");
  assert.ok(await page.locator("#problems pre").first().isVisible());
  await page.getByRole("button", { name: "Back up Pictures now" }).focus();
  await page.keyboard.press("Space");
  await page.getByText("has been asked to back up").waitFor();
  assert.deepEqual(calls.find((c) => c.name === "backUpNow").args, { folder: "/Users/anna/Pictures" });
  assert.equal(await page.evaluate(() => document.activeElement.ariaLabel), "Back up Pictures now");
});

test("an update leaves alone what the person does", async (t) => {
  let state = states.attention;
  const { page, count } = await open(t, { overview: () => state }, { clock: true });
  await page.locator("#problems summary").first().click();
  await page.locator("#problems .todo").first().evaluate((e) => getSelection().selectAllChildren(e));
  const selected = await page.evaluate(() => String(getSelection()));
  state = structuredClone(states.attention);
  state.folders[0].lastBackup = "just now";
  state.folders.reverse();
  const before = count("overview");
  await page.clock.runFor(2100);
  await page.getByText("Last backup: just now").waitFor();
  assert.ok(count("overview") > before);
  assert.ok(await page.locator("#problems pre").first().isVisible());
  assert.equal(await page.evaluate(() => String(getSelection())), selected);
  assert.ok(selected.length > 10);
});

test("it asks only while it can be seen", async (t) => {
  const { page, count } = await open(t, { overview: states.ok }, { clock: true });
  const see = (state) => page.evaluate((state) => {
    Object.defineProperty(document, "visibilityState", { value: state, configurable: true });
    document.dispatchEvent(new Event("visibilitychange", { bubbles: true }));
  }, state);
  const settle = () => page.waitForTimeout(200);
  await settle();
  await see("hidden");
  const before = count("overview");
  await page.clock.runFor(20000);
  await settle();
  assert.equal(count("overview"), before);
  await see("visible");
  await settle();
  assert.equal(count("overview"), before + 1);
});

test("a screen reader hears a new state, and not each percent", async (t) => {
  let state = states.working;
  const { page } = await open(t, { overview: () => state }, { clock: true });
  state = { ...states.working, headline: 'Backing up "Documents", 26%' };
  await page.clock.runFor(2100);
  await page.getByRole("heading", { name: "26%" }).waitFor();
  assert.ok((await page.textContent("#announce")).includes("25%"));
  state = states.stopped;
  await page.clock.runFor(2100);
  await page.getByRole("heading", { name: "Backups are stopped" }).waitFor();
  assert.equal(await page.textContent("#announce"), "Not backing up. Backups are stopped");
});

test("no old state is shown when there is no answer", async (t) => {
  let answer = () => states.ok;
  const { page } = await open(t, { overview: () => answer() }, { clock: true });
  answer = () => new Promise(() => {});
  await page.clock.runFor(2100);
  await page.waitForTimeout(200);
  await page.clock.runFor(16000);
  await page.getByRole("heading", { name: "The window gets no answer from Rootcellar" }).waitFor();
  assert.equal(await page.textContent("#level"), "Not known");
  assert.equal(await page.locator("#folders").isVisible(), false);
  answer = () => { throw { code: "other", text: "The disk <b>is</b> gone", do: "Look for it." }; };
  await page.clock.runFor(2100);
  await page.getByRole("heading", { name: "The disk <b>is</b> gone" }).waitFor();
  answer = () => states.ok;
  await page.clock.runFor(2100);
  await page.getByRole("heading", { name: states.ok.headline }).waitFor();
  assert.ok(await page.locator("#folders").isVisible());
});

test("a level that the page does not know is not ok", async (t) => {
  const { page } = await open(t, { overview: { ...states.ok, level: "constructor" } });
  assert.equal(await page.textContent("#level"), "Not known");
});

test("a backup while nothing runs offers Start", async (t) => {
  let state = states.stopped;
  const { page, calls } = await open(t, {
    overview: () => state,
    backUpNow: () => { throw { code: "not-running", text: "Nothing was backed up, as Rootcellar does not run.", do: "Press Start." }; },
    start: () => { state = states.starting; },
  });
  await page.getByRole("button", { name: "Back up all now" }).click();
  const box = page.getByRole("alert");
  await box.getByText("Nothing was backed up").waitFor();
  await box.getByRole("button", { name: "Start" }).click();
  await page.getByRole("heading", { name: "Rootcellar is starting" }).waitFor();
  assert.equal(await box.isVisible(), false);
  assert.deepEqual(calls.filter((c) => c.name === "backUpNow" || c.name === "start").map((c) => c.name), ["backUpNow", "start"]);
});

test("start and start again", async (t) => {
  for (const [name, label, call] of [["stopped", "Start", "start"], ["older", "Start again", "restart"]]) {
    let done;
    const { page, count } = await open(t, { overview: states[name], [call]: () => new Promise((_, fail) => { done = () => fail({ code: "other", text: "macOS said no", do: "" }); }) });
    await page.getByRole("button", { name: label, exact: true }).click();
    const button = page.getByRole("button", { name: "Starting…" });
    await button.waitFor();
    await button.click({ force: true }); // which does nothing more
    done();
    await page.getByText("macOS said no").waitFor();
    assert.equal(count(call), 1);
    assert.ok(await page.getByRole("button", { name: label, exact: true }).isVisible());
  }
});

test("pictures", { skip: !process.env.PICTURES }, async (t) => {
  for (const colorScheme of ["light", "dark"]) {
    for (const name of Object.keys(states)) {
      const { page } = await open(t, { overview: states[name], about: { ...about, system: name === "stopped" ? "windows" : "darwin" } }, { colorScheme });
      await page.screenshot({ path: path.join(process.env.PICTURES, `${name}-${colorScheme}.png`) });
    }
  }
  const { page } = await open(t, { overview: states.attention }, { viewport: { width: 860, height: 900 } });
  await page.evaluate(() => document.documentElement.style.setProperty("--size", "26px"));
  await page.screenshot({ path: path.join(process.env.PICTURES, "attention-200-percent.png") });
});
