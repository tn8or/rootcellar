// SPDX-License-Identifier: MPL-2.0

// Run with "node --test desktop/ui/test/*.test.cjs". It needs Playwright and its Chromium. With
// PICTURES=<folder>, it also saves how each state looks.
const assert = require("node:assert/strict");
const path = require("node:path");
const { test } = require("node:test");
const { windowSize, noneTooWide, open, seen, tooPale } = require("./helper.cjs");
const { about, states } = require("./server.cjs");

const levels = { ok: "All is well", working: "Working", attention: "Needs attention", stopped: "Stopped", unknown: "Unknown" };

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

test("the button of a folder looks like the others, also when nothing points at it", async (t) => {
  const { page } = await open(t, { overview: states.ok });
  const edge = (button) => button.evaluate((e) => getComputedStyle(e).borderTopColor);
  await page.mouse.move(0, 0);
  const others = await edge(page.locator("#all"));
  assert.notEqual(others, "rgba(0, 0, 0, 0)");
  assert.equal(await edge(page.locator("#folders li button").first()), others);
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
  for (const part of ["Time left: about 3 hours", "Backing up for 1 hour", "Reading 10.0 MB/s", "Network: 9.8 MB/s over 5 connections"]) assert.ok(text.includes(part), part);
  assert.equal(await page.getByRole("button", { name: "Back up Documents now" }).count(), 0);
  // Only one backup runs at a time.
  const next = (await page.locator("#folders li").nth(1).innerText()).replace(/\s+/g, " ");
  for (const part of ["goes on with what is left", "Waiting for its turn. Running now: Documents"]) assert.ok(next.includes(part), next);
});

test("a backup that waits for power", async (t) => {
  const [first, ...others] = states.ok.folders;
  const folder = { ...first, next: "", noPower: true, cutOff: true };
  const { page } = await open(t, { overview: { ...states.ok, folders: [folder, ...others] } });
  const text = (await page.locator("#folders li").nth(0).innerText()).replace(/\s+/g, " ");
  for (const part of ["Waiting until this computer is plugged in", "goes on with what is left"]) assert.ok(text.includes(part), text);
  assert.ok(await page.getByRole("button", { name: "Back up Documents now" }).isVisible());
  if (process.env.PICTURES) await page.screenshot({ path: `${process.env.PICTURES}/no-power.png` });
});

test("two folders, a backup that runs and what was saved can be seen without scrolling", async (t) => {
  const { page } = await open(t, { overview: states.working }, { viewport: windowSize });
  // As much as the longest notice on this page takes.
  await page.evaluate(() => document.querySelector("#folders").before(Object.assign(document.createElement("p"), { style: "height: 42px; margin: 0 0 24px" })));
  const { all, seen } = await page.evaluate(() => {
    const main = document.querySelector("main");
    return { all: main.scrollHeight, seen: main.clientHeight };
  });
  assert.ok(all <= seen, `${all} px in a window with ${seen} px`);
});

test("the Photos library has a name and how many are backed up, and no path", async (t) => {
  const { page, calls } = await open(t, { overview: states.photos, backUpNow: null });
  const row = page.locator("#folders li").nth(1);
  assert.equal(await row.locator("h3 .unseen").textContent(), "Photos library");
  const text = await row.innerText();
  for (const line of states.photos.folders[1].photos) assert.ok(text.includes(line), line);
  assert.ok(await row.locator(".where").isHidden());
  assert.ok(await page.locator("#lead .where").isHidden());
  assert.ok(await page.locator("#folders li").first().locator(".photos").isHidden());
  assert.ok(await page.locator("#folders li").first().locator(".where").isVisible());
  await page.getByRole("button", { name: "Back up Photos library now" }).click();
  assert.deepEqual(calls.find((c) => c.name === "backUpNow").args, { folder: "photos" });
});

test("the licences of what others made can be read", async (t) => {
  const text = `<b>MIT</b>\n${"A long line. ".repeat(40)}\n`.repeat(40);
  const { page } = await open(t, { overview: states.ok, licences: text });
  await page.getByRole("button", { name: "Licences" }).click();
  const box = page.getByRole("dialog", { name: "Licences" });
  await box.waitFor();
  assert.equal(await page.textContent("#licences-text"), text);
  assert.equal(await page.evaluate(() => document.activeElement.id), "licences-text"); // so that the keys scroll it
  await noneTooWide(page);
  const place = await box.boundingBox();
  assert.ok(place.y >= 0 && place.y + place.height <= 600);
  if (process.env.PICTURES) await page.screenshot({ path: path.join(process.env.PICTURES, "licences.png") });
  await page.keyboard.press("Escape");
  assert.ok(await box.isHidden());
  assert.equal(await page.evaluate(() => document.activeElement.id), "licences-open");
});

