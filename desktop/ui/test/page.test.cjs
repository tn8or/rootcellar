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
    assert.equal(await page.locator("#problems li").count(), Math.max(0, state.problems.length - 1));
    assert.equal(await page.locator("#lead .trouble").count(), Math.min(1, state.problems.length));
    const text = await page.innerText("main");
    for (const folder of state.folders) {
      assert.ok(text.includes(`Last backup: ${folder.lastBackup}`));
      if (folder.progress) assert.ok(text.includes(folder.progress.done));
    }
    for (const problem of state.problems) assert.ok(text.includes(problem.do), problem.do);
    for (const note of state.notes) assert.ok(text.includes(note.text));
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

test("the first thing to do is right under the headline, and a fault is told once", async (t) => {
  for (const [name, title, todo] of [
    ["rejected", "", "Check that the account on the server"],
    ["overdue", "", "Leave this computer on"],
    ["attention", "The backup storage rejects the login", "Check that the account on the server"],
    ["stopped", "", "Press Start"],
    ["broken", "", "The message tells what to correct"],
  ]) {
    const { page } = await open(t, { overview: states[name] });
    const lead = (await page.innerText("#lead")).split("\n").filter(Boolean);
    assert.ok(lead[title ? 1 : 0].includes(todo), `${name}: ${lead}`);
    if (title) assert.equal(lead[0], title);
    const [headline, next] = await page.locator("#headline, #lead").evaluateAll((all) => all.map((e) => e.getBoundingClientRect()));
    assert.ok(next.top - headline.bottom < 20 && next.left === headline.left, name);
    const text = (await page.locator("main").innerText()).replaceAll(/\/Users\/anna\//g, "");
    for (const problem of states[name].problems) {
      const told = problem.title.replace("/Users/anna/", "");
      assert.equal(text.split(told).length - 1, 1, `${name}: ${told}`);
    }
  }
});

test("where nothing can be backed up, no button offers it", async (t) => {
  for (const name of ["stopped", "broken"]) {
    const { page } = await open(t, { overview: states[name] });
    assert.equal(await page.getByRole("button", { name: /Back up/ }).count(), 0);
  }
});

test("the button of a folder is quiet until the folder is pointed at", async (t) => {
  const { page } = await open(t, { overview: states.ok });
  const row = page.locator("#folders li").first();
  const edge = () => row.locator("button").evaluate((e) => getComputedStyle(e).borderTopColor);
  const none = "rgba(0, 0, 0, 0)";
  assert.equal(await edge(), none);
  await row.hover();
  assert.notEqual(await edge(), none);
  await page.mouse.move(0, 0);
  assert.equal(await edge(), none);
  await row.locator("button").focus();
  assert.notEqual(await edge(), none);
});

test("lists and the page itself are known to a screen reader", async (t) => {
  const { page } = await open(t, { overview: states.attention });
  await page.click("#left-out summary");
  // WebKit forgets that it is a list when it has no marks.
  assert.deepEqual(await page.locator("main ul:visible").evaluateAll((all) => all.map((e) => e.getAttribute("role"))), ["list", "list", "list", "list"]);
  const main = page.getByRole("main", { name: "How your backups are" });
  await main.focus();
  assert.equal(await main.evaluate((e) => e === document.activeElement), true);
});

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
  assert.ok((await page.innerText("#lead")).includes('unknown setting "folder"'));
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
  for (const details of await page.locator("#lead summary, #problems summary").all()) await details.click();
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
  assert.deepEqual(reached, ["Details", "Back up all now", "Back up Documents now", "Back up Pictures now", "Details", "What is not backed up"]);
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
  await page.locator("#lead summary").click();
  await page.locator("#lead .todo").evaluate((e) => getSelection().selectAllChildren(e));
  const selected = await page.evaluate(() => String(getSelection()));
  state = structuredClone(states.attention);
  state.folders[0].lastBackup = "just now";
  state.folders.reverse();
  const before = count("overview");
  await page.clock.runFor(2100);
  await page.getByText("Last backup: just now").waitFor();
  assert.ok(count("overview") > before);
  assert.ok(await page.locator("#problems pre").first().isVisible());
  assert.ok(await page.locator("#lead pre").isVisible());
  assert.equal(await page.evaluate(() => String(getSelection())), selected);
  assert.ok(selected.length > 10);
});

