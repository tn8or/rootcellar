// SPDX-License-Identifier: MPL-2.0

// The pages for a first setup without a file. See page.test.cjs for how to run it.
const assert = require("node:assert/strict");
const path = require("node:path");
const { test } = require("node:test");
const { endIsClear, noneTooWide, open, seen, tooPale } = require("./helper.cjs");
const { about, folders, setup, states, within } = require("./server.cjs");

const installed = { state: "opened", noFullAccess: false, noShare: false, app: "", restarts: false };
const fail = (code, text, what) => { throw { code, text, do: what }; };
const rejected = () => fail("key-rejected", "The server does not let this computer log in yet.", "Add the key of this computer to the server.");
const button = (page, name) => page.getByRole("button", { name, exact: true });
const title = (page, name) => page.getByRole("heading", { level: 1, name, exact: true }).waitFor();
const code = setup.code.code;

// good is a Storage Box that lets this computer in after installKey.
function good(more = {}) {
  let overview = states.none;
  let allowed = false;
  return {
    overview: () => overview,
    begunSetup: setup.begun,
    pickPlace: { path: "/Volumes/Backup disk" },
    setPlace: ({ place }) => ({ server: setup.onServer, bucket: setup.inBucket }[place.kind] ?? setup.onDisk),
    askServer: setup.offered,
    ownKey: setup.key,
    installKey: () => { allowed = true; },
    checkPlace: () => (allowed ? { hasBackups: false } : rejected()),
    folders: setup.home,
    pickFolder: folders.picked,
    within,
    saveFolders: { state: "not-installed" },
    newCode: setup.code,
    confirmCode: ({ code: typed }) => (typed === code ? { others: null } : fail("wrong-code", "That is not the recovery code that was shown.", "Check it and try again.")),
    joinBackups: setup.others,
    copyText: null, openHelp: null, approveServer: null, unsaved: null, leaveSetup: null, finish: null,
    install: () => { overview = states.ok; return installed; },
    access: { known: true, granted: true },
    placed: { app: "", other: "", version: "", before: "", own: true },
    ...more,
  };
}
const onDisk = (more = {}) => good({ checkPlace: { hasBackups: false }, ...more });

const steps = {
  place: async (page) => { await button(page, "Set up this computer…").click(); await title(page, "Where should the backups go?"); },
  server: async (page) => { await page.getByLabel("Server", { exact: true }).fill("u12345.your-storagebox.de"); await button(page, "Continue").click(); await title(page, "Is this the right server?"); await button(page, "It is the same").waitFor(); },
  key: async (page) => { await button(page, "It is the same").click(); await title(page, "Let this computer log in"); await button(page, "Add the key").waitFor(); },
  folders: async (page) => { await page.getByLabel("Password for u12345").fill("secret"); await button(page, "Add the key").click(); await title(page, "What should be backed up?"); await button(page, "Add a folder…").waitFor(); },
  mail: async (page) => { await button(page, "Continue").click(); await title(page, "Do you want a mail when a backup fails?"); await page.getByRole("switch").waitFor(); },
  code: async (page) => { await button(page, "Continue").click(); await title(page, "Keep your recovery code"); await button(page, "I have kept it").waitFor(); },
  type: async (page) => { await button(page, "I have kept it").click(); await title(page, "Type the recovery code"); },
  ready: async (page) => { await page.getByLabel("Recovery code").fill(code); await button(page, "Continue").click(); await title(page, "Ready to start"); },
};
async function until(page, last, before = async () => {}) {
  for (const [name, step] of Object.entries(steps)) {
    await step(page);
    await before(name);
    if (name === last) return;
  }
}
async function disk(page) {
  await steps.place(page);
  await page.getByLabel("A disk or a network folder").check();
  await button(page, "Choose…").click();
  await page.getByText("/Volumes/Backup disk").first().waitFor();
  await button(page, "Continue").click();
  await title(page, "What should be backed up?");
  await button(page, "Add a folder…").waitFor();
}

