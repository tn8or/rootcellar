// SPDX-License-Identifier: MPL-2.0

// The pages for the first start with a setup file. See page.test.cjs for how to run it.
const assert = require("node:assert/strict");
const path = require("node:path");
const { test } = require("node:test");
const { endIsClear, noneTooWide, open, seen, tooPale } = require("./helper.cjs");
const { about, restore, setup, states } = require("./server.cjs");

const password = "abcd-efgh-2345-6723";
const file = "for anna.rootcellar";
const installed = { state: "opened", noFullAccess: false, noShare: false, app: "", restarts: false };

// good has what Go answers when all is well. The state is ok when it was installed.
function good(more = {}) {
  let overview = states.none;
  return {
    overview: () => overview,
    chooseFile: { name: file },
    dropFile: ({ name }) => ({ name }),
    openSetup: setup.preview,
    useSetup: { others: null },
    install: () => { overview = states.ok; return installed; },
    access: { known: true, granted: false },
    placed: { app: "", other: "", version: "", before: "" },
    ...more,
  };
}

const fail = (code, text, what) => () => { throw { code, text, do: what }; };
const button = (page, name) => page.getByRole("button", { name, exact: true });
// fresh is a state without any backup yet, as at a first start.
const fresh = (state) => ({ ...state, folders: state.folders.map((folder) => ({ ...folder, lastBackup: "never" })) });
const title = (page, name) => page.getByRole("heading", { level: 1, name, exact: true }).waitFor();
const windows = { ...about, system: "windows" };

// The way through the pages, each by its name.
const steps = {
  file: async (page) => { await page.getByRole("button", { name: "Use a setup file" }).click(); await title(page, "Open your setup file"); },
  password: async (page) => { await button(page, "Choose file…").click(); await title(page, "Type the password of the file"); },
  preview: async (page) => { await page.getByLabel("Password").fill(password); await button(page, "Open").click(); await title(page, "This will be backed up"); },
  use: (page) => button(page, "Use this setup").click(),
  start: (page) => button(page, "Start backups").click(),
};

async function until(page, last) {
  for (const [name, step] of Object.entries(steps)) {
    await step(page);
    if (name === last) return;
  }
}

test("from the file to the backups", async (t) => {
  const { page, calls } = await open(t, good());
  await until(page, "file");
  assert.equal(await page.evaluate(() => document.activeElement.textContent), "Choose file…");
  await steps.password(page);
  assert.ok((await page.innerText("#setup-body")).includes(file));
  await steps.preview(page);
  assert.equal(await page.getByText("Caches, which").isVisible(), false);
  await page.getByText("Not backed up: 5 kinds of files").click();
  const text = await page.innerText("#setup");
  for (const part of ["/Users/anna/Documents", "the server example.com, with the account u12345", "Caches", "*.iso"]) assert.ok(text.includes(part), part);
  assert.ok((await page.locator("#setup .card li").nth(1).innerText()).includes("Not on this computer"));
  await page.getByText("The exact rules").click();
  assert.ok((await page.innerText("#setup pre")).includes("/Users/anna/.Trash"));
  await steps.use(page);
  await title(page, "Ready to start");
  await steps.start(page);
  await title(page, "Your backups have started");
  const last = await page.innerText("#setup");
  for (const part of ["recovery code", "Delete it", `“${file}”`]) assert.ok(last.includes(part), part);
  await button(page, "Show my backups").click();
  await title(page, states.ok.headline);
  const did = calls.map((c) => c.name).filter((name) => !["about", "ready", "overview", "suggestions"].includes(name));
  assert.deepEqual(did, ["chooseFile", "openSetup", "useSetup", "install", "placed", "finish"]);
  assert.deepEqual(calls.find((c) => c.name === "openSetup").args, { password });
});

