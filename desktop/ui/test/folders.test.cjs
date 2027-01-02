// SPDX-License-Identifier: MPL-2.0

// The page about folders and exclude rules. See page.test.cjs for how to run it.
const assert = require("node:assert/strict");
const path = require("node:path");
const { test } = require("node:test");
const { endIsClear, noneTooWide, open, tooPale } = require("./helper.cjs");
const { about, folders, states, within } = require("./server.cjs");

const good = (more = {}) => ({
  overview: states.ok, folders: folders.settings, pickFolder: folders.picked, pickRule: folders.rules,
  checkRule: ({ rule }) => [{ rule: rule.trim(), about: "" }], saveFolders: { state: "used" }, unsaved: null,
  within, ...more,
});
const fail = (code, text, what = "") => () => { throw { code, text, do: what }; };
const button = (page, name) => page.getByRole("button", { name, exact: true });
const has = async (page, text) => page.getByText(text).first().waitFor();
const focused = (page) => page.evaluate(() => document.activeElement.ariaLabel || document.activeElement.textContent);
const heard = (page) => page.evaluate(() => document.querySelector("#announce").textContent);
const row = (page, n) => page.locator("#edit-folders > li").nth(n);
const nothing = { add: [], remove: [], every: {}, exclude: { add: [], remove: [] }, excludeIn: {}, cloudFiles: null, onBattery: null, photos: null, retention: null, mail: null };

async function start(t, answers, options) {
  const opened = await open(t, good(answers), options);
  await opened.page.locator("#change").click();
  await opened.page.locator("#edit-folders, #edit-answer:visible").first().waitFor();
  return { ...opened, saved: () => opened.calls.find((c) => c.name === "saveFolders")?.args };
}

test("shows what is backed up and all rules", async (t) => {
  const { page } = await start(t);
  assert.equal(await focused(page), "Backup settings");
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
  await page.getByText("Caches. Programs fill them again. (2)").click();
  assert.ok(await button(page, "Remove GPUCache").isVisible());
  // Its own files are shown, and there is no way to remove them.
  assert.ok((await page.locator(".always").textContent()).includes(folders.settings.ownFiles));
  assert.equal(await page.locator("section", { has: page.locator(".always") }).getByRole("button").count(), 0);
});

const photosPart = (page) => page.locator("#edit-body section", { has: page.getByRole("heading", { name: "Photos library" }) });
const photosBox = (page) => page.getByRole("switch", { name: "Back up the Photos library" });
const photosOn = { folders: { ...folders.settings, photos: "on", photosSaved: "In the backup: 8200 of 24100 photos and videos (61.3 GB).", photosPortion: 5 } };

test("the Photos library is only there on a Mac", async (t) => {
  const { page } = await start(t, { folders: { ...folders.settings, photos: "", photosPortion: 0, photosKeepFree: 0 } });
  assert.equal(await photosPart(page).count(), 0);
});

test("turns the Photos library on, with a warning about the space", async (t) => {
  const { page, saved } = await start(t);
  assert.match(await photosPart(page).innerText(), /originals are only in iCloud/);
  assert.ok(await page.getByLabel("Fetch at a time").isHidden());
  await photosBox(page).check();
  const told = await photosPart(page).innerText();
  for (const part of ["less free space for a while", "only about 10 GB is free", "cannot make it do that", "Choose full access"]) assert.ok(told.includes(part), part);
  assert.match(await heard(page), /less free space for a while.*Choose full access/);
  assert.equal(await page.getByLabel("Fetch at a time").inputValue(), "10");
  const free = page.getByLabel("Wait when less than this is free");
  assert.equal(await free.inputValue(), "10");
  await free.fill("8");
  await photosPart(page).getByText("only about 8 GB is free").waitFor();
  await button(page, "Save").click();
  await has(page, "Your changes are saved");
  assert.deepEqual(saved().change, { ...nothing, photos: { enabled: true, portion: 10, keepFree: 8 } });
});

