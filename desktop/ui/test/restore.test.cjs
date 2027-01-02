// SPDX-License-Identifier: MPL-2.0

// The pages for getting files back. See page.test.cjs for how to run it.
const assert = require("node:assert/strict");
const path = require("node:path");
const { test } = require("node:test");
const { noneTooWide, open, seen, tooPale } = require("./helper.cjs");
const { restore, setup, states } = require("./server.cjs");

const now = new Date("2027-01-01T12:30:00+01:00");
const usual = { now, timezoneId: "Europe/Copenhagen" };
const docs = "/Users/anna/Documents";
const fail = (code, text, what = "") => () => { throw { code, text, do: what }; };
const button = (page, name) => page.getByRole("button", { name, exact: true });
const title = (page, text) => page.locator("#past-title").getByText(text, { exact: true }).waitFor();
const body = (page) => page.innerText("#past");
const focused = (page) => page.evaluate(() => document.activeElement.id || document.activeElement.ariaLabel || document.activeElement.textContent);

// good answers as Go does when all goes well. What goes on is in run.now.
function good(more = {}) {
  const run = { now: restore.none };
  return { run, answers: {
    overview: states.ok, backups: restore.history, listBackup: ({ path: at }) => (at === docs ? restore.top : restore.work),
    restorePlace: restore.place, restore: () => { run.now = restore.fetching; return null; }, restoring: () => run.now,
    cancelRestore: () => { run.now = restore.stopped; return null; }, cancelReading: null, openRestored: null, forgetOutcome: () => { run.now = restore.none; return null; }, leaveRestore: () => { run.now = restore.none; return null; }, ...more,
  } };
}

async function start(t, more, options) {
  const { run, answers } = good(more);
  const opened = await open(t, answers, { ...usual, ...options });
  await opened.page.locator("#restore").click();
  return { ...opened, run, last: (name) => opened.calls.findLast((c) => c.name === name)?.args };
}

const steps = {
  times: async (page) => { await title(page, "Which folder?"); await page.getByRole("button", { name: /^Documents/ }).click(); await title(page, "Which backup?"); },
  browse: async (page) => { await steps.times(page); await button(page, "Today at 11:46").click(); await title(page, "Documents"); },
  place: async (page) => { await steps.browse(page); await button(page, "Get back notes.txt").click(); await title(page, "Where do you want the files?"); },
  run: async (page) => { await steps.place(page); await button(page, "Get the files back").click(); await title(page, "Getting your files back"); },
};

test("from the state to a file that is back", async (t) => {
  const { page, run, last, count, calls } = await start(t);
  assert.ok(await page.locator("#status").isHidden());
  await title(page, "Which folder?");
  assert.equal(await focused(page), "past-title"); // which is read out
  assert.match(await body(page), /Documents[^]*Newest backup: today at 11:46[^]*Pictures[^]*Newest backup: yesterday at 22:10/);
  await steps.times(page);
  assert.match(await body(page), /A backup has your files as they were when it began/);
  await button(page, "Yesterday at 14:58").click();
  await title(page, "Documents");
  assert.deepEqual(last("listBackup"), { snapshot: restore.history.folders[0].backups[3].id, path: docs, find: "", from: 0 });
  assert.match(await body(page), /This is what the backup has of this folder[^]*began yesterday at 14:58 and was done at 15:02[^]*left out, only in the cloud, or could not be read/);
  assert.match(await page.locator("#past-list > li").nth(5).innerText(), /notes\.txt[^]*512 bytes[^]*today at 10:02/);

  await button(page, "Open Work").click();
  await title(page, "Work");
  assert.equal(last("listBackup").path, `${docs}/Work`);
  await button(page, "Get back offer.pdf").click();
  await title(page, "Where do you want the files?");
  const text = await body(page);
  for (const part of ["offer.pdf", "yesterday at 14:58", "/Users/anna/Desktop/Files from 1 January 2027", "Nothing that you have is changed"]) assert.ok(text.includes(part), part);
  assert.deepEqual(last("restorePlace"), { snapshot: restore.history.folders[0].backups[3].id, choose: false });
  await button(page, "Get the files back").click();
  await title(page, "Getting your files back");
  // The page never says where.
  assert.deepEqual(last("restore"), { snapshot: restore.history.folders[0].backups[3].id, path: `${docs}/Work/offer.pdf` });
  await page.getByText("1.2 GB of 3.4 GB").waitFor();
  assert.ok((await body(page)).includes("about 12 minutes"));
  assert.equal(await page.getByRole("progressbar").getAttribute("value"), "35");
  run.now = restore.checking;
  await page.locator("#past-body").getByText("Checking the files").waitFor();
  run.now = restore.done;
  await title(page, "Your files are back");
  assert.match(await body(page), /1,234 files[^]*Files from 1 January 2027/);
  await button(page, "Open the folder").click();
  await page.waitForFunction(() => document.querySelector("#past-main").ariaDisabled !== "true");
  assert.deepEqual(last("openRestored"), {});
  assert.equal(count("restore"), 1);
  await button(page, "Done").click();
  await page.locator("#headline").waitFor();
  assert.ok(await page.locator("#past").isHidden());
  assert.equal(calls.filter((c) => c.name === "leaveRestore").length, 1);
});