test("the password is only on its page", async (t) => {
  const { page, calls } = await open(t, good());
  await until(page, "password");
  const field = page.getByLabel("Password");
  await field.fill(password);
  assert.equal(await field.getAttribute("type"), "password");
  await button(page, "Show").click();
  assert.equal(await field.getAttribute("type"), "text");
  assert.equal(await page.evaluate(() => document.activeElement.id), "password");
  await button(page, "Hide").click();
  assert.equal(await field.getAttribute("type"), "password");
  const handle = await field.elementHandle();
  await page.keyboard.press("Enter");
  await title(page, "This will be backed up");
  const left = () => page.evaluate((p) => document.documentElement.outerHTML.includes(p) || Array.from(document.querySelectorAll("input")).some((i) => i.value.includes(p)) ||
    JSON.stringify([localStorage, sessionStorage, location.href]).includes(p), password);
  assert.equal(await handle.evaluate((e) => e.value), ""); // also where it is no longer shown
  assert.equal(await left(), false);
  await button(page, "Back").click();
  assert.equal(await page.getByLabel("Password").inputValue(), "");
  await page.getByLabel("Password").fill(password);
  const again = await page.getByLabel("Password").elementHandle();
  await button(page, "Back").click();
  await title(page, "Open your setup file");
  assert.equal(await again.evaluate((e) => e.value), "");
  for (const call of calls) if (call.name !== "openSetup") assert.ok(!JSON.stringify(call).includes(password), call.name);
});

test("a wrong password, and a file that is none", async (t) => {
  let answer = fail("wrong-password", "The password does not open the file.", "Check it and try again.");
  const { page, count } = await open(t, good({ openSetup: () => answer() }));
  await until(page, "password");
  await page.getByLabel("Password").fill("wrong");
  await button(page, "Open").click();
  await page.getByRole("alert").getByText("Check it and try again.").waitFor();
  assert.deepEqual(await page.evaluate(() => [document.activeElement.id, document.activeElement.selectionStart, document.activeElement.selectionEnd]), ["password", 0, 5]);
  assert.equal(await page.getByLabel("Password").getAttribute("aria-invalid"), "true");
  const [box, told] = await Promise.all([page.locator("#password").boundingBox(), page.getByRole("alert").boundingBox()]);
  assert.ok(told.y - (box.y + box.height) < 30, "it is not just below the field");
  assert.equal(count("openSetup"), 1);
  answer = fail("not-a-setup", "The file is damaged or not complete.", "Ask the person who made the file.");
  await button(page, "Open").click();
  await title(page, "Open your setup file"); // as another password does not help
  assert.ok((await page.getByRole("alert").innerText()).includes("damaged"));
});

// drop is what the browser does with files that are dragged to the window.
const drop = (page, files) => page.evaluate((files) => {
  const data = new DataTransfer();
  for (const { name, text } of files) data.items.add(new File([text], name));
  for (const type of ["dragover", "drop"]) document.querySelector("main").dispatchEvent(new DragEvent(type, { dataTransfer: data, bubbles: true, cancelable: true }));
}, files);

test("a file is dropped on the window", async (t) => {
  const { page, calls } = await open(t, good({ dropFile: ({ name, text }) => (text === "sealed" ? { name } : fail("not-a-setup", "This is not a setup file from Rootcellar.", "Choose another one.")()) }));
  await drop(page, [{ name: "a <b>.rootcellar", text: "sealed" }]); // on the first page
  await title(page, "Type the password of the file");
  assert.ok((await page.innerText("#setup-body")).includes("a <b>.rootcellar"));
  assert.deepEqual(calls.filter((c) => c.name === "dropFile").map((c) => c.args), [{ name: "a <b>.rootcellar", text: "sealed" }]);
  await drop(page, [{ name: "letter", text: "dear me" }]);
  await page.getByRole("alert").getByText("Choose another one.").waitFor();
  await title(page, "Open your setup file");
  await drop(page, [{ name: "a", text: "sealed" }, { name: "b", text: "sealed" }]);
  await page.getByText("only one file").waitFor();
  const before = calls.length;
  await drop(page, [{ name: "a film", text: "x".repeat((1 << 20) + 1) }]);
  await page.getByText("This is not a setup file").waitFor();
  assert.ok(!calls.slice(before).some((c) => c.name === "dropFile"));
  await button(page, "Choose file…").click();
  await title(page, "Type the password of the file");
});

test("nothing that is dropped on the state is opened", async (t) => {
  const { page, count } = await open(t, { overview: states.ok });
  await drop(page, [{ name: "a", text: "sealed" }]);
  await page.waitForTimeout(200);
  assert.equal(count("dropFile"), 0);
  assert.ok(await page.locator("#status").isVisible());
});