test("turning the Photos library off tells what becomes of its backups", async (t) => {
  const { page, saved } = await start(t, photosOn);
  const before = await photosPart(page).innerText();
  assert.ok(before.includes("8200 of 24100") && !before.includes("Choose full access"), before);
  await photosBox(page).uncheck();
  const told = await photosPart(page).innerText();
  for (const part of ["no longer backed up", "are kept", "until you delete them under Advanced"]) assert.ok(told.includes(part), part);
  await button(page, "Save").click();
  await has(page, "Your changes are saved");
  assert.deepEqual(saved().change, { ...nothing, photos: { enabled: false, portion: 5, keepFree: 10 } });
});

test("sizes for the photos that cannot be used are not saved", async (t) => {
  const { page, saved, count } = await start(t, photosOn);
  const free = page.getByLabel("Wait when less than this is free");
  for (const size of ["4", "", "7.5"]) {
    await free.fill(size);
    await button(page, "Save").click();
    await page.getByRole("alert").filter({ hasText: "at least 5 to be free" }).waitFor();
    assert.equal(await page.evaluate(() => document.activeElement.id), "photos-keepFree");
    assert.equal(saved(), undefined);
  }
  await free.fill("10"); // as it was
  await button(page, "Save").click();
  await page.locator("#headline").waitFor();
  assert.equal(count("saveFolders"), 0);
});

test("a size that is not used keeps nobody from saving", async (t) => {
  const { page, count } = await start(t);
  await photosBox(page).check();
  await page.getByLabel("Fetch at a time").fill("0");
  await photosBox(page).uncheck();
  await button(page, "Save").click();
  await page.locator("#headline").waitFor();
  assert.equal(count("saveFolders"), 0);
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
  await button(page, "Exclude folder… In all folders").click();
  await button(page, "Remove ~/Movies").waitFor();
  await page.getByText("Also excluded here: 1").click();
  await button(page, "Remove *.iso, only in Documents").click();
  await page.getByText("Also excluded here: nothing").first().waitFor();
  await page.getByRole("switch", { name: "Back them up too" }).check();
  await button(page, "Save").click();
  await has(page, "Your changes are saved, and Rootcellar uses them.");
  assert.deepEqual(saved(), { version: "5f2c", use: true, change: { ...nothing, every: { "~/Pictures": "24h" },
    exclude: { add: ["~/Movies"], remove: ["~/Downloads"] }, excludeIn: { "~/Documents": { add: [], remove: ["*.iso"] } }, cloudFiles: true } });
});

test("the switch for files in the cloud says what it would surprise a person with", async (t) => {
  for (const [settings, part] of [[{}, "must be room for all of them, as Rootcellar does not free the space again yet"], [windows, "cannot fetch them while it runs in the background"]]) {
    const { page } = await start(t, { ...settings, folders: { ...folders.settings, cloud: "on" } });
    const text = await page.textContent("#cloud-text");
    assert.ok(text.includes(part) && !text.includes("{"), text);
  }
});

test("backups on battery can be turned off", async (t) => {
  const { page, saved } = await start(t);
  const box = page.getByRole("switch", { name: "Back up on battery" });
  assert.ok(await box.isChecked());
  assert.match(await page.textContent("#battery-text"), /wait until this computer is plugged in/);
  await box.uncheck();
  await button(page, "Save").click();
  await has(page, "Your changes are saved");
  assert.deepEqual(saved().change, { ...nothing, onBattery: false });
});

const keep = (page, name) => page.getByLabel({ days: "Keep every backup for", months: "After that, keep one a month for" }[name]);
const openAdvanced = (page) => page.locator("#advanced summary").click();

test("backups can be kept longer", async (t) => {
  const { page, saved } = await start(t);
  await openAdvanced(page);
  assert.equal(await keep(page, "days").inputValue(), "30");
  assert.equal(await keep(page, "months").inputValue(), "12");
  await keep(page, "days").fill("60");
  assert.ok(await page.locator("#keep-less").isHidden());
  await button(page, "Save").click();
  await has(page, "Your changes are saved");
  assert.deepEqual(saved().change, { ...nothing, retention: { keepAllDays: 60, keepMonthly: 12 } });
});