test("only one folder needs no choice, and the way back is right", async (t) => {
  const { page, last } = await start(t, { backups: { folders: [restore.history.folders[1]], partly: false } });
  await title(page, "Which backup?");
  await button(page, "Yesterday at 22:10").click();
  await title(page, "Pictures");
  await button(page, "Back").click();
  await title(page, "Which backup?");
  await button(page, "Back").click();
  await page.locator("#headline").waitFor();
  assert.deepEqual(last("backups"), { folder: "" });
});

test("photos are found by the name of their library, and never as a folder of Rootcellar", async (t) => {
  const library = restore.photos.folders[1].path;
  const { page, last } = await start(t, { backups: restore.photos, listBackup: restore.photosTop });
  await title(page, "Which folder?");
  const clean = async () => assert.ok(!(await page.locator("#past").textContent()).includes("Application Support"));
  await clean();
  await page.getByRole("button", { name: /^The Photos library/ }).click();
  await title(page, "Which backup?");
  await clean();
  await button(page, "Yesterday at 22:10").click();
  await title(page, "The Photos library");
  await clean();
  const text = await body(page);
  for (const part of ["2026", "photos.json", "not fetched yet are missing", "import them into Photos"]) assert.ok(text.includes(part), part);
  assert.deepEqual(last("listBackup").path, library);
  await button(page, "Get back all of it…").click();
  await title(page, "Where do you want the files?");
  await clean();
  await button(page, "Get the files back").click();
  await title(page, "Getting your files back");
  await clean();
  assert.equal(last("restore").path, library);
});

test("times are said as people say them, the newest first", async (t) => {
  const { page } = await start(t);
  await steps.times(page);
  const days = await page.locator("#past-days > li h2").allInnerTexts();
  assert.deepEqual(days.slice(0, 5), ["Today", "Yesterday", "Wednesday 30 December 2026", "Monday 28 December 2026", "Wednesday 23 December 2026"]);
  const times = (n) => page.locator("#past-days > li").nth(n).getByRole("button").allInnerTexts();
  assert.deepEqual(await times(0), ["11:46", "07:46"]);
  assert.deepEqual(await times(2), ["18:13:30", "18:13:00"]); // two in one minute are told apart
  assert.deepEqual(await times(3), ["09:05, done at 13:20"]); // as it took long
  assert.deepEqual(await times(4), ["22:00, done on Friday 25 December 2026 at 06:40"]);
  const before = await page.locator("#past-days > li").count();
  await button(page, "Show older backups").click();
  assert.ok(await page.locator("#past-days > li").count() > before);
  while (await button(page, "Show older backups").isVisible()) await button(page, "Show older backups").click();
  assert.equal(await page.locator("#past-days button").count(), restore.history.folders[0].backups.length);
});