test("nobody chooses a file", async (t) => {
  const { page } = await open(t, good({ chooseFile: { name: "" } }));
  await until(page, "file");
  await button(page, "Choose file…").click();
  await page.waitForTimeout(200);
  await title(page, "Open your setup file");
  assert.equal(await page.getByRole("alert").isVisible(), false);
  await button(page, "Back").click();
  await title(page, "Welcome to Rootcellar");
});

test("no connection, and then again", async (t) => {
  let answer = fail("not-reachable", "The setup is in place, but this computer cannot reach the place for the backups.", "Check the network. Then try again.");
  const { page } = await open(t, good({ useSetup: () => answer() }));
  await until(page, "use");
  await page.getByRole("alert").getByText("Check the network.").waitFor();
  answer = () => ({ others: null });
  await button(page, "Try again").click();
  await title(page, "Ready to start");
});

test("what takes long shows it, and can be cancelled", async (t) => {
  let stop;
  const { page, count } = await open(t, good({
    useSetup: () => new Promise((_, no) => { stop = () => no({ code: "cancelled", text: "stopped", do: "" }); }),
    cancel: () => stop(),
  }));
  await until(page, "use");
  assert.ok(await page.getByRole("progressbar").isVisible());
  assert.ok((await page.textContent("#announce")).includes("Putting the setup in place"));
  assert.equal(await button(page, "Use this setup").getAttribute("aria-disabled"), "true");
  await button(page, "Use this setup").click({ force: true }); // which does nothing more
  await button(page, "Back").click({ force: true });
  await button(page, "Cancel").click();
  await page.getByRole("alert").getByText("Stopped.").waitFor();
  assert.deepEqual([count("useSetup"), count("cancel")], [1, 1]);
  assert.equal(await page.getByRole("progressbar").isVisible(), false);
  assert.equal(await page.evaluate(() => document.activeElement.id), "setup-main"); // as Cancel is gone
});

test("opening the file can be cancelled", async (t) => {
  let stop;
  const { page } = await open(t, good({
    openSetup: () => new Promise((_, no) => { stop = () => no({ code: "cancelled", text: "stopped", do: "" }); }),
    cancel: () => stop(),
  }));
  await until(page, "password");
  await page.getByLabel("Password").fill(password);
  await button(page, "Open").click();
  await button(page, "Cancel").click();
  await page.getByRole("progressbar").waitFor({ state: "hidden" });
  await title(page, "Type the password of the file");
  assert.equal(await page.getByRole("alert").isVisible(), false);
});

test("another computer has backups", async (t) => {
  const { page } = await open(t, good({ useSetup: setup.others, restoring: restore.none, backups: restore.others, leaveRestore: null, leaveSetup: null }));
  await until(page, "use");
  await title(page, "Does this computer replace another one?");
  assert.ok((await page.innerText("#setup")).includes("1 January 2027 at 12:04"));
  await button(page, "Restore files first").click();
  // The pages for restoring files take over, and give the way back. See restore.test.cjs.
  await page.locator("#past-title").getByText("Which backup?").waitFor();
  assert.ok(await page.locator("#setup").isHidden());
  await button(page, "Back").click();
  await title(page, "Does this computer replace another one?");
  await button(page, "Start backups now").click();
  await title(page, "Ready to start");
  await button(page, "Back").click();
  await title(page, "Does this computer replace another one?");
  await button(page, "Later").click();
  await page.locator("#headline, #begin-title").filter({ visible: true }).first().waitFor();
});

test("the Photos library is called by its name", async (t) => {
  const { page } = await open(t, good({ openSetup: { ...setup.preview, folders: [{ path: "photos", missing: false }] }, useSetup: { others: { ...setup.others.others, folder: "photos" } } }));
  await until(page, "preview");
  assert.ok((await page.locator("#setup").textContent()).includes("Photos library"));
  await steps.use(page);
  await title(page, "Does this computer replace another one?");
  assert.ok((await page.locator("#setup").textContent()).includes("Photos library"));
});