test("a Storage Box, from nothing to the backups", async (t) => {
  const { page, calls } = await open(t, good());
  await until(page, "ready");
  await button(page, "Start backups").click();
  await title(page, "Your backups have started");
  const last = await page.innerText("#setup");
  assert.ok(last.includes("recovery code") && !last.includes("setup file"), last);
  await button(page, "Show my backups").click();
  await title(page, states.ok.headline);
  const did = calls.map((c) => c.name).filter((name) => !["about", "ready", "overview", "suggestions"].includes(name));
  assert.deepEqual(did, ["begunSetup", "setPlace", "askServer", "approveServer", "checkPlace", "ownKey", "installKey", "checkPlace", "folders", "saveFolders", "folders", "newCode", "confirmCode", "install", "placed", "finish"]);
  const args = (name) => calls.find((c) => c.name === name).args;
  // The account is in the name of the server.
  assert.deepEqual(args("setPlace"), { place: { kind: "server", host: "u12345.your-storagebox.de", user: "u12345", port: 0, path: "backup" } });
  assert.deepEqual(args("approveServer"), { fingerprint: setup.offered.fingerprint });
  assert.deepEqual(args("installKey"), { password: "secret" });
  for (const call of calls) if (call.name !== "installKey") assert.ok(!JSON.stringify(call).includes("secret"), call.name);
});

test("a disk", async (t) => {
  const { page, calls, count } = await open(t, onDisk());
  await steps.place(page);
  await page.getByLabel("A disk or a network folder").check();
  await button(page, "Continue").click();
  await page.getByText("Choose a disk or a folder first.").waitFor();
  assert.equal(count("setPlace"), 0);
  await button(page, "Choose…").click();
  await button(page, "Choose another…").waitFor();
  await button(page, "Continue").click();
  await title(page, "What should be backed up?");
  assert.equal(count("askServer"), 0);
  assert.deepEqual(calls.find((c) => c.name === "setPlace").args.place.path, ""); // Go knows it

  // Back shows what was chosen, and it need not be chosen again.
  await button(page, "Add a folder…").waitFor();
  await button(page, "Back").click();
  await title(page, "Where should the backups go?");
  assert.ok(await page.getByLabel("A disk or a network folder").isChecked());
  await button(page, "Continue").click();
  await title(page, "What should be backed up?");
  assert.equal(count("setPlace"), 1);
});

test("a bucket", async (t) => {
  let wrong = true;
  const { page, calls, count } = await open(t, onDisk({ checkPlace: () => (wrong ? fail("access-key", "The storage does not accept the access key.", "Go back, and type it again.") : { hasBackups: false }) }));
  await steps.place(page);
  await page.getByLabel("Cloud storage (S3)").check();
  await button(page, "How to make one at Cloudflare").click();
  assert.deepEqual(calls.findLast((c) => c.name === "openHelp").args, { what: "accessKeys" });
  const secret = page.getByLabel("Secret access key");
  assert.equal(await secret.getAttribute("type"), "password");
  await page.getByLabel("Address of the storage").fill("https://s3.example.com");
  await page.getByLabel("Bucket", { exact: true }).fill("laptop");
  await page.getByLabel("Access key ID").fill("INVENTEDKEYID");
  await secret.fill("hunter2");
  await button(page, "Continue").click();
  await page.getByText("Go back, and type it again.").waitFor();
  const place = { kind: "bucket", host: "https://s3.example.com", user: "", port: 0, path: "backup", bucket: "laptop", keyId: "INVENTEDKEYID", secret: "hunter2" };
  assert.deepEqual(calls.findLast((c) => c.name === "setPlace").args.place, place);

  // What was typed is there again, but not the secret.
  await button(page, "Back").click();
  await title(page, "Where should the backups go?");
  assert.equal(await page.getByLabel("Bucket", { exact: true }).inputValue(), "laptop");
  assert.equal(await secret.inputValue(), "");
  await page.getByText("Leave this empty to keep it.").waitFor();
  wrong = false;
  await button(page, "Continue").click();
  await title(page, "What should be backed up?");
  assert.deepEqual(calls.findLast((c) => c.name === "setPlace").args.place, { ...place, secret: "" });
  assert.equal(count("askServer") + count("ownKey"), 0);
});