test("browsing up and down, with the keyboard on what is new", async (t) => {
  const { page, last } = await start(t);
  await steps.browse(page);
  assert.equal(await focused(page), "past-title");
  await button(page, "Open Work").focus();
  await page.keyboard.press("Enter");
  await title(page, "Work");
  await button(page, "Open Plans").click();
  await title(page, "Plans");
  assert.deepEqual(await page.getByRole("navigation").getByRole("button").allInnerTexts(), ["Documents", "Work"]);
  await page.getByRole("navigation").getByRole("button", { name: "Documents" }).click();
  await title(page, "Documents");
  await button(page, "Open Work").click();
  await title(page, "Work");
  await button(page, "Back").click();
  await title(page, "Documents");
  assert.equal(last("listBackup").path, docs);
  // All of a folder, also the first one.
  await button(page, "Get back all of it…").click();
  await title(page, "Where do you want the files?");
  await button(page, "Get the files back").click();
  await title(page, "Getting your files back");
  assert.equal(last("restore").path, docs);
});

test("it can be seen that a folder opens, and its whole line does it", async (t) => {
  const { page, last } = await start(t);
  await steps.browse(page);
  const row = page.locator("#past-list > li").filter({ has: button(page, "Open Work") });
  assert.deepEqual(await row.getByRole("button").allInnerTexts(), ["Open", "Get back…"]);
  await row.locator(".words p").click();
  await title(page, "Work");
  assert.equal(last("listBackup").path, `${docs}/Work`);
  await button(page, "Back").click();
  await title(page, "Documents");
  // To get it back does not open it, and a file has nothing to open.
  await row.getByRole("button", { name: "Get back Work" }).click();
  await title(page, "Where do you want the files?");
  await button(page, "Back").click();
  await title(page, "Documents");
  const file = page.locator("#past-list > li:not(.opens)").first();
  assert.deepEqual(await file.getByRole("button").allInnerTexts(), ["Get back…"]);
});

test("a folder with very many files comes in parts, and can be searched", async (t) => {
  const many = Array.from({ length: 100002 }, (_, i) => ({ ...restore.top.entries[5], name: `file ${i}`, path: `${docs}/file ${i}` }));
  const { page, last } = await start(t, { listBackup: ({ find, from }) => {
    const found = many.filter((e) => e.name.includes(find));
    return { entries: found.slice(from, from + 200), total: many.length, found: found.length };
  } });
  await steps.browse(page);
  const rows = page.locator("#past-list > li");
  assert.equal(await rows.count(), 200);
  await page.getByText("200 of 100,002 are shown").waitFor();
  await button(page, "Show more").click();
  await page.getByText("400 of 100,002 are shown").waitFor();
  assert.equal(await rows.count(), 400);
  assert.equal(last("listBackup").from, 200);
  assert.equal(await focused(page), "Get back file 200"); // the first of the new ones
  await page.getByLabel("Find in this folder").fill("99999");
  await page.getByText("1 found").waitFor();
  assert.deepEqual([await rows.count(), last("listBackup").find], [1, "99999"]);
  assert.equal(await page.evaluate(() => document.activeElement.tagName), "INPUT");
  await page.getByLabel("Find in this folder").fill("nothing like it");
  await page.getByText("Nothing in this folder has that in its name").waitFor();
  await page.getByLabel("Find in this folder").fill("");
  await page.getByText("200 of 100,002 are shown").waitFor();
});

test("a slow answer shows that it works, and can be cancelled", async (t) => {
  let stop;
  const slow = () => new Promise((_, no) => { stop = () => no({ code: "cancelled", text: "This was stopped.", do: "" }); });
  let list = slow;
  const { page, count } = await start(t, { listBackup: (args) => list(args), cancelReading: () => { stop(); return null; } });
  await steps.times(page);
  await button(page, "Today at 11:46").click();
  await page.getByRole("progressbar").waitFor();
  await page.getByText("Opening the backup").first().waitFor();
  assert.ok((await page.textContent("#announce")).includes("Opening the backup"));
  await button(page, "Today at 07:46").click({ force: true }); // which does nothing meanwhile
  assert.equal(count("listBackup"), 1);
  await button(page, "Cancel").click();
  await page.getByRole("progressbar").waitFor({ state: "hidden" });
  await title(page, "Which backup?");
  assert.ok(await page.locator("#past-answer").isHidden());
  list = () => restore.top;
  await button(page, "Today at 07:46").click();
  await title(page, "Documents");
});

test("cancelled before there is a list", async (t) => {
  let stop;
  const { page } = await start(t, { backups: () => new Promise((_, no) => { stop = () => no({ code: "cancelled", text: "", do: "" }); }), cancelReading: () => { stop(); return null; } });
  await button(page, "Cancel").click();
  await page.locator("#headline").waitFor();
});

