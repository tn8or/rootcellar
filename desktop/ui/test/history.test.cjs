// SPDX-License-Identifier: MPL-2.0

// The page with how each backup went. See page.test.cjs for how to run it.
const assert = require("node:assert/strict");
const path = require("node:path");
const { test } = require("node:test");
const { noneTooWide, open, tooPale } = require("./helper.cjs");
const { about, history, states } = require("./server.cjs");

const usual = { timezoneId: "UTC", now: "2027-01-01T12:16:00Z" };
const good = (more = {}) => ({ overview: states.attention, history: history.history, historyOf: ({ id }) => ([5, 4].includes(id) ? history.failed : history.files), ...more });
const tab = (page, name) => page.getByRole("tab", { name });
// A path is there twice: as it is seen, and for a screen reader.
const words = (at) => at.evaluate((e) => { const copy = e.cloneNode(true); for (const twice of copy.querySelectorAll(".unseen, .inside")) twice.remove(); return Array.from(copy.querySelectorAll("span:not(:has(span)), p, summary"), (part) => part.textContent).join(" ").replace(/\s+/g, " ").trim(); });

async function openHistory(t, answers = good(), options = {}) {
  const all = await open(t, answers, { ...usual, ...options });
  await tab(all.page, "History").click();
  await all.page.waitForFunction(() => document.querySelector("#history-text").textContent !== "Looking for your backups…");
  return all;
}

test("each backup has its day, time, folder and how it went", async (t) => {
  const { page } = await openHistory(t);
  assert.ok(await page.locator("#status").isHidden());
  assert.deepEqual(await page.locator("#history h2").allTextContents(), ["Today", "Yesterday", "Sunday 27 December 2026"]);
  const rows = [];
  for (const row of await page.locator(".run").all()) rows.push(await words(row));
  assert.deepEqual(rows, [
    "12:04 Documents 12 new and 30 changed files · 148.2 MB added · took 5 minutes 1,204 files could not be read Details",
    "10:25 The Photos library 820 new and 0 changed files · 9.8 GB added · took 1 hour and 15 minutes Ended early, so that other folders got their turn 2 files could not be read Details",
    "08:00 Documents 1 new and 4 changed files · 2.1 MB added · took 1 minute",
    "03:40 Documents The backup storage cannot be reached Tried 37 times, from yesterday at 08:02 to today at 03:40 Details",
    "07:58 Pictures The folder \"Pictures\" is missing Took 3 minutes Details",
    "09:10 Pictures Took less than a minute",
  ]);
  assert.equal(await page.textContent("#history-keep"), "The newest 100 backups of each folder are shown. The setting “history” in the configuration says how many.");
});

test("the details are fetched when they are opened", async (t) => {
  const { page, calls, count } = await openHistory(t);
  assert.equal(count("historyOf"), 0);
  const row = page.locator(".run").first();
  await row.locator("summary").click();
  await row.getByText("operation not permitted (3)").waitFor();
  assert.deepEqual(calls.find((c) => c.name === "historyOf").args, { id: 9, folder: "/Users/anna/Documents" });
  const text = await row.innerText();
  for (const part of ["/Users/anna/Documents/plan.pages", "Could not be read (1)", "<b>odd</b>", "1,200 more files could not be read"]) assert.ok(text.includes(part), part);
  await row.locator("summary").click();
  await row.locator("summary").click();
  assert.equal(count("historyOf"), 1);
  await page.locator(".run").nth(3).locator("summary").click();
  await page.getByText("ssh: no route to host").waitFor();
  await noneTooWide(page);
});

test("details that are gone can be asked for again", async (t) => {
  let answer = () => { throw { code: "not-there", text: "It is gone.", do: "Look at another." }; };
  const { page } = await openHistory(t, good({ historyOf: () => answer() }));
  const row = page.locator(".run").first();
  await row.locator("summary").click();
  await row.getByText("It is gone. Look at another.").waitFor();
  answer = () => history.noSnapshot;
  await row.locator("summary").click();
  await row.locator("summary").click();
  await row.getByText("VSS error: no").waitFor();
});

test("the state has no list of files, but a way to it", async (t) => {
  const { page } = await open(t, good(), usual);
  assert.ok(!(await page.innerText("#status")).includes("budget.numbers"));
  await page.getByRole("button", { name: "Show the files" }).click();
  await page.getByText("operation not permitted (3)").waitFor();
  assert.equal(await page.locator(".run details[open]").count(), 1);
  assert.ok(await page.evaluate(() => document.activeElement.matches(".run:first-child summary")));
  assert.equal(await tab(page, "History").getAttribute("aria-selected"), "true");
  await tab(page, "Status").click();
  assert.equal(await page.textContent("#headline"), states.attention.headline); // at once
  assert.ok(await page.locator("#history").isHidden());
});