test("the secret of a bucket is not kept where nobody sees it", async (t) => {
  const { page } = await open(t, onDisk(), { clock: true });
  await steps.place(page);
  await page.getByLabel("Cloud storage (S3)").check();
  await page.getByLabel("Secret access key").fill("hunter2");
  await seen(page, "hidden");
  await page.clock.fastForward(6 * 60000);
  await seen(page, "visible");
  assert.equal(await page.getByLabel("Secret access key").inputValue(), "");
});

test("what is typed for a server", async (t) => {
  let wrong = true;
  const { page, calls, count } = await open(t, good({ setPlace: () => (wrong ? fail("bad-place", "This is not the name of a server.", "Type only the name.") : setup.onServer) }));
  await steps.place(page);
  const host = page.getByLabel("Server", { exact: true });
  const user = page.getByLabel("User name");
  await host.fill("u12345-sub1.your-storagebox.de");
  assert.equal(await user.inputValue(), "u12345-sub1");
  await user.fill("mine");
  await host.fill("u2.your-storagebox.de");
  assert.equal(await user.inputValue(), "mine"); // what the person has typed stays
  await page.getByText("More choices").click();
  await page.getByLabel("Port").fill("ssh");
  await button(page, "Continue").click();
  await page.getByText("This is not a port.").waitFor();
  assert.equal(count("setPlace"), 0);
  await page.getByLabel("Port").fill("2222");
  await page.getByLabel("Folder on the server").fill("anna");
  await page.keyboard.press("Enter");
  await page.getByText("This is not the name of a server.").waitFor();
  assert.equal(await host.inputValue(), "u2.your-storagebox.de");
  wrong = false;
  await button(page, "Continue").click();
  await title(page, "Is this the right server?");
  assert.deepEqual(calls.findLast((c) => c.name === "setPlace").args.place, { kind: "server", host: "u2.your-storagebox.de", user: "mine", port: 2222, path: "anna" });
});

test("the server does not answer, and then it does", async (t) => {
  let there = false;
  const { page, count } = await open(t, good({ askServer: () => (there ? setup.offered : fail("not-reachable", "The server does not answer.", "Check its name.")) }));
  await steps.place(page);
  await page.getByLabel("Server", { exact: true }).fill("u12345.your-storagebox.de");
  await button(page, "Continue").click();
  await page.getByText("Check its name.").waitFor();
  assert.equal(await button(page, "It is the same").count(), 0);
  there = true;
  await button(page, "Try again").click();
  await page.getByText(setup.offered.fingerprint).waitFor();
  assert.equal(count("approveServer"), 0);
  await button(page, "Open Hetzner’s list").click();
  assert.equal(count("approveServer"), 0);
  assert.equal(count("openHelp"), 1);
});

test("the key, with a wrong password and by hand", async (t) => {
  let allowed = false;
  const { page, calls, count } = await open(t, good({
    installKey: () => fail("wrong-password", "The server does not accept the password.", "Try another."),
    checkPlace: () => (allowed ? { hasBackups: false } : rejected()),
  }));
  await until(page, "key");
  const password = page.getByLabel("Password for u12345");
  assert.equal(await password.getAttribute("type"), "password");
  await password.fill("guess");
  await page.keyboard.press("Enter");
  await page.getByText("Try another.").waitFor();
  await page.getByText("I add the key myself").click();
  assert.ok((await page.innerText("#setup-body")).includes(setup.key.line));
  await button(page, "Copy").click();
  await page.getByText("Copied.").waitFor();
  assert.deepEqual(calls.findLast((c) => c.name === "copyText").args, { what: "key" });
  await button(page, "I have added it").click();
  await page.getByText("does not let this computer log in yet").waitFor();
  allowed = true;
  const before = count("checkPlace");
  await button(page, "I have added it").click();
  await title(page, "What should be backed up?");
  assert.equal(count("checkPlace"), before + 1);
});

test("the password is not kept where nobody sees it", async (t) => {
  const { page } = await open(t, good(), { clock: true });
  await until(page, "key");
  await page.getByLabel("Password for u12345").fill("secret");
  await seen(page, "hidden");
  await page.clock.fastForward(6 * 60000);
  await seen(page, "visible");
  assert.equal(await page.getByLabel("Password for u12345").inputValue(), "");
  await title(page, "Let this computer log in");
});