test("Windows is not allowed to install, and then is", async (t) => {
  let answer = fail("cancelled", "Windows was not allowed to install Rootcellar. Nothing was changed.", "Press the button again, and answer Yes when Windows asks.");
  let overview = states.none;
  const { page } = await open(t, good({ about: windows, openSetup: setup.converted, overview: () => overview, install: () => answer() }));
  await until(page, "preview");
  assert.ok((await page.innerText("#setup")).includes("Your whole home folder is backed up instead"));
  await steps.use(page);
  await title(page, "Ready to start");
  assert.ok((await page.innerText("#setup")).includes("can read all files on this computer"));
  await steps.start(page);
  await page.getByRole("alert").getByText("Nothing was changed").waitFor();
  answer = () => { overview = fresh(states.starting); return { ...installed, state: "starting", noFullAccess: true }; };
  await button(page, "Try again").click();
  await title(page, "Rootcellar is set up"); // as only a Mac has the page about the access
  assert.ok((await page.innerText("#setup")).includes("The first backup begins by itself"));
});

test("the last page does not promise a first backup that is there", async (t) => {
  for (const [from, all] of [[states.starting, true], [states.starting, false], [states.access, true]]) {
    const overview = structuredClone(from);
    for (const folder of overview.folders) Object.assign(folder, { lastBackup: "1 January 2027 at 12:04 (12 minutes ago)", progress: null });
    if (!all) overview.folders[0].lastBackup = "never";
    const { page } = await open(t, { overview, about: { ...about, setup: true }, access: { known: true, granted: true } });
    await title(page, all ? "Your backups have started" : "Rootcellar is set up");
    assert.equal((await page.innerText("#setup")).includes("The first backup begins by itself"), !all);
  }
});

test("the last page does not say that all is well when it is not", async (t) => {
  for (const [state, said] of [[states.rejected, "not all is well yet"], [states.stopped, "not all is well yet"], [states.offline, "not all is well yet"],
    [states.unknown, "cannot tell yet"], [fresh(states.starting), "The first backup begins by itself"]]) {
    let overview = states.none;
    const { page } = await open(t, good({ overview: () => overview, install: () => { overview = state; return { ...installed, state: "waiting" }; } }));
    await until(page, "start");
    await title(page, "Rootcellar is set up");
    const text = await page.innerText("#setup");
    assert.ok(text.includes(said), text);
    assert.ok(!/have started|is made now/.test(text), text);
  }
  // "ok" means that there is a backup, so the first one is not made now.
  for (const [state, now] of [[states.working, true], [states.ok, false]]) {
    const { page } = await open(t, { overview: state, about: { ...about, setup: true }, access: { known: true, granted: true } });
    await title(page, "Your backups have started");
    assert.equal((await page.innerText("#setup")).includes("is made now"), now);
  }
});

test("back from the start, when the setup is in place", async (t) => {
  for (const refused of [false, true]) {
    let overview = states.none;
    const { page, count } = await open(t, good({ overview: () => overview, useSetup: () => { overview = states.missing; return { others: null }; }, resumeSetup: { others: null },
      install: fail("cancelled", "Windows was not allowed to install Rootcellar. Nothing was changed.", "Press the button again.") }));
    await until(page, refused ? "start" : "use");
    await title(page, "Ready to start");
    if (refused) await page.getByRole("alert").getByText("Nothing was changed").waitFor();
    await button(page, "Back").click();
    await title(page, states.missing.headline);
    await button(page, "Start backups").click(); // without the file and its password
    await title(page, "Ready to start");
    assert.deepEqual([count("resumeSetup"), count("openSetup")], [1, 1]);
  }
});

const applications = "/Applications/Rootcellar.app";
const ownApplications = "/Users/anna/Applications/Rootcellar.app";