test("keeping backups for a shorter time warns, and asks before it is saved", async (t) => {
  for (const [name, value, want, text] of [
    ["days", "7", { keepAllDays: 7, keepMonthly: 12 }, /All from the 7 days .* at least 12 months\./],
    ["months", "0", { keepAllDays: 30, keepMonthly: 0 }, /All from the 30 days before the newest one are kept\. /],
  ]) {
    const { page, saved } = await start(t);
    await openAdvanced(page);
    await keep(page, name).fill("");
    assert.ok(await page.locator("#keep-less").isHidden(), "an empty field is no choice");
    await keep(page, name).fill(value);
    assert.match(await page.locator("#keep-less").innerText(), /cannot be undone/);
    assert.match(await heard(page), /cannot be undone/);
    await button(page, "Save").click();
    const dialog = page.getByRole("dialog");
    await dialog.waitFor();
    assert.match(await page.textContent("#ask-text"), text);
    assert.equal(await focused(page), "Cancel");
    await page.keyboard.press("Enter");
    await dialog.waitFor({ state: "hidden" });
    assert.equal(saved(), undefined);
    assert.equal(await keep(page, name).inputValue(), value);
    await button(page, "Save").click();
    await button(page, "Save and delete older backups").click();
    await has(page, "Your changes are saved");
    assert.deepEqual(saved().change, { ...nothing, retention: want });
  }
});

test("how long backups are kept must be a number", async (t) => {
  const { page, saved } = await start(t);
  await openAdvanced(page);
  for (const [name, value] of [["days", "0"], ["days", ""], ["days", "1.5"], ["months", "-1"]]) {
    const was = await keep(page, name).inputValue();
    await keep(page, name).fill(value);
    await page.locator("#advanced summary").click(); // closed, so that it must be opened to see the field
    await button(page, "Save").click();
    await has(page, "in whole numbers");
    assert.equal(await page.evaluate(() => document.activeElement.id), `keep-${name}`);
    await keep(page, name).fill(was);
  }
  assert.equal(saved(), undefined);
});

test("a folder that is removed tells how long its backups are kept, as it is on the page", async (t) => {
  const { page } = await start(t);
  await button(page, "Remove Pictures").click();
  await openAdvanced(page);
  await keep(page, "days").fill("45");
  assert.match(await row(page, 1).locator(".kept-for").textContent(), /the 45 days .* 12 months/);
});

test("a change that is taken back is none", async (t) => {
  const { page, count } = await start(t);
  const often = page.getByLabel("How often Pictures is backed up");
  await often.selectOption("1h");
  await often.selectOption("36h");
  await button(page, "Remove Pictures").click();
  await button(page, "Keep backing up Pictures").click();
  await button(page, "Save").click();
  await page.locator("#headline").waitFor();
  assert.equal(count("saveFolders"), 0);
});

test("adds a folder that the person chooses", async (t) => {
  const { page, calls, saved } = await start(t);
  await button(page, "Add a folder…").click();
  await has(page, "It is in ~/Documents, which is backed up already");
  assert.deepEqual(calls.find((c) => c.name === "pickFolder").args, { draft: {
    folders: [{ path: "~/Documents", rules: ["*.iso"], removed: false }, { path: "~/Pictures", rules: [], removed: false }], rules: folders.settings.rules.map((r) => r.rule) } });
  assert.equal(await focused(page), "How often Work is backed up");
  await page.locator("#announce").filter({ hasText: /Work was added.*backed up already/ }).waitFor({ state: "attached" });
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
  await has(page, "this folder is no longer backed up");
  const text = await row(page, 1).innerText();
  for (const part of ["no longer backed up", "are kept", "until you delete them under Advanced"]) assert.ok(text.includes(part), part);
  assert.equal(await focused(page), "Keep backing up Pictures");
  await row(page, 1).getByText("Details").click();
  for (const part of ["30 days", "at least 12 months"]) await row(page, 1).getByText(part).waitFor();
  assert.match(await heard(page), /backups you already have are kept/);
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
  const { page, count } = await start(t, { folders: settings, pickFolder: { path: "~/Pictures", full: "/Users/anna/Pictures", notes: [], again: "/Users/anna/Pictures" } });
  await button(page, "Remove Pictures").click();
  await button(page, "Add a folder…").click();
  await button(page, "Remove Pictures").waitFor();
  assert.equal(await page.locator("#edit-folders > li").count(), 2);
  await button(page, "Save").click();
  await page.locator("#headline").waitFor();
  assert.equal(count("saveFolders"), 0);
});