test("another server gets the key by hand", async (t) => {
  const { page } = await open(t, good({ ownKey: { ...setup.key, canInstall: false }, askServer: { ...setup.offered, storageBox: false } }));
  await until(page, "server");
  assert.equal(await button(page, "Open Hetzner’s list").count(), 0);
  await button(page, "It is the same").click();
  await page.getByText(setup.key.line).waitFor();
  assert.equal(await page.locator("#setup input").count(), 0);
});

test("the folders", async (t) => {
  const { page, calls, count } = await open(t, onDisk());
  await disk(page);
  const rows = page.locator("#setup .card li");
  assert.equal(await rows.count(), 1);
  assert.ok((await rows.innerText()).includes("Your home folder"));
  await button(page, "Add a folder…").click();
  await rows.nth(1).waitFor();
  await button(page, "Remove Your home folder").click();
  await rows.locator("select").selectOption("1h");
  await rows.getByRole("button").click();
  assert.equal(await rows.count(), 0);
  await button(page, "Continue").click();
  await page.getByText("Add at least one folder.").waitFor();
  assert.equal(count("saveFolders"), 0);
  await button(page, "Add a folder…").click();
  await rows.first().waitFor();
  await steps.mail(page);
  await steps.code(page);
  const { change, version, use } = calls.find((c) => c.name === "saveFolders").args;
  assert.deepEqual(change, { add: [{ path: folders.picked.path, every: "24h", exclude: [] }], remove: ["~"], every: {}, exclude: { add: [], remove: [] }, excludeIn: {}, cloudFiles: null, onBattery: null, photos: null, mail: null });
  assert.deepEqual([version, use], ["1", true]);
});

const switchOn = (page) => page.getByRole("switch", { name: "Send me a mail when a backup fails" });

test("mail, for who wants it", async (t) => {
  let wrong = true;
  const { page, calls, count } = await open(t, onDisk({
    folders: () => ({ ...setup.home, version: String(count("saveFolders") + 1) }),
    testMail: () => { if (wrong) fail("mail-failed", "The mail was not sent: the mail server rejects the login", "Check the user name and the password."); },
  }));
  await disk(page);
  await steps.mail(page);
  assert.ok(!await switchOn(page).isChecked());
  assert.equal(await page.getByLabel("Your mail address").isVisible(), false);
  await switchOn(page).check();
  await button(page, "Continue").click();
  await page.getByText("Type your mail address first.").waitFor();

  // The address tells the rest, until something else is typed.
  const [host, user] = [page.getByLabel("Mail server"), page.getByLabel("User name")];
  await page.getByLabel("Your mail address").fill("anna@gmail.com");
  assert.deepEqual([await host.inputValue(), await user.inputValue()], ["smtp.gmail.com", "anna@gmail.com"]);
  await page.getByText("Gmail needs an app password").waitFor();
  await page.getByLabel("Your mail address").fill("anna@example.com");
  assert.deepEqual([await host.inputValue(), await user.inputValue()], ["", "anna@example.com"]);
  await button(page, "Send a test mail").click();
  await page.getByText("The mail server is missing.").waitFor();
  assert.equal(count("testMail"), 0);
  await host.fill("mail.example.com");
  await user.fill("anna");
  await page.getByLabel("Your mail address").fill("anna@icloud.com");
  assert.deepEqual([await host.inputValue(), await user.inputValue()], ["mail.example.com", "anna"]);

  await page.getByLabel("Password").fill("mail secret");
  await button(page, "Send a test mail").click();
  await page.getByText("rejects the login").waitFor();
  wrong = false;
  await button(page, "Send a test mail").click();
  await page.locator(".note", { hasText: "A test mail was sent to anna@icloud.com." }).waitFor();
  const mail = { enabled: true, to: "anna@icloud.com", from: "", host: "mail.example.com", port: 0, user: "anna", password: "mail secret" };
  assert.deepEqual(calls.findLast((c) => c.name === "testMail").args, { mail });
  await steps.code(page);
  const saved = calls.filter((c) => c.name === "saveFolders").map((c) => c.args);
  assert.deepEqual([saved[1].change.mail, saved[1].version], [mail, "2"]);
  assert.ok(!(await page.evaluate(() => document.documentElement.outerHTML)).includes("mail secret"));
  await button(page, "Back").click();
  await title(page, "Do you want a mail when a backup fails?");
});

