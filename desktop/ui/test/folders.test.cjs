// SPDX-License-Identifier: MPL-2.0

// The page about folders and exclude rules. See page.test.cjs for how to run it.
const assert = require("node:assert/strict");
const path = require("node:path");
const { test } = require("node:test");
const { noneTooWide, open, tooPale } = require("./helper.cjs");
const { about, folders, states } = require("./server.cjs");

const good = (more = {}) => ({
  overview: states.ok, folders: folders.settings, pickFolder: folders.picked, pickRule: folders.rule,
  checkRule: ({ rule }) => ({ rule: rule.trim(), about: "" }), saveFolders: { state: "used" }, ...more,
});
const fail = (code, text, what = "") => () => { throw { code, text, do: what }; };
const button = (page, name) => page.getByRole("button", { name, exact: true });
const has = async (page, text) => page.getByText(text).first().waitFor();
const focused = (page) => page.evaluate(() => document.activeElement.ariaLabel || document.activeElement.textContent);
const heard = (page) => page.evaluate(() => document.querySelector("#announce").textContent);
const row = (page, n) => page.locator("#edit-folders > li").nth(n);
const nothing = { add: [], remove: [], every: {}, exclude: { add: [], remove: [] }, excludeIn: {}, cloudFiles: null };

async function start(t, answers, options) {
  const opened = await open(t, good(answers), options);
  await opened.page.locator("#change").click();
  await opened.page.locator("#edit-folders, #edit-answer:visible").first().waitFor();
  return { ...opened, saved: () => opened.calls.find((c) => c.name === "saveFolders")?.args };
}

test("shows what is backed up and all rules", async (t) => {
  const { page } = await start(t);
  assert.equal(await focused(page), "What is backed up");
  assert.ok(await page.locator("#status").isHidden());
  assert.match(await row(page, 0).innerText(), /Documents[^]*\/Users\/anna\/Documents/);
  assert.match(await row(page, 1).innerText(), /Not on this computer now/);
  assert.equal(await page.getByLabel("How often Documents is backed up").inputValue(), "4h");
  // A value that is not among the choices is kept and shown as it is.
  const often = page.getByLabel("How often Pictures is backed up");
  assert.equal(await often.inputValue(), "36h");
  assert.deepEqual(await often.locator("option").allInnerTexts(), ["Every 36 hours", "Every hour", "Every 4 hours", "Every day", "Every week"]);
  const text = await page.textContent("#edit-body");
  for (const { rule } of [...folders.settings.rules, ...folders.settings.folders[0].rules]) assert.ok(text.includes(rule), rule);
  await page.getByText("Caches. Programs fill them again. (2 suggested)").click();
  assert.ok(await button(page, "Remove GPUCache").isVisible());
  // Its own files are shown, and there is no way to remove them.
  assert.ok((await page.locator(".always").textContent()).includes(folders.settings.ownFiles));
  assert.equal(await page.locator("section", { has: page.locator(".always") }).getByRole("button").count(), 0);
});

test("without changes, nothing is saved or asked", async (t) => {
  for (const name of ["Save", "Cancel"]) {
    const { page, count } = await start(t);
    await button(page, name).click();
    await page.locator("#headline").waitFor();
    assert.equal(count("saveFolders"), 0);
    assert.ok(await page.locator("#edit").isHidden());
  }
});

test("saves only what was changed", async (t) => {
  const { page, saved } = await start(t);
  await page.getByLabel("How often Pictures is backed up").selectOption("24h");
  await button(page, "Remove ~/Downloads").click();
  await button(page, "Leave out a folder…").last().click();
  await button(page, "Remove ~/Movies").waitFor();
  await page.getByText("Left out only in this folder: 1").click();
  await button(page, "Remove *.iso").click();
  await page.getByText("Left out only in this folder: nothing yet").first().waitFor();
  await page.getByRole("switch", { name: "Back them up too" }).check();
  await button(page, "Save").click();
  await has(page, "Your changes are saved, and Rootcellar uses them.");
  assert.deepEqual(saved(), { version: "5f2c", use: true, change: { ...nothing, every: { "~/Pictures": "24h" },
    exclude: { add: ["~/Movies"], remove: ["~/Downloads"] }, excludeIn: { "~/Documents": { add: [], remove: ["*.iso"] } }, cloudFiles: true } });
});