test("where the app is, and another copy that is not used", async (t) => {
  const placed = { app: ownApplications, other: applications, version: "version 0.1.42", before: "version 0.1.40" };
  const answers = { about: { ...about, setup: true }, access: { known: true, granted: false }, placed };
  const { page } = await open(t, { ...answers, overview: states.working });
  await title(page, "Let Rootcellar read all your files");
  await page.getByText(`choose ${ownApplications}`).waitFor();
  const other = `There is another copy, which does not make your backups: ${applications}`;
  await page.getByText(other).waitFor();
  assert.ok(!(await page.innerText("#setup")).includes("the Applications folder"));
  await button(page, "Later").click();
  await title(page, "Your backups have started");
  await page.getByText(other).waitFor();
  await page.getByText("Version 0.1.42 was installed in place of version 0.1.40").waitFor();
  // From the state too, and without an answer nothing is said about it.
  for (const [answer, seen] of [[placed, 1], [fail("other", "no", ""), 0]]) {
    const { page } = await open(t, { overview: states.access, placed: answer });
    await button(page, "Give access").click();
    await title(page, "Let Rootcellar read all your files");
    if (seen) await page.getByText(other).waitFor();
    await page.waitForTimeout(200);
    assert.equal(await page.getByText(other).count(), seen);
  }
  const again = await open(t, good({ install: { ...installed, app: ownApplications, restarts: true } }));
  await until(again.page, "start");
  await again.page.getByText(`It is now here: ${ownApplications}. It goes on from there.`).waitFor();
});

test("a newer one is installed", async (t) => {
  const text = "Version 0.1.50 of Rootcellar is installed on this computer, and this one is version 0.1.42.";
  const kept = { ...installed, state: "kept", app: applications };
  for (const [name, newer, answer, next] of [["Keep the newer one", "keep", { ...kept, restarts: true }, "Rootcellar opens again…"],
    ["Keep the newer one", "keep", kept, "Open the newer Rootcellar"], ["Keep the newer one", "keep", installed, "Your backups have started"],
    ["Use this one instead", "replace", installed, "Your backups have started"]]) {
    let overview = states.none;
    const { page, calls } = await open(t, good({ overview: () => overview, install: (args) => {
      if (!args.newer) fail("newer-installed", text, "")();
      overview = states.ok;
      return answer;
    } }));
    await until(page, "start");
    await title(page, "A newer Rootcellar is here already");
    assert.ok((await page.innerText("#setup")).includes(text));
    assert.equal(await page.locator("#setup-main").innerText(), "Keep the newer one");
    await button(page, name).click();
    await title(page, next);
    assert.deepEqual(calls.filter((c) => c.name === "install").map((c) => c.args.newer), ["", newer]);
  }
});

test("an update", async (t) => {
  const new42 = { ...installed, version: "version 0.1.42", before: "version 0.1.13" };
  let overview = states["older-version"];
  const { page, calls, count } = await open(t, { overview: () => overview, leaveSetup: null, install: () => { overview = states.ok; return new42; } });
  await button(page, "Update…").click();
  await title(page, "Update Rootcellar");
  assert.equal(count("install"), 0);
  assert.equal(count("resumeSetup"), 0);
  await button(page, "Update now").click();
  await title(page, states.ok.headline);
  await page.getByText("Version 0.1.42 makes your backups now.").waitFor();
  assert.deepEqual(calls.filter((c) => c.name === "install").map((c) => c.args), [{ newer: "", update: true }]);
});

test("an update does not stop a backup without asking", async (t) => {
  let overview = { ...states["older-version"], folders: states.working.folders };
  const { page, count } = await open(t, { overview: () => overview, leaveSetup: null, install: () => { overview = states.starting; return { ...installed, state: "starting", version: "version 0.1.42" }; } });
  await button(page, "Update…").click();
  await button(page, "Update now").click();
  await page.getByText("A backup of Documents runs now. It stops for a moment").waitFor();
  assert.equal(count("install"), 0);
  await button(page, "Back").click();
  await title(page, states["older-version"].headline);
  await button(page, "Update…").click();
  await button(page, "Update now").click();
  await button(page, "Stop the backup and update").click();
  await title(page, states.starting.headline);
  await page.getByText("Version 0.1.42 is installed, and is starting.").waitFor();
  assert.equal(count("install"), 1);
});