test("when the backups cannot be reached, it can be tried again", async (t) => {
  let answer = fail("not-reachable", "The backups cannot be reached now.", "Check that this computer is online. Then try again.");
  const { page } = await start(t, { backups: () => answer() });
  await page.getByRole("alert").getByText("cannot be reached now").waitFor();
  answer = () => restore.history;
  await button(page, "Try again").click();
  await title(page, "Which folder?");
});

test("some backups could not be read", async (t) => {
  const { page } = await start(t, { backups: { ...restore.history, partly: true } });
  await steps.times(page);
  await page.getByText("Some backups could not be read").waitFor();
});

test("another place is chosen in a dialog", async (t) => {
  let place = { place: "/Volumes/Disk/Files from 1 January 2027" };
  const { page, last } = await start(t, { restorePlace: ({ choose }) => (choose ? place : restore.place) });
  await steps.place(page);
  await button(page, "Choose another place…").click();
  await page.locator("#past-body").getByText("/Volumes/Disk/Files from 1 January 2027").last().waitFor();
  assert.equal(last("restorePlace").choose, true);
  place = null; // the person has closed it
  await button(page, "Choose another place…").click();
  await page.locator("#past-work").waitFor({ state: "hidden" });
  assert.ok((await page.locator("#past-body").textContent()).includes("/Volumes/Disk/Files"));
});

test("a restore that is stopped says what is left, and is never done", async (t) => {
  const { page, count } = await start(t);
  await steps.run(page);
  await button(page, "Stop").click();
  await page.getByRole("dialog").getByRole("button", { name: "Go on" }).click();
  assert.equal(count("cancelRestore"), 0);
  await button(page, "Stop").click();
  await page.getByRole("dialog").getByRole("button", { name: "Stop now" }).click();
  await title(page, "Not all of your files are back");
  const text = await body(page);
  for (const part of ["This was stopped before all was there.", "right size but wrong content", "/Users/anna/Desktop/Files from 1 January 2027 (not finished)"]) assert.ok(text.includes(part), part);
  assert.ok(!text.includes("Your files are back"));
  await button(page, "Open the folder").waitFor();
  // The same can be tried again without finding it once more.
  await button(page, "Try again").click();
  await title(page, "Where do you want the files?");
  assert.match(await body(page), /notes\.txt/);
  await button(page, "Get the files back").click();
  await title(page, "Getting your files back");
  assert.equal(count("restore"), 2);
});

test("what could not be restored is listed", async (t) => {
  const { page, run } = await start(t);
  await steps.run(page);
  run.now = restore.partly;
  await title(page, "Not all of your files are back");
  const text = await body(page);
  for (const part of ["Some of it could not be restored", "Documents/Work", "All in this folder may be missing", "Documents/<b>odd</b>.txt", "and 12 more", "choose another time"]) assert.ok(text.includes(part), part);
  assert.ok(!text.includes("Your files are back"));
  await button(page, "Choose another time").click();
  await title(page, "Which backup?");
});

test("a cleanup is no damage, and can be tried again", async (t) => {
  const { page, run } = await start(t);
  await steps.run(page);
  run.now = restore.cleanup;
  await title(page, "Not all of your files are back");
  assert.ok(!/damaged/.test(await body(page)));
  await button(page, "Try again").waitFor();
  assert.equal(await button(page, "Choose another time").count(), 0);
});

test("all is there, but the folder keeps its old name", async (t) => {
  const { page, run } = await start(t);
  await steps.run(page);
  run.now = restore.oldName;
  await title(page, "Your files are back");
  await page.getByText("The name of the folder could not be changed").waitFor();
});

test("what the system said about a place is under Details", async (t) => {
  const { page, run } = await start(t);
  await steps.run(page);
  run.now = restore.refused;
  await page.getByRole("alert").getByText("Rootcellar may not write there.").waitFor();
  assert.equal(await page.getByText("permission denied").isVisible(), false);
  await page.getByText("Details", { exact: true }).click();
  await page.getByText("permission denied").waitFor();
});