// seen shows or hides the window, as the page is told it.
const seen = (page, state) => page.evaluate((state) => {
  Object.defineProperty(document, "visibilityState", { value: state, configurable: true });
  document.dispatchEvent(new Event("visibilitychange", { bubbles: true }));
}, state);

test("an old answer is not shown when the window is opened again", async (t) => {
  let answer = () => states.ok;
  const { page } = await open(t, { overview: () => answer() }, { clock: true });
  const level = () => page.textContent("#level");
  await seen(page, "hidden");
  await page.clock.runFor(5000);
  answer = () => new Promise(() => {});
  await seen(page, "visible");
  assert.equal(await level(), "All is well"); // which is new enough
  await seen(page, "hidden");
  await page.clock.setSystemTime(await page.evaluate(() => Date.now() + 8 * 3600 * 1000));
  const heard = await page.textContent("#announce");
  await seen(page, "visible");
  assert.equal(await level(), "Not known");
  assert.equal(await page.textContent("#headline"), "Looking at your backups…");
  assert.equal(await page.locator("#folders").isVisible(), false);
  assert.equal(await page.getByRole("button", { name: /Back up/ }).count(), 0);
  assert.equal(await page.textContent("#announce"), heard); // it lasts for a moment
});

test("an old answer is not shown after the computer has slept", async (t) => {
  let answer = () => states.ok;
  const { page } = await open(t, { overview: () => answer() }, { clock: true });
  let old;
  answer = () => new Promise((done) => { old = () => done(states.ok); });
  await page.clock.runFor(2100);
  await page.waitForTimeout(200);
  assert.equal(await page.textContent("#level"), "All is well");
  // Timers stand still meanwhile, and the clock does not.
  await page.clock.setSystemTime(await page.evaluate(() => Date.now() + 8 * 3600 * 1000));
  await page.clock.runFor(1100);
  assert.equal(await page.textContent("#level"), "Not known");
  answer = () => states.stopped;
  old?.(); // what was asked before the sleep
  await page.waitForTimeout(200);
  assert.notEqual(await page.textContent("#level"), "All is well");
  await page.clock.runFor(2100);
  await page.getByRole("heading", { name: "Backups are stopped" }).waitFor();
});

test("it asks only while it can be seen", async (t) => {
  const { page, count } = await open(t, { overview: states.ok }, { clock: true });
  const see = (state) => seen(page, state);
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

test("a screen reader hears a new problem, and the welcome page", async (t) => {
  let state = states.rejected;
  const { page } = await open(t, { overview: () => state }, { clock: true });
  const heard = async (next) => {
    state = next;
    await page.clock.runFor(2100);
    await page.waitForTimeout(200);
    return page.textContent("#announce");
  };
  assert.equal(await heard(states.attention), "Needs attention. 3 problems need attention. " +
    'Some files in the folder "Documents" cannot be read. The folder "Pictures" has not been backed up for too long');
  const other = structuredClone(states.attention);
  other.problems[0] = { ...other.problems[0], code: "target-full", title: "The backup storage is full" };
  assert.equal(await heard(other), "Needs attention. 3 problems need attention. The backup storage is full");
  other.problems[0].since = "another time";
  await page.evaluate(() => { document.querySelector("#announce").textContent = "nothing new"; });
  assert.equal(await heard(other), "nothing new");
  assert.equal(await heard(states.none), "Welcome to Rootcellar");
  assert.equal(await heard(states.unfinished), "The setup is not finished");
  assert.equal(await heard(states.ok), `All is well. ${states.ok.headline}`);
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
  let state = states.ok; // as it was a moment ago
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