test("the link to the website is opened by Go, and the window stays where it is", async (t) => {
  const { page, count } = await open(t, { overview: states.ok, website: null });
  const own = page.url();
  await page.getByRole("link", { name: "rootcellar.dk" }).click();
  await page.waitForTimeout(100);
  assert.equal(count("website"), 1);
  assert.equal(page.url(), own);
  await noneTooWide(page);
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
    assert.ok(await page.getByRole("button", { name: "Use a setup file" }).isVisible());
    assert.ok(await page.getByRole("button", { name: name === "none" ? "Set up this computer…" : "Continue the setup…" }).isVisible());
    await page.locator("#by-hand summary").click();
    const text = await page.innerText("#begin");
    assert.ok(text.includes(`${states[name].command} setup`), text);
    assert.ok(text.includes("Terminal"));
  }
});

test("names are text, and never run", async (t) => {
  const { page } = await open(t, { overview: states.odd });
  await page.click("#left-out summary");
  for (const details of await page.locator("#lead summary:visible, #problems summary:visible").all()) await details.click();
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
        assert.deepEqual(await tooPale(page), [], `${colorScheme}, ${system}, ${name}`);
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
  assert.deepEqual(reached, ["Status", "Details", "Back up all now", "Restore files…", "Backup settings…", "Back up Documents now", "Back up Pictures now", "Show the files", "Excluded from backup", "Licences", "rootcellar.dk"]);
  await page.locator("#lead summary").focus();
  await page.keyboard.press("Enter");
  assert.ok(await page.locator("#lead pre").isVisible());
  await page.getByRole("button", { name: "Back up Pictures now" }).focus();
  await page.keyboard.press("Space");
  await page.getByText("has been asked to back up").waitFor();
  assert.deepEqual(calls.find((c) => c.name === "backUpNow").args, { folder: "/Users/anna/Pictures" });
  assert.equal(await page.evaluate(() => document.activeElement.ariaLabel), "Back up Pictures now");
});

test("an update leaves alone what the person does", async (t) => {
  let state = states.attention;
  const { page, count } = await open(t, { overview: () => state }, { clock: true });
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
  assert.ok(await page.locator("#lead pre").isVisible());
  assert.equal(await page.evaluate(() => String(getSelection())), selected);
  assert.ok(selected.length > 10);
});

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
  assert.equal(await level(), "Unknown");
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
  assert.equal(await page.textContent("#level"), "Unknown");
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
  assert.equal(await page.textContent("#announce"), "Stopped. Backups are stopped");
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
  assert.equal(await page.textContent("#level"), "Unknown");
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
  assert.equal(await page.textContent("#level"), "Unknown");
});

test("a backup while nothing runs offers Start", async (t) => {
  let state = states.ok; // as it was a moment ago
  const { page, calls } = await open(t, {
    overview: () => state,
    backUpNow: () => { throw { code: "not-running", text: "Nothing was backed up, as Rootcellar is stopped.", do: "Press Start." }; },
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
  for (const [name, label, call] of [["stopped", "Start", "start"], ["older", "Restart", "restart"]]) {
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

test("each problem that the window can solve has its button", async (t) => {
  const { page, calls } = await open(t, { overview: states.several, restart: null });
  await page.getByRole("button", { name: "Restart", exact: true }).waitFor();
  assert.equal(await page.getByRole("button", { name: "Restart", exact: true }).count(), 1); // once, at the top
  const second = page.locator("#problems .trouble, #lead .trouble", { has: page.getByText("An older version of Rootcellar makes your backups") });
  await second.getByRole("button", { name: "Update…" }).click();
  await page.getByRole("heading", { name: "Update Rootcellar" }).waitFor();
  assert.ok(!calls.some((c) => c.name === "restart"));
});

test("pictures", { skip: !process.env.PICTURES }, async (t) => {
  for (const colorScheme of ["light", "dark"]) {
    for (const name of Object.keys(states)) {
      const { page } = await open(t, { overview: states[name], about: { ...about, system: name === "stopped" ? "windows" : "darwin" } }, { colorScheme, viewport: windowSize });
      await page.screenshot({ path: path.join(process.env.PICTURES, `${name}-${colorScheme}.png`) });
    }
  }
  const { page } = await open(t, { overview: states.attention }, { viewport: { width: 860, height: 900 } });
  await page.evaluate(() => document.documentElement.style.setProperty("--size", "26px"));
  await page.screenshot({ path: path.join(process.env.PICTURES, "attention-200-percent.png") });
});
