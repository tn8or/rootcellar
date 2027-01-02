// SPDX-License-Identifier: MPL-2.0

// The page that suggests more excludes after an update. See page.test.cjs for how to run it.
const assert = require("node:assert/strict");
const path = require("node:path");
const { test } = require("node:test");
const { endIsClear, noneTooWide, open, tooPale } = require("./helper.cjs");
const { folders, states } = require("./server.cjs");

const all = folders.suggestions.flatMap((group) => group.rules);
const good = (more = {}) => ({ overview: states.ok, suggestions: folders.suggestions, saveSuggestions: { state: "used" }, ...more });
const button = (page, name) => page.getByRole("button", { name, exact: true });
const box = (page, name) => page.getByRole("checkbox", { name, exact: true });
const [caches, , docker] = folders.suggestions.map((group) => group.about);

async function start(t, answers, options) {
  const opened = await open(t, good(answers), options);
  await opened.page.locator("#offer-title").waitFor();
  return { ...opened, saved: () => opened.calls.find((c) => c.name === "saveSuggestions")?.args };
}

test("comes up with what is new, and excludes what is marked", async (t) => {
  const { page, saved } = await start(t);
  assert.equal(await page.evaluate(() => document.activeElement.textContent), "Exclude more from backup?");
  assert.ok(await page.locator("#status").isHidden());
  assert.ok(await box(page, caches).isChecked());
  // What can be data is for the person to mark.
  assert.ok(!await box(page, docker).isChecked());
  assert.match(await page.innerText("#offer-body"), /data that you have nowhere else/);
  await button(page, "Exclude what is marked").click();
  await page.getByText("Your changes are saved, and Rootcellar uses them.").waitFor();
  assert.deepEqual(saved(), { add: all.slice(0, 3), shown: all });
  assert.ok(await page.locator("#offer").isHidden());
  assert.ok(await page.locator("#status").isVisible());
});

test("each rule can be chosen by itself", async (t) => {
  const { page, saved } = await start(t);
  await page.getByText("The exact rules (2)").click();
  await box(page, "GPUCache").uncheck();
  assert.ok(await box(page, caches).evaluate((e) => e.indeterminate));
  await box(page, docker).check();
  await button(page, "Exclude what is marked").click();
  await page.locator("#offer").waitFor({ state: "hidden" });
  assert.deepEqual(saved(), { add: all.filter((rule) => rule !== "GPUCache"), shown: all });
});

test("a no is saved, and changes nothing else", async (t) => {
  const { page, saved } = await start(t, { saveSuggestions: { state: "" } });
  for (const { about } of folders.suggestions) await box(page, about).uncheck();
  await button(page, "Exclude nothing").click();
  await page.locator("#status").waitFor();
  assert.deepEqual(saved(), { add: [], shown: all });
  assert.ok(await page.locator("#answer").isHidden());
});

test("later asks again when the app is opened again, and not before", async (t) => {
  const { page, count } = await start(t);
  await button(page, "Ask me later").click();
  await page.locator("#status").waitFor();
  const asked = count("overview");
  while (count("overview") < asked + 2) await page.waitForTimeout(200);
  assert.ok(await page.locator("#offer").isHidden());
  assert.equal(count("suggestions"), 1);
  assert.equal(count("saveSuggestions"), 0);
  await page.reload();
  await page.locator("#offer-title").waitFor();
});

test("does not come up before an update, a setup, or without something new", async (t) => {
  const update = { ...states.ok, problems: [{ code: "older-version", title: "Old", do: "", since: "", folder: "", details: "", service: true, fix: "update" }] };
  const cases = [{ overview: states.none }, { overview: { ...states.ok, service: "stopped" } }, { overview: update }];
  for (const answers of cases) {
    const { page, count } = await open(t, good(answers));
    while (count("overview") < 2) await page.waitForTimeout(200);
    assert.equal(count("suggestions"), 0);
  }
  const { page, count } = await open(t, good({ suggestions: [] }));
  while (count("overview") < 2) await page.waitForTimeout(200);
  assert.equal(count("suggestions"), 1);
  assert.ok(await page.locator("#offer").isHidden());
});

test("does not take the page from under the person", async (t) => {
  let answer;
  const { page } = await open(t, good({ suggestions: () => new Promise((done) => { answer ??= () => done(folders.suggestions); }), folders: folders.settings, unsaved: null }));
  await page.locator("#change").click();
  await page.locator("#edit-folders").waitFor();
  answer();
  await page.waitForTimeout(300);
  assert.ok(await page.locator("#offer").isHidden());
  assert.ok(await page.locator("#edit").isVisible());
});

test("an error leaves the page as it was", async (t) => {
  const { page } = await start(t, { saveSuggestions: () => { throw { code: "by-hand", text: "It cannot be changed here.", do: "Change it by hand." }; } });
  await box(page, docker).check();
  await button(page, "Exclude what is marked").click();
  await page.getByText("It cannot be changed here. Change it by hand.").waitFor();
  assert.ok(await box(page, docker).isChecked());
  // Saved, but not used: the page is done.
  const other = await start(t, { saveSuggestions: () => { throw { code: "not-started", text: "It did not start again.", do: "Press Start." }; } });
  await button(other.page, "Exclude what is marked").click();
  await other.page.locator("#answer-start").waitFor();
  assert.ok(await other.page.locator("#offer").isHidden());
});

test("fits all windows, and can be read", async (t) => {
  for (const colorScheme of ["light", "dark"]) {
    const { page } = await start(t, {}, { colorScheme });
    if (process.env.PICTURES) await page.screenshot({ path: path.join(process.env.PICTURES, `suggestions-${colorScheme}.png`) });
    for (const summary of await page.locator("#offer summary").all()) await summary.click();
    assert.deepEqual(await tooPale(page), []);
    for (const [width, size] of [[860, ""], [480, ""], [480, "26px"]]) {
      await page.setViewportSize({ width, height: 600 });
      await page.evaluate((size) => { document.documentElement.style.fontSize = size; }, size);
      await noneTooWide(page);
      await endIsClear(page);
    }
  }
});