test("a change that is taken back is none", async (t) => {
  const { page, count } = await start(t);
  const often = page.getByLabel("How often Pictures is backed up");
  await often.selectOption("1h");
  await often.selectOption("36h");
  await button(page, "Remove Pictures").click();
  await button(page, "Keep Pictures").click();
  await button(page, "Save").click();
  await page.locator("#headline").waitFor();
  assert.equal(count("saveFolders"), 0);
});

test("adds a folder that the person chooses", async (t) => {
  const { page, calls, saved } = await start(t);
  await button(page, "Add a folder…").click();
  await has(page, "It is in \"~/Documents\", which is backed up already");
  assert.deepEqual(calls.find((c) => c.name === "pickFolder").args, { there: ["~/Documents", "~/Pictures"] });
  assert.equal(await focused(page), "How often Work is backed up");
  assert.match(await heard(page), /Work was added.*backed up already/);
  assert.match(await row(page, 2).innerText(), /New/);
  await button(page, "Save").click();
  await has(page, "Your changes are saved");
  assert.deepEqual(saved().change, { ...nothing, add: [{ path: "~/Documents/Work", every: "24h", exclude: [] }] });
});

test("nothing is added when the dialog is closed or refuses", async (t) => {
  let answer = () => null;
  const { page } = await start(t, { pickFolder: () => answer() });
  await button(page, "Add a folder…").click();
  await page.locator("#edit-work").waitFor({ state: "hidden" });
  assert.equal(await page.locator("#edit-folders > li").count(), 2);
  answer = fail("there", "\"~/Documents\" is on the list already.");
  await button(page, "Add a folder…").click();
  await page.getByRole("alert").filter({ hasText: "is on the list already" }).waitFor();
  assert.equal(await page.locator("#edit-folders > li").count(), 2);
});

test("removing a folder tells what becomes of its backups", async (t) => {
  const { page, saved } = await start(t);
  await button(page, "Remove Pictures").click();
  const text = await row(page, 1).innerText();
  for (const part of ["no new backups", "are kept", "30 days", "at least 12 months", "until somebody deletes them"]) assert.ok(text.includes(part), part);
  assert.equal(await focused(page), "Keep Pictures");
  assert.match(await heard(page), /backups that it has are kept/);
  // One must be left.
  await button(page, "Remove Documents").click();
  await has(page, "At least one folder must be backed up.");
  await button(page, "Save").click();
  await has(page, "Your changes are saved");
  assert.deepEqual(saved().change, { ...nothing, remove: ["~/Pictures"] });
});

test("a removed folder that is chosen again is the one that was there", async (t) => {
  const settings = structuredClone(folders.settings);
  settings.folders[1].path = "/Users/anna/Pictures"; // not as the app would write it
  const { page, count } = await start(t, { folders: settings, pickFolder: { path: "~/Pictures", full: "/Users/anna/Pictures", notes: [] } });
  await button(page, "Remove Pictures").click();
  await button(page, "Add a folder…").click();
  await button(page, "Remove Pictures").waitFor();
  assert.equal(await page.locator("#edit-folders > li").count(), 2);
  await button(page, "Save").click();
  await page.locator("#headline").waitFor();
  assert.equal(count("saveFolders"), 0);
});

test("a removed folder within another one is still backed up", async (t) => {
  const settings = structuredClone(folders.settings);
  settings.folders.push({ path: "~/Documents/Work", full: "/Users/anna/Documents/Work", every: "1h", everyText: "1 hour", rules: [], missing: false });
  const { page } = await start(t, { folders: settings });
  await button(page, "Remove Work").click();
  await has(page, "but still as a part of ~/Documents.");
});