test("the recovery code", async (t) => {
  const { page, count } = await open(t, onDisk());
  await disk(page);
  await steps.mail(page);
  await steps.code(page);
  const shown = await page.innerText("#setup");
  assert.ok(shown.includes(code) && shown.includes(setup.code.address));
  await steps.type(page);
  assert.ok(!(await page.evaluate(() => document.documentElement.outerHTML)).includes(code)); // or it could be copied from there
  await page.getByLabel("Recovery code").fill("nonsense");
  await button(page, "Continue").click();
  await page.getByText("That is not the recovery code that was shown.").waitFor();
  await button(page, "Back").click();
  await page.getByText(code).waitFor();
  assert.equal(count("newCode"), 1); // the same one
  await steps.type(page);
  await steps.ready(page);
  assert.ok(!(await page.evaluate(() => document.documentElement.outerHTML)).includes(code));
});

test("backups that are there already", async (t) => {
  const { page, calls, count } = await open(t, onDisk({ checkPlace: { hasBackups: true } }));
  await steps.place(page);
  await page.getByLabel("A disk or a network folder").check();
  await button(page, "Choose…").click();
  await button(page, "Choose another…").waitFor();
  await button(page, "Continue").click();
  await title(page, "There are backups here already");
  await button(page, "Choose another place").click();
  await title(page, "Where should the backups go?");
  await button(page, "Continue").click();
  await title(page, "There are backups here already");
  await button(page, "Use this place").click();
  await title(page, "What should be backed up?");
  await button(page, "Add a folder…").waitFor();
  await steps.mail(page);
  await button(page, "Continue").click();
  await title(page, "Type their recovery code");
  await page.getByLabel("Recovery code").fill(code);
  await button(page, "Continue").click();
  await title(page, "Does this computer replace another one?");
  assert.equal(count("newCode"), 0);
  assert.deepEqual(calls.find((c) => c.name === "joinBackups").args, { code });
});

test("it goes on where the person was", async (t) => {
  for (const [next, begun, heading] of [["approve", setup.onServer, "Is this the right server?"], ["check", setup.onDisk, "What should be backed up?"]]) {
    const { page } = await open(t, onDisk({ overview: states.unfinished, begunSetup: { ...begun, next } }));
    await button(page, "Continue the setup…").click();
    await title(page, heading);
    await button(page, "Back").click();
    await title(page, "Where should the backups go?");
    if (next === "approve") assert.equal(await page.getByLabel("Port").inputValue(), "23");
    await button(page, "Back").click();
    await title(page, "The setup is not finished");
  }
});

test("how the pages look", async (t) => {
  for (const colorScheme of ["light", "dark"]) {
    const { page } = await open(t, good(), { colorScheme, deviceScaleFactor: 2 });
    const look = async (name) => {
      assert.deepEqual(await tooPale(page), [], name);
      if (process.env.PICTURES) await page.screenshot({ path: path.join(process.env.PICTURES, `new-${name}-${colorScheme}.png`) });
      await endIsClear(page);
      await noneTooWide(page);
    };
    await look("begin");
    await until(page, "ready", async (name) => {
      await look(name);
      if (name !== "mail") return;
      await switchOn(page).check();
      await page.getByLabel("Your mail address").fill("anna@gmail.com");
      await look("mail-on");
      await switchOn(page).uncheck();
    });
    const other = await open(t, onDisk(), { colorScheme, deviceScaleFactor: 2 });
    await steps.place(other.page);
    await other.page.getByLabel("Cloud storage (S3)").check();
    await other.page.getByLabel("Address of the storage").fill("https://s3.example.com");
    await other.page.getByLabel("Bucket", { exact: true }).fill("laptop");
    assert.deepEqual(await tooPale(other.page), []);
    if (process.env.PICTURES) await other.page.screenshot({ path: path.join(process.env.PICTURES, `new-bucket-${colorScheme}.png`) });
    await endIsClear(other.page);
    await noneTooWide(other.page);
  }
  const { page } = await open(t, good(), { viewport: { width: 560, height: 420 } });
  await page.evaluate(() => document.documentElement.style.setProperty("--size", "26px"));
  await until(page, "type", async () => { await noneTooWide(page); await endIsClear(page); });
});