test("an update that goes another way", async (t) => {
  const overview = states["older-version"];
  const app = applications;
  for (const [answer, seen] of [[{ ...installed, app, restarts: true }, `The newest one is here: ${app}.`], [fail("does-not-start", "It does not start.", "The log tells why."), "It does not start."]]) {
    const { page } = await open(t, { overview, install: answer });
    await button(page, "Update…").click();
    await button(page, "Update now").click();
    await page.getByText(seen).waitFor();
  }
  const { page, calls } = await open(t, { overview, about: windows, leaveSetup: null,
    install: ({ newer }) => (newer ? { ...installed, state: "kept", app } : fail("newer-installed", "Another one is newer.", "")()) });
  await button(page, "Update…").click();
  await page.getByText("Windows asks if you allow that.").waitFor();
  await button(page, "Update now").click();
  await title(page, "A newer Rootcellar is here already");
  await button(page, "Back").click();
  await title(page, "Update Rootcellar");
  await button(page, "Update now").click();
  await button(page, "Keep the newer one").click();
  await page.getByText("open that one").waitFor();
  assert.ok(calls.filter((c) => c.name === "install").every((c) => c.args.update));
});

test("what the file and its password open is not kept", async (t) => {
  const { page, count } = await open(t, good(), { clock: true });
  await until(page, "preview");
  await button(page, "Back").click();
  await title(page, "Type the password of the file");
  await page.waitForTimeout(100);
  assert.equal(count("forgetOpened"), 1);
  const field = page.getByLabel("Password");
  await field.fill(password);
  await seen(page, "hidden"); // as to look it up in a mail
  await page.clock.runFor(60000);
  await seen(page, "visible");
  await page.clock.runFor(600000);
  assert.equal(await field.inputValue(), password);
  await seen(page, "hidden");
  await page.clock.runFor(301000);
  assert.equal(await field.inputValue(), "");
  await seen(page, "visible");
  await page.getByRole("alert").getByText("Type it again").waitFor();
  await field.fill(password);
  await button(page, "Open").click();
  await title(page, "This will be backed up");
  await seen(page, "hidden");
  await page.clock.runFor(301000);
  await title(page, "Type the password of the file");
  await seen(page, "visible");
  assert.equal(count("forgetOpened"), 2);
});

const comeBack = (page) => page.evaluate(() => dispatchEvent(new Event("focus")));

test("the access on a Mac", async (t) => {
  let access = { known: true, granted: false };
  let overview = states.none;
  const { page, calls, count } = await open(t, good({ overview: () => overview, install: () => { overview = states.access; return { ...installed, noFullAccess: true }; }, access: () => access }), { clock: true });
  await until(page, "start");
  await title(page, "Let Rootcellar read all your files");
  assert.ok(!/have started|Everything else/.test(await page.innerText("#setup"))); // which is not known here
  await comeBack(page); // from elsewhere, so the background job is left alone
  await button(page, "Open System Settings").click();
  await page.waitForTimeout(200);
  assert.equal(count("openAccess"), 1);
  await comeBack(page);
  await page.getByRole("alert").getByText("does not have the access yet").waitFor();
  assert.deepEqual(calls.filter((c) => c.name === "access" && c.args.again).length, 1);
  await comeBack(page);
  await page.waitForTimeout(200);
  assert.equal(calls.filter((c) => c.name === "access" && c.args.again).length, 1);
  access = { known: true, granted: true };
  await page.clock.runFor(3100); // it shows by itself
  await title(page, "Rootcellar can read all your files");
  overview = states.ok;
  await button(page, "Continue").click();
  await title(page, "Your backups have started");
});

test("the access is for later", async (t) => {
  let overview = states.none;
  const { page } = await open(t, good({ overview: () => overview, install: () => { overview = fresh(states.access); return { ...installed, noFullAccess: true }; } }));
  await until(page, "start");
  await button(page, "Later").click();
  await title(page, "Rootcellar is set up");
  assert.ok((await page.innerText("#setup")).includes("macOS still keeps some files"));
  await button(page, "Show my backups").click();
  await title(page, states.access.headline);
  await button(page, "Give access").click();
  await title(page, "Let Rootcellar read all your files");
  await button(page, "Later").click();
  await title(page, states.access.headline);
});