test("what becomes of a removed folder is told as it is after each change", async (t) => {
  const settings = structuredClone(folders.settings);
  settings.folders.push({ path: "~/Documents/Work", full: "/Users/anna/Documents/Work", every: "1h", everyText: "1 hour", rules: [], missing: false });
  const { page } = await start(t, { folders: settings });
  await button(page, "Remove Work").click();
  await has(page, "this folder is still backed up as a part of ~/Documents, but no longer by itself.");
  const field = page.getByRole("textbox", { name: "Or type a name or a pattern. In all folders" });
  await field.fill("Work");
  await field.press("Enter");
  await has(page, "this folder is no longer backed up. ~/Documents still is, but without this folder.");
  await button(page, "Remove Work").click();
  await has(page, "still backed up as a part of");
  await button(page, "Remove Documents").click();
  await page.getByText("still backed up as a part of").waitFor({ state: "detached" });
});

test("a new folder within another one is told as it is after each change", async (t) => {
  const { page } = await start(t);
  await button(page, "Add a folder…").click();
  await has(page, "It is in ~/Documents, which is backed up already.");
  const field = page.getByRole("textbox", { name: "Or type a name or a pattern. In all folders" });
  await field.fill("Work");
  await field.press("Enter");
  await has(page, "It is in ~/Documents, but excluded there.");
  await button(page, "Remove Documents").click();
  await row(page, 2).locator(".note").waitFor({ state: "hidden" });
});

test("does not claim what becomes of a removed folder when it is not known", async (t) => {
  const { page } = await start(t, { within: fail("other", "The settings cannot be read.") });
  await button(page, "Remove Pictures").click();
  await has(page, "The settings cannot be read.");
  assert.doesNotMatch(await row(page, 1).innerText(), /no longer backed up|still backed up/);
  assert.match(await row(page, 1).innerText(), /are kept/);
});

test("a choice that needs two rules adds both", async (t) => {
  const { page, saved } = await start(t, { pickRule: [{ rule: "/disk/x", about: "" }, { rule: "/l/x", about: "" }] });
  await button(page, "Exclude file… In all folders").click();
  await button(page, "Remove /l/x").waitFor();
  await button(page, "Save").click();
  await has(page, "Your changes are saved");
  assert.deepEqual(saved().change.exclude.add, ["/disk/x", "/l/x"]);
});

test("tells the app when there are changes that are not saved", async (t) => {
  const { page, calls } = await start(t);
  const told = async (...want) => {
    for (let i = 0; i < 50; i++) {
      if (calls.filter((c) => c.name === "unsaved").length >= want.length) break;
      await page.waitForTimeout(20);
    }
    assert.deepEqual(calls.filter((c) => c.name === "unsaved").map((c) => c.args.changed), want);
  };
  const often = page.getByLabel("How often Documents is backed up");
  await often.selectOption("1h");
  await told(true);
  await often.selectOption("24h"); // still
  await often.selectOption("4h");
  await told(true, false);
  await page.getByRole("textbox", { name: "In all folders" }).fill("x");
  await told(true, false, true);
  await button(page, "Cancel").click();
  await button(page, "Leave without saving").click();
  await told(true, false, true, false);
  await page.locator("#change").click();
  await button(page, "Add a folder…").click();
  await told(true, false, true, false, true);
  await button(page, "Save").click();
  await told(true, false, true, false, true, false);
});

test("a click on Remove stays where it is", async (t) => {
  const { page } = await start(t);
  // WebKit gives the keyboard to no button that is clicked.
  await page.getByText("Caches. Programs fill them again. (2)").click();
  await button(page, "Remove ~/Library/Caches").evaluate((e) => { document.activeElement.blur(); e.dispatchEvent(new MouseEvent("click", { bubbles: true, detail: 1 })); });
  assert.equal(await focused(page), "Remove GPUCache");
});

// The browser tells that a group was opened a little later, and a busy computer much later.
test("a group stays open also if the browser has not told yet that it is", async (t) => {
  const { page } = await start(t);
  const found = await page.getByText("Caches. Programs fill them again. (2)").evaluate((summary) => {
    summary.click();
    const group = summary.parentElement;
    group.querySelector("button").click();
    return [document.activeElement.ariaLabel, document.activeElement.closest("details").open];
  });
  assert.deepEqual(found, ["Remove GPUCache", true]);
});