test("one folder can be chosen", async (t) => {
  const { page } = await openHistory(t);
  const choice = page.getByRole("combobox", { name: "Folder" });
  assert.deepEqual(await choice.locator("option").allTextContents(), ["All folders", "Documents", "Pictures", "The Photos library"]);
  await choice.selectOption("Pictures");
  assert.equal(await page.locator(".run").count(), 2);
  await choice.selectOption("All folders");
  assert.equal(await page.locator(".run").count(), 6);
});

test("a new backup is shown, and what is open stays open", async (t) => {
  let now = history.history;
  let state = states.attention;
  const { page, count } = await openHistory(t, good({ overview: () => state, history: () => now }), { now: undefined, clock: true });
  const first = page.locator(".run").first();
  await first.locator("summary").click();
  await first.locator("pre").first().waitFor();
  await page.clock.runFor(4100);
  await page.waitForTimeout(200);
  const before = count("history");
  await page.clock.runFor(4100);
  await page.waitForTimeout(200);
  assert.equal(count("history"), before); // nothing has happened
  const added = { ...now.runs[2], id: 10, began: now.runs[0].ended + 60000, ended: now.runs[0].ended + 120000 };
  now = { ...now, runs: [added, ...now.runs] };
  state = structuredClone(state);
  state.folders[0].lastBackup = "just now";
  await page.clock.runFor(2100);
  await page.waitForFunction(() => document.querySelectorAll(".run").length === 7);
  assert.ok(await page.locator(".run").nth(1).locator("pre").first().isVisible());
  assert.equal(count("historyOf"), 1);
  assert.ok(await page.evaluate(() => document.activeElement.matches(".run summary")));
  state = states.none; // as when somebody removes the setup
  await page.clock.runFor(2100);
  await page.getByRole("heading", { name: "Welcome to Rootcellar" }).waitFor();
  assert.ok(await page.locator("#history").isHidden() && await page.locator("#tabs").isHidden());
});

test("nothing yet, turned off, and no answer", async (t) => {
  const none = await openHistory(t, good({ history: history.none }));
  assert.equal(await none.page.textContent("#history-text"), "No backup has been made yet.");
  const off = await openHistory(t, good({ history: history.off }));
  assert.ok((await off.page.textContent("#history-keep")).startsWith("The history is turned off"));
  const wrong = await openHistory(t, good({ history: () => { throw { code: "other", text: "The settings cannot be used.", do: "Look." }; } }));
  assert.equal(await wrong.page.textContent("#history-text"), "The settings cannot be used. Look.");
});

test("a long history comes in parts", async (t) => {
  const runs = Array.from({ length: 450 }, (_, i) => ({ ...history.history.runs[2], id: 450 - i, unread: 0, ended: history.history.runs[2].ended - i * 3600000, began: history.history.runs[2].began - i * 3600000 }));
  Object.assign(runs[430], { unread: 1, details: true });
  const { page } = await openHistory(t, good({ history: { keep: 1000, runs } }));
  assert.equal(await page.locator(".run").count(), 200);
  await page.getByRole("button", { name: "Show older backups" }).click();
  assert.equal(await page.locator(".run").count(), 400);
  await tab(page, "Status").click();
  await page.getByRole("button", { name: "Show the files" }).click();
  await page.locator(".run details[open]").waitFor();
  assert.equal(await page.locator(".run").count(), 450);
  assert.ok(await page.getByRole("button", { name: "Show older backups" }).isHidden());
});

test("the tabs with the keyboard, and other pages without them", async (t) => {
  const { page } = await open(t, good({ folders: () => new Promise(() => {}) }), usual);
  await tab(page, "Status").focus();
  await page.keyboard.press("ArrowRight");
  await page.locator(".run").first().waitFor();
  assert.equal(await page.evaluate(() => document.activeElement.id), "history-tab");
  await page.keyboard.press("ArrowLeft");
  assert.ok(await page.locator("#status").isVisible());
  assert.equal(await page.evaluate(() => document.activeElement.id), "status-tab");
  await page.getByRole("button", { name: "Change what is backed up…" }).click();
  assert.ok(await page.locator("#tabs").isHidden());
});

test("the history can be read, and fits", async (t) => {
  for (const colorScheme of ["light", "dark"]) {
    for (const system of ["darwin", "windows"]) {
      const { page } = await openHistory(t, good({ about: { ...about, system } }), { colorScheme });
      await page.locator(".run summary").first().click();
      await page.locator(".run pre").first().waitFor();
      assert.deepEqual(await tooPale(page), [], `${colorScheme}, ${system}`);
      if (process.env.PICTURES && system === "darwin") await page.screenshot({ path: path.join(process.env.PICTURES, `history-${colorScheme}.png`) });
      await page.setViewportSize({ width: 560, height: 420 });
      await page.evaluate(() => document.documentElement.style.setProperty("--size", "26px"));
      await noneTooWide(page);
    }
  }
});