test("an empty folder in the backup says nothing about the folder itself", async (t) => {
  const { page } = await start(t, { listBackup: restore.empty });
  await steps.browse(page);
  const text = await body(page);
  for (const part of ["The backup has nothing in this folder", "only in the cloud"]) assert.ok(text.includes(part), part);
  assert.ok(!/was empty|how the folder was/.test(text));
});

test("computers are told apart when it is not known which is this one", async (t) => {
  const folders = ["0123456789", "abcdef"].map((c) => ({ ...restore.history.folders[0], computer: c.slice(0, 8) }));
  const { page } = await start(t, { backups: { folders, partly: false } });
  await title(page, "Which folder?");
  for (const name of ["Computer 01234567", "Computer abcdef"]) await page.getByText(name, { exact: true }).waitFor();
  await page.locator("#past-body button").first().click();
  await page.getByText("Made by computer 01234567").waitFor();
});

test("what is typed is looked for, whatever is pressed meanwhile", async (t) => {
  const many = Array.from({ length: 500 }, (_, i) => ({ ...restore.top.entries[5], name: `file ${i}`, path: `${docs}/file ${i}` }));
  let slow = null;
  const { page } = await start(t, { listBackup: async ({ find, from }) => {
    if (from) await new Promise((done) => { slow = done; });
    const found = many.filter((e) => e.name.includes(find));
    return { entries: found.slice(from, from + 200), total: many.length, found: found.length };
  } });
  await steps.browse(page);
  await page.getByLabel("Find in this folder").fill("499");
  await button(page, "Show more").click();
  await page.waitForTimeout(600); // longer than the pause after typing
  slow();
  await page.getByText("1 found").waitFor();
  assert.equal(await page.locator("#past-list > li").count(), 1);
});

test("when nothing was restored, the place can be chosen again", async (t) => {
  const { page, run, count } = await start(t);
  await steps.run(page);
  run.now = restore.nothing;
  await title(page, "Where do you want the files?");
  await page.getByRole("alert").getByText("only 20.1 GB is free").waitFor();
  assert.equal(count("restorePlace"), 2); // as the first place is used up
  run.now = restore.none;
  await button(page, "Get the files back").click();
  await title(page, "Getting your files back");
  assert.equal(count("restore"), 2);
});

test("a folder without files is not called done", async (t) => {
  const { page, run } = await start(t);
  await steps.run(page);
  run.now = restore.noFiles;
  await title(page, "The backup has no files there");
  assert.ok(!(await body(page)).includes("Your files are back"));
});

test("it is told when the room on the disk is not known", async (t) => {
  const { page, run } = await start(t);
  await steps.run(page);
  run.now = restore.roomUnknown;
  await page.getByText("It is not known if there is room").waitFor();
});

// The window can be hidden or load its page again while files are restored.
test("a restore that goes on is found again", async (t) => {
  for (const [state, heading] of [[restore.fetching, "Getting your files back"], [restore.partly, "Not all of your files are back"], [restore.done, "Your files are back"]]) {
    const { page, count } = await start(t, { restoring: state });
    await title(page, heading);
    assert.equal(count("backups"), 0);
  }
  const { page, count } = await start(t);
  await steps.run(page);
  await seen(page, "hidden");
  await page.waitForTimeout(300);
  const before = count("restoring");
  await page.waitForTimeout(2500);
  assert.equal(count("restoring"), before);
  await seen(page, "visible");
  await page.waitForTimeout(300);
  assert.ok(count("restoring") > before);
});

test("the day after, only the days are written anew", async (t) => {
  const { page, count } = await start(t);
  const sleep = async (day) => {
    await seen(page, "hidden");
    await page.clock.setFixedTime(new Date(`2027-01-0${day}T08:00:00+01:00`));
    await seen(page, "visible");
  };
  await title(page, "Which folder?");
  await sleep(2);
  await page.getByText("Newest backup: yesterday at 11:46").waitFor();
  await page.getByRole("button", { name: /^Documents/ }).click();
  assert.equal(await page.locator("#past-days h2").first().innerText(), "Yesterday");
  await sleep(3);
  await button(page, "Friday 1 January at 11:46").waitFor();
  await page.clock.setFixedTime(now);
  await sleep(1);
  await button(page, "Today at 11:46").click();
  await title(page, "Documents");
  await sleep(2);
  await page.getByText("began yesterday at 11:46").waitFor();
  await page.getByText("Changed yesterday at 10:02").waitFor();
  await button(page, "Get back notes.txt").click();
  await title(page, "Where do you want the files?");
  await button(page, "Choose another place…").click();
  const asked = count("restorePlace");
  await sleep(3);
  await page.getByText("From the backup that began Friday 1 January at 11:46").waitFor();
  assert.deepEqual([count("backups"), count("restorePlace")], [1, asked]);
});