test("each button can be told from the others", async (t) => {
  const { page } = await start(t);
  await page.locator("#edit details").evaluateAll((all) => all.forEach((d) => { d.open = true; }));
  const all = await page.locator("#edit button:visible, #edit summary:visible").evaluateAll((all) => all.map((e) => e.ariaLabel || e.textContent));
  assert.deepEqual(all.filter((name, i) => all.indexOf(name) < i), []);
});

test("a typed rule is checked, and also added by Save", async (t) => {
  let answer = fail("bad-rule", "The rule cannot be used.");
  const { page, saved } = await start(t, { checkRule: (args) => answer(args) });
  const field = page.getByRole("textbox", { name: "Or type a name or a pattern. In all folders" });
  await field.fill("[");
  await field.press("Enter");
  await has(page, "The rule cannot be used.");
  assert.equal(await field.inputValue(), "[");
  await button(page, "Save").click();
  await has(page, "The rule cannot be used.");
  assert.equal(saved(), undefined);
  answer = ({ rule }) => [{ rule, about: "" }];
  await field.fill("*.tmp");
  await field.press("Enter");
  await has(page, "*.tmp is on the list already.");
  await field.fill("*.bak");
  await button(page, "Save").click();
  await has(page, "Your changes are saved");
  assert.deepEqual(saved().change.exclude, { add: ["*.bak"], remove: [] });
});

