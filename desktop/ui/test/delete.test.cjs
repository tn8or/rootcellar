// SPDX-License-Identifier: MPL-2.0

// The pages for deleting old backups. See page.test.cjs for how to run it.
const assert = require("node:assert/strict");
const path = require("node:path");
const { test } = require("node:test");
const { endIsClear, noneTooWide, open, tooPale } = require("./helper.cjs");
const { folders, restore, states, within } = require("./server.cjs");

const usual = { now: new Date("2027-01-01T12:30:00+01:00"), timezoneId: "Europe/Copenhagen" };
const code = "ABCD-EFGH-IJKL-MNOP-QRST-UVWX-YZ23";
const fail = (code, text, what = "") => () => { throw { code, text, do: what }; };
const button = (page, name) => page.getByRole("button", { name, exact: true });
const title = (page, text) => page.locator("#past-title").getByText(text, { exact: true }).waitFor();
const rows = (page) => page.locator("#past-body .rows > li");
const tryOut = (page) => page.getByRole("button", { name: /^Try out/ });

async function start(t, answers, options) {
  const opened = await open(t, { overview: states.ok, folders: folders.settings, unsaved: null, within, leaveRestore: null, cancelReading: null,
    oldBackups: restore.old, deleteBackups: restore.deleted, ...answers }, { ...usual, ...options });
  await opened.page.locator("#change").click();
  await opened.page.locator("#edit-folders").waitFor();
  return opened;
}

async function list(t, answers, options) {
  const opened = await start(t, answers, options);
  await opened.page.getByText("Advanced", { exact: true }).click();
  await button(opened.page, "Delete old backups…").click();
  await title(opened.page, "Delete old backups");
  await opened.page.locator("#past-work").waitFor({ state: "hidden" });
  return opened;
}

test("it is not seen before a person looks for it", async (t) => {
  const { page } = await start(t);
  assert.ok(await page.locator("#delete-old").isHidden());
  await page.getByText("Advanced", { exact: true }).click();
  assert.ok(await page.locator("#delete-old").isVisible());
});

test("deletes the backups of one folder, with the recovery code", async (t) => {
  let answer = fail("wrong-code", "That is not the recovery code of these backups.", "Try again.");
  const { page, calls, count } = await list(t, { deleteBackups: () => answer() });
  assert.ok(await page.locator("#edit").isHidden());
  // What is still backed up is shown, and cannot be chosen.
  assert.match(await rows(page).nth(0).innerText(), /Documents[^]*34 backups, from[^]*Still backed up/);
  assert.equal(await rows(page).nth(0).getByRole("button").count(), 0);
  assert.match(await rows(page).nth(1).innerText(), /Try out[^]*12 backups, from 28 December 2026 at[^]*to yesterday at/);
  assert.match(await rows(page).nth(2).innerText(), /Documents[^]*Another computer[^]*1 backup, from 17 December/);

  await tryOut(page).click();
  await title(page, "Delete these backups for good?");
  assert.match(await page.innerText("#past"), /cannot be undone[^]*\/Users\/anna\/Desktop\/Try out[^]*12 backups/);
  assert.equal(count("deleteBackups"), 0);
  const field = page.getByLabel("Recovery code");
  assert.equal(await field.getAttribute("type"), "password");
  await field.fill("wrong");
  await button(page, "Delete 12 backups").click();
  await page.locator("#past-answer").getByText("That is not the recovery code").waitFor();
  assert.ok(await field.evaluate((at) => at === document.activeElement));
  answer = () => restore.deleted;
  await field.fill(code);
  await button(page, "Delete 12 backups").click();
  await title(page, "The backups are deleted");
  assert.deepEqual(calls.findLast((c) => c.name === "deleteBackups").args, { id: restore.old.folders[1].id, code });
  assert.match(await page.innerText("#past"), /12 backups are deleted[^]*within a week/);
  assert.ok(!(await page.content()).includes(code));
  assert.ok(!await page.locator("#past-main").evaluate((at) => at.classList.contains("danger")));
  await button(page, "Done").click();
  await page.locator("#edit-folders").waitFor(); // where the person came from
  assert.ok(await page.locator("#past").isHidden());
});

test("Enter in the field deletes nothing", async (t) => {
  const { page, count } = await list(t);
  await tryOut(page).click();
  await page.getByLabel("Recovery code").fill(code);
  await page.keyboard.press("Enter");
  await button(page, "Back").click();
  await title(page, "Delete old backups");
  assert.equal(count("deleteBackups"), 0);
});

test("another computer may still need its backups", async (t) => {
  const { page } = await list(t);
  await rows(page).nth(2).getByRole("button").click();
  await page.getByText("it loses all its backups of this folder").waitFor();
  assert.ok(await button(page, "Delete 1 backup").isVisible());
});

test("changes that are not saved are not lost", async (t) => {
  const { page, count } = await start(t);
  await button(page, "Remove Pictures").click();
  await page.getByText("Advanced", { exact: true }).click();
  await button(page, "Delete old backups…").click();
  await page.getByText("You have changes here that are not saved.").waitFor();
  assert.ok(await page.locator("#edit").isVisible());
  assert.equal(count("oldBackups"), 0);
});

test("what goes wrong is told", async (t) => {
  await t.test("the list", async (t) => {
    let answer = fail("not-reachable", "The backups cannot be reached now.");
    const { page } = await list(t, { oldBackups: () => answer() });
    await page.getByText("The backups cannot be reached now.").waitFor();
    answer = () => ({ folders: [], partly: false });
    await button(page, "Try again").click();
    await page.getByText("There are no backups.").waitFor();
  });
  await t.test("some cannot be read", async (t) => {
    const { page } = await list(t, { oldBackups: { ...restore.old, partly: true } });
    await page.getByText("nothing can be deleted now").waitFor();
    assert.equal(await page.locator("#past-body button").count(), 0);
  });
  await t.test("a backup runs", async (t) => {
    const { page } = await list(t, { deleteBackups: fail("locked", "The backups are in use just now.") });
    await tryOut(page).click();
    await page.getByLabel("Recovery code").fill(code);
    await button(page, "Delete 12 backups").click();
    await page.getByText("The backups are in use just now.").waitFor();
    assert.equal(await page.getByLabel("Recovery code").inputValue(), code); // to try again
  });
  await t.test("the cleanup is paused", async (t) => {
    const { page } = await list(t, { deleteBackups: { count: 12, paused: true } });
    await tryOut(page).click();
    await page.getByLabel("Recovery code").fill(code);
    await button(page, "Delete 12 backups").click();
    await page.getByText("paused because of damage").waitFor();
  });
});

test("it can be read in light and dark, and fits", async (t) => {
  for (const colorScheme of ["light", "dark"]) {
    for (const width of [860, 480]) {
      const { page } = await list(t, {}, { colorScheme, viewport: { width, height: 720 }, deviceScaleFactor: 2 });
      const look = async (name) => {
        assert.deepEqual(await tooPale(page), [], `${name} ${colorScheme}`);
        await noneTooWide(page);
        await endIsClear(page);
        await page.evaluate(() => { document.querySelector("main").scrollTop = 0; });
        if (process.env.PICTURES && width === 860) await page.screenshot({ path: path.join(process.env.PICTURES, `${name}-${colorScheme}.png`) });
      };
      await look("delete-list");
      await tryOut(page).click();
      await title(page, "Delete these backups for good?");
      await look("delete-confirm");
    }
  }
});