test("how the last restore went does not come back in the middle of the next", async (t) => {
  const { page, run, count } = await start(t);
  await steps.run(page);
  run.now = restore.done;
  await button(page, "Get more files back").click();
  await title(page, "Which folder?");
  assert.equal(count("forgetOutcome"), 1);
  assert.equal(run.now, restore.none);
});

test("no answer while files are restored is no end", async (t) => {
  let answer = () => restore.fetching;
  const { page } = await start(t, { restoring: () => answer() });
  await title(page, "Getting your files back");
  answer = fail("no-answer", "nobody");
  await page.getByText("The window gets no answer from Rootcellar").waitFor();
  answer = () => restore.done;
  await title(page, "Your files are back");
});

test("a replaced computer gets its files before the backups start", async (t) => {
  const { run, answers } = good({ overview: states.none, chooseFile: { name: "for anna.rootcellar" }, openSetup: setup.preview, useSetup: setup.others, backups: restore.others, leaveSetup: null });
  const { page } = await open(t, answers, usual);
  await button(page, "Use a setup file…").click();
  await button(page, "Choose file…").click();
  await page.getByLabel("Password").fill("abcd");
  await button(page, "Open").click();
  await button(page, "Use this setup").click();
  await button(page, "Get files back first").click();
  await title(page, "Which backup?");
  assert.match(await body(page), /Made by another computer/);
  await button(page, "Tuesday 29 December 2026 at 12:04").click();
  await button(page, "Get back all of it…").click();
  await button(page, "Get the files back").click();
  await title(page, "Getting your files back");
  run.now = restore.done;
  await title(page, "Your files are back");
  await button(page, "Done").click();
  const setupTitle = page.locator("#setup-title");
  await setupTitle.getByText("Are all your files back?").waitFor();
  await button(page, "Get more files back").waitFor();
  await button(page, "Start backups").click();
  await setupTitle.getByText("Ready to start").waitFor();
});

test("a setup that is not finished can give files back too", async (t) => {
  const { page } = await open(t, good({ overview: states.unfinished, backups: restore.others }).answers, usual);
  await button(page, "Get files back…").click();
  await title(page, "Which backup?");
  await button(page, "Back").click();
  await page.locator("#begin-title").getByText("The setup is not finished").waitFor();
  const none = await open(t, good({ overview: states.none }).answers, usual);
  assert.equal(await button(none.page, "Get files back…").count(), 0);
});

test("several computers and odd names are told apart, and are text", async (t) => {
  const { page } = await start(t, { backups: restore.odd, listBackup: restore.oddFolder, restorePlace: { place: "/a/<img src=x onerror=alert(1)>" } });
  await title(page, "Which folder?");
  const text = await page.locator("#past-body").textContent();
  for (const part of ["Another computer (3f2a9c01)", "Another computer (77aa0102)", "<img src=x onerror=alert(1)>"]) assert.ok(text.includes(part), part);
  const none = async () => { assert.equal(await page.locator("#past :is(img, b, i, script)").count(), 0); await noneTooWide(page); };
  await none();
  // A short name is whole where there is room.
  assert.equal(await page.evaluate(() => Array.from(document.querySelectorAll("#past .strong > .seen > *")).filter((e) => e.scrollWidth > e.clientWidth).length), 0);
  await page.locator("#past-body button").first().click();
  await title(page, "Which backup?");
  await none();
  await page.locator("#past-days button").first().click();
  await page.locator("#past-list").waitFor();
  await none();
  await page.getByRole("button", { name: /^Get back "quotes"/ }).click();
  await title(page, "Where do you want the files?");
  await none();
});