test("asks before a backup is stopped", async (t) => {
  for (const [name, use, state, text] of [["Save and restart now", true, "used", "Rootcellar uses them"], ["Save and apply later", false, "later", "Otherwise, press Restart on this page."]]) {
    const { page, saved } = await start(t, { overview: states.working, saveFolders: { state } });
    await button(page, "Remove *.tmp").click();
    await button(page, "Save").click();
    const dialog = page.getByRole("dialog", { name: "A backup runs now" });
    await dialog.waitFor();
    assert.match(await dialog.innerText(), /by itself when the backup has ended, if this app is still open/);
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
  for (const [state, text] of [["waits", "Rootcellar is stopped now."], ["window", "Rootcellar runs in a window."], ["not-installed", "not installed to run by itself with this setup"]]) {
    const { page } = await start(t, { saveFolders: { state } });
    await button(page, "Remove *.tmp").click();
    await button(page, "Save").click();
    await has(page, text);
    assert.equal(await page.locator("#answer").getAttribute("data-good"), "false");
    assert.equal(await page.locator("#answer-start").isVisible(), state === "waits");
  }
});

test("leaving with changes asks", async (t) => {
  const { page, count } = await start(t);
  await page.getByRole("textbox", { name: "Or type a name or a pattern. In all folders" }).fill("half a ru");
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
  await go("Backup settings…");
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

const mailBox = (page) => page.getByRole("switch", { name: "Send me a mail when a backup fails" });
const mailOn = { to: "anna@example.com", from: "", host: "mail.example.com", port: 465, user: "anna" };
const withMail = { folders: { ...folders.settings, mail: mailOn }, testMail: null };

const windows = { about: { ...about, system: "windows" } };
const openAll = (page) => page.locator("#edit details").evaluateAll((all) => all.forEach((d) => { d.open = true; }));
const pages = {
  "1-all": [{}, async () => {}],
  "2-changed": [{}, async (page) => { await button(page, "Add a folder…").click(); await button(page, "Remove Pictures").click(); await button(page, "Keep backing up Pictures").scrollIntoViewIfNeeded(); }],
  "3-rules": [{}, async (page) => { await openAll(page); await page.getByRole("heading", { name: "Excluded everywhere" }).evaluate((e) => e.scrollIntoView()); }],
  "4-end": [windows, async (page) => { await page.locator("#cloud").scrollIntoViewIfNeeded(); }],
  "11-battery": [{}, async (page) => { await page.getByRole("switch", { name: "Back up on battery" }).uncheck(); await page.locator("#battery-text").scrollIntoViewIfNeeded(); }],
  "12-keep": [{}, async (page) => { await openAdvanced(page); await keep(page, "days").fill("14"); await page.locator("#delete-old").scrollIntoViewIfNeeded(); }],
  "13-keep-ask": [{}, async (page) => { await openAdvanced(page); await keep(page, "days").fill("14"); await button(page, "Save").click(); await page.getByRole("dialog").waitFor(); }],
  "5-busy": [{ overview: states.working }, async (page) => { await button(page, "Remove *.tmp").click(); await button(page, "Save").click(); await page.getByRole("dialog").waitFor(); }],
  "6-refused": [{ saveFolders: fail("changed", "The settings were changed somewhere else after this page was opened. Nothing was saved.", "Open the page again to see them as they are now, and make your change once more.") },
    async (page) => { await button(page, "Remove *.tmp").click(); await button(page, "Save").click(); await page.locator("#edit-answer").waitFor(); }],
  "7-saved": [{}, async (page) => { await button(page, "Remove *.tmp").click(); await button(page, "Save").click(); await has(page, "Your changes are saved"); await page.locator("#folders").waitFor(); }],
  "9-photos": [{}, async (page) => { await photosBox(page).check(); await page.getByRole("heading", { name: "Photos library" }).evaluate((e) => e.scrollIntoView()); }],
  "10-mail": [withMail, async (page) => { await page.getByRole("heading", { name: "Mail", exact: true }).evaluate((e) => e.scrollIntoView()); }],
  "8-odd": [{ folders: folders.odd }, async (page) => { await openAll(page); }],
};

test("mail can be turned on", async (t) => {
  const { page, saved } = await start(t, { testMail: null });
  assert.ok(!await mailBox(page).isChecked());
  await mailBox(page).check();
  assert.equal(await page.evaluate(() => document.activeElement.labels[0].textContent), "Your mail address");
  await page.keyboard.type("anna@hotmail.com");
  await has(page, "another account must send it");
  await page.getByLabel("Mail server").fill("mail.example.com");
  await page.getByText("More choices").click();
  await page.getByLabel("Port").fill("smtp");
  await button(page, "Save").click();
  await has(page, "This is not a port.");
  assert.equal(saved(), undefined);
  await page.getByLabel("Port").fill("");
  await button(page, "Send a test mail").click();
  await has(page, "A test mail was sent to anna@hotmail.com.");
  await button(page, "Save").click();
  await has(page, "Your changes are saved");
  assert.deepEqual(saved().change, { ...nothing, mail: { enabled: true, to: "anna@hotmail.com", from: "", host: "mail.example.com", port: 0, user: "", password: "" } });
});

test("mail can be changed and turned off", async (t) => {
  for (const [change, want] of [
    [(page) => page.getByLabel("Password").fill("new"), { enabled: true, ...mailOn, password: "new" }],
    [(page) => mailBox(page).uncheck(), { enabled: false, to: "", from: "", host: "", port: 0, user: "", password: "" }],
  ]) {
    const { page, saved } = await start(t, withMail);
    assert.ok(await mailBox(page).isChecked());
    await has(page, "Leave it empty to keep the one that is stored.");
    assert.equal(await page.getByLabel("Port").inputValue(), "465");
    await change(page);
    await button(page, "Save").click();
    await has(page, "Your changes are saved");
    assert.deepEqual(saved().change, { ...nothing, mail: want });
  }
  // Without a change, nothing is saved.
  const { page, count } = await start(t, withMail);
  await button(page, "Save").click();
  await page.locator("#folders").waitFor();
  assert.equal(count("saveFolders"), 0);
});

test("what is opened at the end comes in sight, above the buttons", async (t) => {
  for (const key of ["click", "Enter"]) {
    const { page } = await start(t, {}); // as large as the window of the app
    const advanced = page.locator("#advanced summary");
    // Just in sight, as it is when a person has scrolled there.
    await advanced.evaluate((e) => {
      const fade = document.querySelector("#edit-foot").getBoundingClientRect().top - 20;
      document.querySelector("main").scrollTop += e.getBoundingClientRect().bottom - fade;
    });
    if (key === "click") await advanced.click();
    else { await advanced.evaluate((e) => e.focus({ preventScroll: true })); await page.keyboard.press(key); }
    await page.waitForFunction(() => {
      const at = document.querySelector("#delete-old").getBoundingClientRect();
      return at.height > 0 && at.bottom <= document.querySelector("#edit-foot").getBoundingClientRect().top - 15;
    }, null, { timeout: 3000 });
  }
});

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
        await endIsClear(page);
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
