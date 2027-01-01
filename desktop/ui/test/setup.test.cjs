// SPDX-License-Identifier: MPL-2.0

// The pages for the first start with a setup file. See page.test.cjs for how to run it.
const assert = require("node:assert/strict");
const path = require("node:path");
const { test } = require("node:test");
const { noneTooWide, open, tooPale } = require("./helper.cjs");
const { about, setup, states } = require("./server.cjs");

const password = "abcd-efgh-2345-6723";
const file = "for anna.rootcellar";
const installed = { state: "opened", noFullAccess: false, noShare: false, restarts: false };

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
    ...more,
  };
}

const fail = (code, text, what) => () => { throw { code, text, do: what }; };
const button = (page, name) => page.getByRole("button", { name, exact: true });
const title = (page, name) => page.getByRole("heading", { level: 1, name, exact: true }).waitFor();
const windows = { ...about, system: "windows", accent: "rgb(0,95,184)" };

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
  for (const part of ["recovery code", "Delete it", file]) assert.ok(last.includes(part), part);
  await button(page, "Show my backups").click();
  await title(page, states.ok.headline);
  const did = calls.map((c) => c.name).filter((name) => !["about", "ready", "overview"].includes(name));
  assert.deepEqual(did, ["chooseFile", "openSetup", "useSetup", "install", "finish"]);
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

test("another computer has backups", async (t) => {
  const { page } = await open(t, good({ useSetup: setup.others }));
  await until(page, "use");
  await title(page, "Another computer has backups here");
  assert.ok((await page.innerText("#setup")).includes("1 January 2027 at 12:04"));
  await button(page, "Get files back first").click();
  await title(page, "Get your files back");
  const text = await page.innerText("#setup");
  for (const command of setup.others.others.commands) assert.ok(text.includes(command), command);
  await button(page, "Back").click();
  await button(page, "Start backups now").click();
  await title(page, "Ready to start");
  await button(page, "Back").click();
  await button(page, "Get files back first").click();
  await button(page, "My files are back").click();
  await title(page, "Ready to start");
});

test("Windows is not allowed to install, and then is", async (t) => {
  let answer = fail("cancelled", "Windows was not allowed to install Rootcellar. Nothing was changed.", "Press the button again, and answer Yes when Windows asks.");
  let overview = states.none;
  const { page } = await open(t, good({ about: windows, openSetup: setup.converted, overview: () => overview, install: () => answer() }));
  await until(page, "preview");
  assert.ok((await page.innerText("#setup")).includes("Your whole home folder is backed up instead"));
  await steps.use(page);
  await title(page, "Ready to start");
  assert.ok((await page.innerText("#setup")).includes("can read every file"));
  await steps.start(page);
  await page.getByRole("alert").getByText("Nothing was changed").waitFor();
  answer = () => { overview = states.starting; return { ...installed, state: "starting", noFullAccess: true }; };
  await button(page, "Try again").click();
  await title(page, "Your backups have started"); // as only a Mac has the page about the access
});

test("the last page does not say that all is well when it is not", async (t) => {
  for (const state of [states.rejected, states.stopped, states.unknown]) {
    let overview = states.none;
    const { page } = await open(t, good({ overview: () => overview, install: () => { overview = state; return { ...installed, state: "waiting" }; } }));
    await until(page, "start");
    await title(page, "Rootcellar is set up");
    assert.ok((await page.innerText("#setup")).includes("not all is well yet"));
    assert.ok(!(await page.innerText("#setup")).includes("have started"));
  }
});

const comeBack = (page) => page.evaluate(() => dispatchEvent(new Event("focus")));

test("the access on a Mac", async (t) => {
  let access = { known: true, granted: false };
  let overview = states.none;
  const { page, calls, count } = await open(t, good({ overview: () => overview, install: () => { overview = states.access; return { ...installed, noFullAccess: true }; }, access: () => access }), { clock: true });
  await until(page, "start");
  await title(page, "Let Rootcellar read all your files");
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
  const { page } = await open(t, good({ overview: () => overview, install: () => { overview = states.access; return { ...installed, noFullAccess: true }; } }));
  await until(page, "start");
  await button(page, "Later").click();
  await title(page, "Your backups have started");
  assert.ok((await page.innerText("#setup")).includes("macOS still keeps some files"));
  await button(page, "Show my backups").click();
  await title(page, states.access.headline);
  await button(page, "Give access").click();
  await title(page, "Let Rootcellar read all your files");
  await button(page, "Later").click();
  await title(page, states.access.headline);
});

test("the app opens again in its new place", async (t) => {
  const { page, count } = await open(t, good({ install: { ...installed, restarts: true } }), { clock: true });
  await until(page, "start");
  await title(page, "Rootcellar opens again…");
  assert.equal(await page.getByRole("button").count(), 0);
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
  await title(page, "Another computer has backups here");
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
  const others = { others: { folder: "/a/<img src=x onerror=alert(1)>", when: "<b>now</b>", commands: ["<i>1</i>", "<i>2</i>"] } };
  const { page } = await open(t, good({ chooseFile: { name: "<script>alert(1)</script>.rootcellar" }, openSetup: setup.odd, useSetup: others }));
  await until(page, "password");
  const none = async () => assert.equal(await page.locator("#setup :is(img, b, i, script)").count(), 0);
  await none();
  await steps.preview(page);
  await none();
  await page.getByText("The exact rules").click();
  await noneTooWide(page);
  await steps.use(page);
  await none();
  await button(page, "Get files back first").click();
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
    { openSetup: fail("wrong-password", "The password does not open the file.", "Check it and try again. It is not the recovery code. If it does not help, the file may be damaged: ask the person who made it to send it once more, or to make a new one.") }],
  "4-preview": [(page) => until(page, "preview")],
  "4-preview-windows": [(page) => until(page, "preview"), { openSetup: setup.converted, about: windows }],
  "4-preview-works": [async (page) => { await until(page, "use"); await page.getByRole("progressbar").waitFor(); }, { useSetup: () => new Promise(() => {}) }],
  "4-preview-offline": [async (page) => { await until(page, "use"); await page.getByRole("alert").waitFor(); },
    { useSetup: fail("not-reachable", "The setup is in place, but this computer cannot reach the place for the backups.", "Check the network. Then try again.") }],
  "5-others": [async (page) => { await until(page, "use"); await title(page, "Another computer has backups here"); }, { useSetup: setup.others }],
  "5-restore": [async (page) => { await until(page, "use"); await button(page, "Get files back first").click(); }, { useSetup: setup.others }],
  "6-start": [async (page) => { await until(page, "use"); await title(page, "Ready to start"); }],
  "6-start-windows": [async (page) => { await until(page, "use"); await title(page, "Ready to start"); }, { about: windows }],
  "7-access": [async (page) => { await until(page, "start"); await title(page, "Let Rootcellar read all your files"); }, { install: { ...installed, noFullAccess: true } }],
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