test("with the keyboard only", async (t) => {
  const { page } = await start(t);
  const press = async (name) => {
    for (let i = 0; i < 40; i++) {
      await page.keyboard.press("Tab");
      const [at, marked] = await page.evaluate(() => [document.activeElement.ariaLabel || document.activeElement.textContent, getComputedStyle(document.activeElement).outlineStyle !== "none"]);
      if (!at.startsWith(name)) continue;
      assert.ok(marked, `${name} has no mark`);
      await page.keyboard.press("Enter");
      return;
    }
    assert.fail(`${name} was not reached`);
  };
  await title(page, "Which folder?");
  await press("Documents");
  await title(page, "Which backup?");
  await press("Yesterday at 19:02");
  await title(page, "Documents");
  await press("Open Work");
  await title(page, "Work");
  await press("Get back offer.pdf");
  await title(page, "Where do you want the files?");
  await press("Get the files back");
  await title(page, "Getting your files back");
});

// Each page with the answers that lead there.
const show = (state) => async (page, run) => { await steps.run(page); run.now = state; };
const pages = {
  "1-folders": [(page) => title(page, "Which folder?")],
  "1-reading": [(page) => page.getByRole("progressbar").waitFor(), { backups: () => new Promise(() => {}) }],
  "1-offline": [(page) => page.getByRole("alert").waitFor(), { backups: fail("not-reachable", "The backups cannot be reached now.", "Check that this computer is online. Then try again.") }],
  "1-others": [(page) => title(page, "Which folder?"), { backups: restore.odd }],
  "2-times": [steps.times],
  "3-browse": [steps.browse],
  "3-browse-within": [async (page) => { await steps.browse(page); await button(page, "Open Work").click(); await title(page, "Work"); }],
  "3-odd": [async (page) => { await steps.times(page); await button(page, "Today at 11:46").click(); await page.locator("#past-list").waitFor(); }, { listBackup: restore.oddFolder }],
  "3-many": [steps.browse, { listBackup: { ...restore.top, total: 100002, found: 100002 } }],
  "3-empty": [steps.browse, { listBackup: restore.empty }],
  "4-place": [steps.place],
  "4-place-no-room": [async (page, run) => { await show(restore.nothing)(page, run); await page.getByRole("alert").waitFor(); }],
  "5-looking": [show(restore.looking)],
  "5-fetching": [async (page, run) => { await show(restore.fetching)(page, run); await page.getByText("1.2 GB of").waitFor(); }],
  "5-room-unknown": [async (page, run) => { await show(restore.roomUnknown)(page, run); await page.getByText("It is not known").waitFor(); }],
  "5-stop": [async (page) => { await steps.run(page); await button(page, "Stop").click(); }],
  "6-done": [async (page, run) => { await show(restore.done)(page, run); await title(page, "Your files are back"); }],
  "6-partly": [async (page, run) => { await show(restore.partly)(page, run); await title(page, "Not all of your files are back"); }],
  "6-cleanup": [async (page, run) => { await show(restore.cleanup)(page, run); await title(page, "Not all of your files are back"); }],
  "6-old-name": [async (page, run) => { await show(restore.oldName)(page, run); await title(page, "Your files are back"); }],
  "6-stopped": [async (page, run) => { await show(restore.stopped)(page, run); await title(page, "Not all of your files are back"); }],
  "6-no-files": [async (page, run) => { await show(restore.noFiles)(page, run); await title(page, "The backup has no files there"); }],
};

test("each page can be read and fits, also with large text", async (t) => {
  for (const colorScheme of ["light", "dark"]) {
    for (const [name, [go, answers]] of Object.entries(pages)) {
      const { page, run } = await start(t, answers, { colorScheme, viewport: { width: 560, height: 420 } });
      await go(page, run);
      assert.deepEqual(await tooPale(page), [], `${name}, ${colorScheme}`);
      await page.evaluate(() => document.documentElement.style.setProperty("--size", "26px"));
      await noneTooWide(page);
    }
  }
});

test("pictures of getting files back", { skip: !process.env.PICTURES }, async (t) => {
  for (const colorScheme of ["light", "dark"]) {
    for (const [name, [go, answers]] of Object.entries(pages)) {
      const { page, run } = await start(t, answers, { colorScheme });
      await go(page, run);
      await page.screenshot({ path: path.join(process.env.PICTURES, `restore-${name}-${colorScheme}.png`) });
    }
  }
});