test("a typed rule is checked, and also added by Save", async (t) => {
  let answer = fail("bad-rule", "The rule cannot be used.");
  const { page, saved } = await start(t, { checkRule: (args) => answer(args) });
  const field = page.getByRole("textbox", { name: "Or type a rule. Left out in all folders" });
  await field.fill("[");
  await field.press("Enter");
  await has(page, "The rule cannot be used.");
  assert.equal(await field.inputValue(), "[");
  await button(page, "Save").click();
  await has(page, "The rule cannot be used.");
  assert.equal(saved(), undefined);
  answer = ({ rule }) => ({ rule, about: "" });
  await field.fill("*.tmp");
  await field.press("Enter");
  await has(page, "*.tmp is on the list already.");
  await field.fill("*.bak");
  await button(page, "Save").click();
  await has(page, "Your changes are saved");
  assert.deepEqual(saved().change.exclude, { add: ["*.bak"], remove: [] });
});

test("asks before a backup is stopped", async (t) => {
  for (const [name, use, state, text] of [["Save and start again", true, "used", "Rootcellar uses them"], ["Save, and use it later", false, "later", "Press Start again when the backup is done"]]) {
    const { page, saved } = await start(t, { overview: states.working, saveFolders: { state } });
    await button(page, "Remove *.tmp").click();
    await button(page, "Save").click();
    const dialog = page.getByRole("dialog", { name: "A backup runs now" });
    await dialog.waitFor();
    await dialog.press("Escape");
    await dialog.waitFor({ state: "hidden" });
    assert.equal(saved(), undefined);
    await button(page, "Save").click();
    await button(page, name).click();
    await has(page, text);
    assert.equal(saved().use, use);
  }
});

test("saves nothing if it is not known whether a backup runs", async (t) => {
  let asked = null;
  const { page, saved } = await start(t, { overview: () => (asked ? asked() : states.working) });
  await button(page, "Remove *.tmp").click();
  asked = fail("other", "The state cannot be read.", "Try again.");
  await button(page, "Save").click();
  await page.getByRole("alert").filter({ hasText: "The state cannot be read." }).waitFor();
  assert.equal(saved(), undefined);
});

test("a failure is seen, and the changes stay", async (t) => {
  const { page, count } = await start(t, { saveFolders: fail("changed", "The settings were changed somewhere else.", "Open the page again.") });
  await button(page, "Remove *.tmp").click();
  await button(page, "Save").click();
  await page.getByRole("alert").filter({ hasText: "changed somewhere else" }).waitFor();
  assert.equal(await button(page, "Remove *.tmp").count(), 0);
  await button(page, "Open again without my changes").click();
  await button(page, "Remove *.tmp").waitFor();
  assert.equal(count("folders"), 2);
});

test("a failure to start again is told as that", async (t) => {
  for (const code of ["not-started", "not-used", "not-resumed"]) {
    const { page } = await start(t, { saveFolders: fail(code, "Your changes are saved, but Rootcellar did not start again.", "Press Start.") });
    await button(page, "Remove *.tmp").click();
    await button(page, "Save").click();
    await page.locator("#answer").filter({ hasText: "did not start again. Press Start." }).waitFor();
    assert.equal(await page.locator("#answer").getAttribute("data-good"), "false");
    assert.equal(await page.locator("#answer-start").isVisible(), code === "not-started");
  }
});

test("saved for a program that does not run", async (t) => {
  for (const [state, text] of [["waits", "Rootcellar does not run now."], ["window", "Rootcellar runs in a window."]]) {
    const { page } = await start(t, { saveFolders: { state } });
    await button(page, "Remove *.tmp").click();
    await button(page, "Save").click();
    await has(page, text);
  }
});

test("leaving with changes asks", async (t) => {
  const { page, count } = await start(t);
  await page.getByRole("textbox", { name: "Or type a rule. Left out in all folders" }).fill("half a ru");
  await button(page, "Cancel").click();
  const dialog = page.getByRole("dialog", { name: "Leave without saving?" });
  await dialog.waitFor();
  assert.equal(await focused(page), "Stay here");
  await button(page, "Stay here").click();
  assert.ok(await page.locator("#edit").isVisible());
  await button(page, "Cancel").click();
  await button(page, "Leave without saving").click();
  await page.locator("#headline").waitFor();
  assert.equal(count("saveFolders"), 0);
});

test("settings that cannot be read", async (t) => {
  const { page } = await start(t, { folders: fail("settings", "The settings cannot be used: line 3.", "Correct the file.") });
  await has(page, "The settings cannot be used: line 3.");
  assert.ok(await button(page, "Save").isHidden());
  await button(page, "Back").click();
  await page.locator("#headline").waitFor();
});