test("the first backup waits for the access", async (t) => {
  let overview = states.none;
  const { page, count } = await open(t, good({ overview: () => overview, install: () => { overview = states.waits; return { ...installed, noFullAccess: true, waits: true }; },
    withoutAccess: () => { overview = fresh(states.access); return null; } }));
  await until(page, "start");
  await page.getByText("The first backup waits until then").waitFor();
  assert.ok(!(await button(page, "Later").isVisible()));
  await button(page, "Back up without it").click();
  await title(page, "Rootcellar is set up");
  assert.equal(count("withoutAccess"), 1);

  // The state has the same choice, and a way back that decides nothing.
  const later = await open(t, { overview: states.waits });
  await title(later.page, states.waits.headline);
  assert.equal(await later.page.getByText("Waiting for Full Disk Access").count(), 2);
  if (process.env.PICTURES) await later.page.screenshot({ path: `${process.env.PICTURES}/waits.png` });
  await button(later.page, "Give access").click();
  await button(later.page, "Back up without it").waitFor();
  if (process.env.PICTURES) await later.page.screenshot({ path: `${process.env.PICTURES}/waits-access.png` });
  await button(later.page, "Back").click();
  await title(later.page, states.waits.headline);
  assert.equal(later.count("withoutAccess"), 0);
});

test("the app opens again in its new place", async (t) => {
  const { page, count } = await open(t, good({ install: { ...installed, restarts: true } }), { clock: true });
  await until(page, "start");
  await title(page, "Rootcellar opens again…");
  assert.equal(await page.locator("#setup").getByRole("button").count(), 0);
  const before = count("access");
  await page.clock.runFor(10000);
  assert.equal(count("access"), before);

  // The one that opens goes on with the last pages. It does not stay empty if that takes long.
  const slow = await open(t, { overview: states.ok, about: { ...about, setup: true }, access: () => new Promise(() => {}) });
  await title(slow.page, "Almost done");
  await slow.page.waitForTimeout(200);
  assert.equal(slow.count("ready"), 1);
  for (const [granted, next] of [[true, "Your backups have started"], [false, "Let Rootcellar read all your files"]]) {
    const { page } = await open(t, { overview: states.ok, about: { ...about, setup: true }, access: { known: true, granted } });
    await title(page, next);
    assert.ok((await page.innerText("#setup")).length > 0 && !(await page.locator("#status").isVisible()));
  }
});

test("the app was closed before the start", async (t) => {
  let answer = () => setup.others;
  const { page, count } = await open(t, { ...good(), overview: states.missing, resumeSetup: () => answer() });
  await button(page, "Start backups").click();
  await title(page, "Does this computer replace another one?");
  await page.reload();
  await title(page, states.missing.headline);
  answer = fail("not-a-setup", "The setup on this computer can no longer open the backups.", "Open the setup file that you were given once more.");
  await button(page, "Start backups").click();
  await page.getByRole("alert").getByText("once more").waitFor();
  assert.equal(count("resumeSetup"), 2);
  await button(page, "Open a setup file").click();
  await title(page, "Open your setup file");
  await button(page, "Back").click();
  await title(page, states.missing.headline);
});

test("names are text on these pages too", async (t) => {
  const others = { others: { folder: "/a/<img src=x onerror=alert(1)>", when: "<b>now</b>" } };
  const { page } = await open(t, good({ chooseFile: { name: "<script>alert(1)</script>.rootcellar" }, openSetup: setup.odd, useSetup: others }));
  await until(page, "password");
  const none = async () => assert.equal(await page.locator("#setup :is(img, b, i, script)").count(), 0);
  await none();
  await steps.preview(page);
  await none();
  await page.getByText("Not backed up: 1 kind of files").click();
  await page.getByText("The exact rules").click();
  await noneTooWide(page);
  await steps.use(page);
  await none();
});

test("with the keyboard only, from the first page to the last", async (t) => {
  const { page } = await open(t, good());
  const press = async (name) => {
    for (let i = 0; i < 12; i++) {
      await page.keyboard.press("Tab");
      const [at, marked] = await page.evaluate(() => [document.activeElement.textContent, getComputedStyle(document.activeElement).outlineStyle !== "none"]);
      if (at !== name) continue;
      assert.ok(marked, `${name} has no mark`);
      await page.keyboard.press("Enter");
      return;
    }
    assert.fail(`${name} was not reached`);
  };
  await press("Use a setup file…");
  await title(page, "Open your setup file");
  await page.keyboard.press("Space"); // the button has the keyboard already
  await title(page, "Type the password of the file");
  await page.keyboard.type(password);
  await page.keyboard.press("Enter");
  await title(page, "This will be backed up");
  assert.equal(await page.evaluate(() => document.activeElement.id), "setup-title"); // which is read out
  await press("Use this setup");
  await title(page, "Ready to start");
  await press("Start backups");
  await title(page, "Your backups have started");
});