test("nothing can be changed while it is saved", async (t) => {
  const { page } = await start(t, { saveFolders: () => new Promise(() => {}) });
  await button(page, "Remove *.tmp").click();
  await button(page, "Save").click();
  await has(page, "Saving, and starting Rootcellar again.");
  assert.equal(await page.locator("#edit-body").evaluate((e) => e.inert), true);
  await button(page, "Cancel").click({ force: true }); // it only says that it is disabled
  assert.ok(await page.locator("#edit").isVisible());
});

test("all of it with the keyboard", async (t) => {
  const { page, saved } = await open(t, good()).then((o) => ({ ...o, saved: () => o.calls.find((c) => c.name === "saveFolders")?.args }));
  const go = async (name) => {
    for (let i = 0; i < 80; i++) {
      if (await focused(page) === name) return;
      await page.keyboard.press("Tab");
    }
    assert.fail(`the keyboard does not come to ${name}`);
  };
  await go("Change what is backed up…");
  await page.keyboard.press("Enter");
  await page.locator("#edit-folders").waitFor();
  await go("Remove *.tmp");
  await page.keyboard.press("Enter");
  assert.equal(await focused(page), "Remove ~/Downloads");
  await go("Save");
  await page.keyboard.press("Enter");
  await has(page, "Your changes are saved");
  assert.deepEqual(saved().change.exclude.remove, ["*.tmp"]);
});

const windows = { about: { ...about, system: "windows", accent: "rgb(0,95,184)" } };
const openAll = (page) => page.locator("#edit details").evaluateAll((all) => all.forEach((d) => { d.open = true; }));
const pages = {
  "1-all": [{}, async () => {}],
  "2-changed": [{}, async (page) => { await button(page, "Add a folder…").click(); await button(page, "Remove Pictures").click(); await button(page, "Keep Pictures").scrollIntoViewIfNeeded(); }],
  "3-rules": [{}, async (page) => { await openAll(page); await page.getByRole("heading", { name: "Left out in all folders" }).evaluate((e) => e.scrollIntoView()); }],
  "4-end": [windows, async (page) => { await page.locator("#cloud").scrollIntoViewIfNeeded(); }],
  "5-busy": [{ overview: states.working }, async (page) => { await button(page, "Remove *.tmp").click(); await button(page, "Save").click(); await page.getByRole("dialog").waitFor(); }],
  "6-refused": [{ saveFolders: fail("changed", "The settings were changed somewhere else after this page was opened. Nothing was saved.", "Open the page again to see them as they are now, and make your change once more.") },
    async (page) => { await button(page, "Remove *.tmp").click(); await button(page, "Save").click(); await page.locator("#edit-answer").waitFor(); }],
  "7-saved": [{}, async (page) => { await button(page, "Remove *.tmp").click(); await button(page, "Save").click(); await has(page, "Your changes are saved"); await page.locator("#folders").waitFor(); }],
  "8-odd": [{ folders: folders.odd }, async (page) => { await openAll(page); }],
};

test("fits and can be read, with odd names and large text", async (t) => {
  for (const colorScheme of ["light", "dark"]) {
    for (const [name, [answers, go]] of Object.entries(pages)) {
      const { page } = await start(t, answers, { colorScheme });
      await go(page);
      assert.deepEqual(await tooPale(page), [], `${name} ${colorScheme}`);
      for (const [width, size] of [[860, "100%"], [480, "100%"], [860, "200%"]]) {
        await page.setViewportSize({ width, height: 600 });
        await page.evaluate((size) => { document.documentElement.style.fontSize = size; }, size);
        await noneTooWide(page);
      }
      assert.equal(await page.locator("#edit img, #edit b").count(), 0);
    }
  }
});

test("pictures of the folders", { skip: !process.env.PICTURES }, async (t) => {
  for (const colorScheme of ["light", "dark"]) {
    for (const [name, [answers, go]] of Object.entries(pages)) {
      const { page } = await start(t, answers, { colorScheme });
      await go(page);
      await page.screenshot({ path: path.join(process.env.PICTURES, `folders-${name}-${colorScheme}.png`) });
    }
  }
});