// Each page with the answers that lead there.
const pages = {
  "1-welcome": [() => {}],
  "2-file": [(page) => until(page, "file")],
  "2-file-wrong": [async (page) => { await until(page, "file"); await button(page, "Choose file…").click(); await page.getByRole("alert").waitFor(); },
    { chooseFile: fail("not-a-setup", "This is not a setup file from Rootcellar.", "Choose the file that you were given. If this is the one, ask the person who made it to send it once more.") }],
  "3-password": [(page) => until(page, "password")],
  "3-password-wrong": [async (page) => { await until(page, "password"); await page.getByLabel("Password").fill("abcd"); await button(page, "Open").click(); await page.getByRole("alert").waitFor(); },
    { openSetup: fail("wrong-password", "The password does not open the file.", "Check it and try again. It is not the recovery code.") }],
  "4-preview": [(page) => until(page, "preview")],
  "4-preview-windows": [(page) => until(page, "preview"), { openSetup: setup.converted, about: windows }],
  "4-preview-works": [async (page) => { await until(page, "use"); await page.getByRole("progressbar").waitFor(); }, { useSetup: () => new Promise(() => {}) }],
  "4-preview-offline": [async (page) => { await until(page, "use"); await page.getByRole("alert").waitFor(); },
    { useSetup: fail("not-reachable", "The setup is in place, but this computer cannot reach the place for the backups.", "Check the network. Then try again.") }],
  "5-others": [async (page) => { await until(page, "use"); await title(page, "Does this computer replace another one?"); }, { useSetup: setup.others }],
  "6-start": [async (page) => { await until(page, "use"); await title(page, "Ready to start"); }],
  "6-start-windows": [async (page) => { await until(page, "use"); await title(page, "Ready to start"); }, { about: windows }],
  "7-access": [async (page) => { await until(page, "start"); await title(page, "Let Rootcellar read all your files"); }, { install: { ...installed, noFullAccess: true } }],
  "7-access-waits": [async (page) => { await until(page, "start"); await page.getByText("The first backup waits").waitFor(); }, { install: { ...installed, noFullAccess: true, waits: true } }],
  "6-newer": [async (page) => { await until(page, "start"); await title(page, "A newer Rootcellar is here already"); },
    { install: fail("newer-installed", "Version 0.1.50 of Rootcellar is installed on this computer, and this one is version 0.1.42.", "") }],
  "7-access-other": [async (page) => { await until(page, "start"); await page.getByText("There is another copy").waitFor(); },
    { install: { ...installed, noFullAccess: true }, placed: { app: ownApplications, other: applications, version: "", before: "" } }],
  "8-done-offline": [(page) => title(page, "Rootcellar is set up"), { overview: states.offline, about: { ...windows, setup: true } }],
  "8-done": [async (page) => { await until(page, "start"); await title(page, "Your backups have started"); }],
};

test("each page can be read and fits, also with large text", async (t) => {
  for (const colorScheme of ["light", "dark"]) {
    for (const [name, [go, answers]] of Object.entries(pages)) {
      const { page } = await open(t, good(answers), { colorScheme, viewport: { width: 560, height: 420 } });
      await go(page);
      assert.deepEqual(await tooPale(page), [], `${name}, ${colorScheme}`);
      await page.evaluate(() => document.documentElement.style.setProperty("--size", "26px"));
      await noneTooWide(page);
      await endIsClear(page);
    }
  }
});

test("pictures of the setup", { skip: !process.env.PICTURES }, async (t) => {
  for (const colorScheme of ["light", "dark"]) {
    for (const [name, [go, answers]] of Object.entries(pages)) {
      const { page } = await open(t, good(answers), { colorScheme });
      await go(page);
      await page.screenshot({ path: path.join(process.env.PICTURES, `setup-${name}-${colorScheme}.png`) });
    }
  }
});
