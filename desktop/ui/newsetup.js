// SPDX-License-Identifier: MPL-2.0

// The pages for a first setup without a file: where the backups go, the server, what to back
// up, and the recovery code. The code is last, as the setup counts from then on. Whoever closes
// the window before that goes on from there, and gets a new code.
import { bridge } from "./bridge.js";
import { button, field, make, paragraph } from "./fields.js";
import { MailPart } from "./mail.js";
import { baseName, showPath } from "./paths.js";
import { fill, texts } from "./texts.js";

const words = texts.newSetup;
const every = texts.edit.every;
const storageBox = /^(u\d+(-sub\d+)?)\.your-storagebox\.de\.?$/i;

function pathIn(name, className, text, base) {
  const made = make(name, `path ${className}`);
  showPath(made, text, base);
  return made;
}

// kinds are the kinds of place, in the order on the page. form returns what is filled in for
// one, with the place from before if it was of this kind: its elements, and read, which returns
// the place for Go, or null after it has said what is missing. used, if there is one, is called
// when Go has the place, and empties what the page must not keep. Go has the same kinds in
// placeKinds.
const kinds = {
  server: {
    form(was) {
      const host = field(words.host, { value: was.host, hint: words.hostHint });
      const user = field(words.user, { value: was.user });
      const path = field(words.path, { value: was.path ?? "backup", hint: words.pathHint });
      const port = field(words.port, { value: was.port ? String(was.port) : "", hint: words.portHint });
      port.input.inputMode = "numeric";
      // The name of a Storage Box begins with that of its account.
      let filled = "";
      host.input.addEventListener("input", () => {
        if (user.input.value !== filled) return;
        filled = storageBox.exec(host.input.value.trim())?.[1].toLowerCase() ?? "";
        user.input.value = filled;
      });
      const more = make("details", "", make("summary", "", words.more), path.all, port.all);
      return {
        body: [host.all, user.all, more],
        read: (say) => {
          const number = port.input.value.trim();
          if (number !== "" && !/^\d{1,5}$/.test(number)) {
            more.open = true;
            port.input.focus();
            say(words.badPort, words.badPortDo);
            return null;
          }
          return { kind: "server", host: host.input.value, user: user.input.value, port: Number(number), path: path.input.value };
        },
      };
    },
  },
  bucket: {
    form(was, { work }) {
      const host = field(words.storage, { value: was.host, hint: words.storageHint });
      const bucket = field(words.bucket, { value: was.bucket, hint: words.bucketHint });
      const keyId = field(words.keyId, { value: was.keyId, mono: true });
      const secret = field(words.secret, { type: "password", mono: true, hint: was.keyId ? words.secretKept : "" });
      const path = field(words.bucketPath, { value: was.path ?? "backup", hint: words.pathHint });
      const help = button(words.showAccessKeys, () => { work(words.opening, "openHelp", { what: "accessKeys" }); });
      return {
        body: [host.all, bucket.all, paragraph(words.accessKey), keyId.all, secret.all, help, make("details", "", make("summary", "", words.more), path.all)],
        read: () => ({ kind: "bucket", host: host.input.value, user: "", port: 0, path: path.input.value, bucket: bucket.input.value, keyId: keyId.input.value, secret: secret.input.value }),
        used: () => { secret.input.value = ""; },
      };
    },
  },
  folder: {
    form(was, { work }) {
      let chosen = "";
      const shown = pathIn("p", "copy", was.path ?? "");
      shown.hidden = !was.path;
      const choose = button(was.path ? words.chooseOther : words.chooseFolder, async () => {
        const picked = await work(texts.edit.dialog, "pickPlace");
        if (!picked?.path) return;
        chosen = picked.path;
        showPath(shown, chosen);
        shown.hidden = false;
        choose.textContent = words.chooseOther;
      });
      return {
        body: [shown, choose, paragraph(words.folderHint, "quiet")],
        read: (say) => {
          if (chosen) return { kind: "folder", host: "", user: "", port: 0, path: "" }; // Go knows which
          if (was.path) return { kept: true };
          say(words.noFolder, "");
          return null;
        },
      };
    },
  },
};

// NewSetup shows the pages on a stage, which Setup gives it: page, work, say, announce and leave as there,
// finished for when the recovery code was confirmed, and resume for when it was before.
export class NewSetup {
  #stage;
  #system;
  #place = {}; // from Go, or {}
  #joins = false; // there are backups at the place already
  #folders = null; // the draft, and the settings it began with
  #was = null;

  constructor(stage, system) {
    this.#stage = stage;
    this.#system = system;
  }

  // open begins, or goes on where the person was.
  open() {
    const look = async () => {
      const begun = await this.#stage.work(words.looking, "begunSetup", {}, { cancel: true });
      if (!begun) return;
      this.#place = begun.place.kind ? begun.place : {};
      this.#go(begun.next);
    };
    this.#stage.page("begun", { title: words.placeTitle, main: [texts.setup.again, look], back: [texts.setup.back, () => this.#stage.leave()] });
    look();
  }

  #go(next) {
    const pages = { place: () => this.#choosePlace(), approve: () => this.#server(), check: () => this.#check(), done: () => this.#stage.resume() };
    (pages[next] ?? pages.place)();
  }

  #choosePlace() {
    const { page, work, say, leave } = this.#stage;
    let kind = this.#place.kind ?? Object.keys(kinds)[0];
    const forms = {};
    const form = make("div", "form");
    const choices = make("div", "choices");
    choices.setAttribute("role", "radiogroup");
    choices.setAttribute("aria-labelledby", "setup-title");
    const show = () => {
      forms[kind] ??= kinds[kind].form(this.#place.kind === kind ? this.#place : {}, this.#stage);
      form.replaceChildren(...forms[kind].body);
      say("");
    };
    for (const name of Object.keys(kinds)) {
      const radio = make("input");
      Object.assign(radio, { type: "radio", name: "kind", id: `kind-${name}`, checked: name === kind });
      radio.onchange = () => { kind = name; show(); };
      const text = make("span", "", make("span", "strong", words.kinds[name].name), make("span", "quiet", words.kinds[name].text));
      choices.append(make("label", "choice", radio, text));
    }
    const use = async () => {
      const place = forms[kind].read(say);
      if (!place) return;
      if (place.kept) return this.#check();
      const begun = await work(words.saving, "setPlace", { place }, { cancel: true });
      if (!begun) return;
      forms[kind].used?.();
      this.#place = begun.place;
      this.#go(begun.next);
    };
    page("place", { title: words.placeTitle, text: words.placeText, body: [choices, form], main: [texts.setup.goOn, use], back: [texts.setup.back, leave] });
    show();
  }

  // server shows who the server says it is.
  #server() {
    const { page, work } = this.#stage;
    const back = [texts.setup.back, () => this.#choosePlace()];
    const ask = async () => {
      const server = await work(words.asking, "askServer", {}, { cancel: true });
      if (!server) return;
      const approve = async () => {
        if (await work(words.saving, "approveServer", { fingerprint: server.fingerprint })) this.#check();
      };
      const body = [
        make("div", "box", paragraph(server.host, "strong copy"), make("code", "copy long", server.fingerprint), paragraph(server.keyType, "quiet copy")),
        paragraph(server.storageBox ? words.compareBox : words.compare),
        ...(server.storageBox ? [this.#help("fingerprints", words.showFingerprints)] : []),
        paragraph(words.notSame, "quiet"),
      ];
      page("server", { title: words.serverTitle, text: words.serverText, body, main: [words.same, approve], back });
    };
    page("server", { title: words.serverTitle, main: [texts.setup.again, ask], back });
    ask();
  }

  #help(what, text) {
    return button(text, () => { this.#stage.work(words.opening, "openHelp", { what }); });
  }

  #copy(what) {
    const made = button(words.copy, async () => {
      if (!await this.#stage.work(words.copying, "copyText", { what })) return;
      this.#stage.say(words.copied, "", true);
      made.focus();
    });
    return made;
  }

  // check opens the place, and finds what is there.
  #check() {
    const { page, work } = this.#stage;
    const look = async () => {
      const checked = await work(words.checking, "checkPlace", {}, {
        cancel: true,
        failed: (error) => {
          if (error.code === "not-approved") this.#server();
          else if (error.code === "key-rejected") this.#key();
          else return false;
          return true;
        },
      });
      if (checked) this.#checked(checked);
    };
    page("check", { title: words.checkTitle, main: [texts.setup.again, look], back: [texts.setup.back, () => this.#choosePlace()] });
    look();
  }

  #checked({ hasBackups }) {
    this.#joins = hasBackups;
    if (hasBackups) this.#found();
    else this.#chooseFolders();
  }

  // key helps the person to let this computer in.
  #key() {
    const { page, work } = this.#stage;
    const back = [texts.setup.back, () => this.#choosePlace()];
    const get = async () => {
      const key = await work(words.looking, "ownKey");
      if (key) show(key);
    };
    const show = (key) => {
      const look = async () => {
        const checked = await work(words.checking, "checkPlace", {}, { cancel: true });
        if (checked) this.#checked(checked);
      };
      const line = make("code", "copy long", key.line);
      const controls = make("div", "controls", this.#copy("key"));
      if (!key.canInstall) {
        const where = paragraph(fill(words.keyWhere, { user: key.user, host: key.host }));
        page("key", { title: words.keyTitle, text: words.keyText, body: [where, line, controls, paragraph(words.keyHow, "quiet")], main: [words.keyAdded, look], back });
        return;
      }
      const password = field(fill(words.boxPassword, { user: key.user }), { type: "password", mono: true, hint: words.boxPasswordHint });
      controls.append(this.#help("keys", words.showKeys), button(words.keyAdded, look));
      const self = make("details", "", make("summary", "", words.keySelf), paragraph(fill(words.keyWhere, { user: key.user, host: key.host })), line, controls);
      const add = async () => {
        const typed = password.input.value;
        const added = await work(words.keyAdding, "installKey", { password: typed }, { cancel: true });
        if (!added) {
          password.input.select();
          return;
        }
        password.input.value = ""; // it is not needed again
        await look();
      };
      page("key", { title: words.keyTitle, text: words.keyBoxText, body: [password.all, self], main: [words.keyAdd, add],
        back: [texts.setup.back, () => { password.input.value = ""; this.#choosePlace(); }], focus: password.input });
    };
    page("key", { title: words.keyTitle, main: [texts.setup.again, get], back });
    get();
  }

  #found() {
    this.#stage.page("found", { title: words.foundTitle, text: words.foundText, body: [paragraph(words.foundCode), paragraph(words.foundOther, "quiet")],
      main: [words.foundUse, () => this.#chooseFolders()], back: [words.otherPlace, () => this.#choosePlace()] });
  }

  // chooseFolders is a short form of the page for folders, which has more.
  #chooseFolders() {
    const { page, work } = this.#stage;
    const back = [texts.setup.back, () => (this.#joins ? this.#found() : this.#choosePlace())];
    const read = async () => {
      const settings = await work(texts.edit.reading, "folders");
      if (!settings) return;
      this.#was = settings;
      this.#folders = settings.folders.map((folder) => ({ ...folder, isNew: false, removed: false, notes: [] }));
      this.#showFolders(back);
    };
    page("folders", { title: words.foldersTitle, main: [texts.setup.again, read], back });
    read();
  }

  #showFolders(back) {
    const { page, work, say } = this.#stage;
    const list = make("ul", "card");
    list.setAttribute("role", "list");
    const there = () => this.#folders.filter((folder) => !folder.removed);
    const name = (folder) => (folder.path === "~" ? words.home : baseName(folder.full, this.#system()));
    const row = (folder) => {
      const select = make("select");
      select.ariaLabel = fill(texts.edit.how, { name: name(folder) });
      const choices = Object.entries(every);
      if (!every[folder.every]) choices.unshift([folder.every, fill(texts.edit.everyOther, { time: folder.everyText })]);
      for (const [value, text] of choices) {
        const option = make("option", "", text);
        option.value = value;
        select.append(option);
      }
      select.value = folder.every;
      select.onchange = () => { folder.every = select.value; };
      const remove = button(texts.edit.remove, () => {
        folder.removed = true;
        update();
        add.focus();
      }, fill(texts.edit.removeOne, { name: name(folder) }));
      const about = [make("h3", "", name(folder)), pathIn("p", "quiet copy", folder.full)];
      if (folder.path === "~") about.push(paragraph(words.homeText, "quiet"));
      if (folder.missing) about.push(paragraph(texts.edit.missing, "problem"));
      return make("li", "pick", make("div", "words", ...about), make("div", "controls", select, remove), ...folder.notes.map((text) => paragraph(text, "note")));
    };
    const draft = () => ({ folders: this.#folders.map(({ path, rules, removed }) => ({ path, rules: rules.map((r) => r.rule), removed })), rules: this.#was.rules.map((r) => r.rule) });
    let asks = 0;
    const update = () => {
      list.replaceChildren(...there().map(row));
      list.hidden = there().length === 0;
      // A folder that was added may be in another one. Without an answer, nothing is said.
      const ask = ++asks;
      const added = there().filter((folder) => folder.isNew);
      if (added.length === 0) return;
      bridge.call("within", { draft: draft() }).then((all) => {
        if (ask !== asks) return;
        for (const folder of added) {
          const within = all.find((w) => w.path === folder.path);
          if (within?.in) list.children[there().indexOf(folder)].append(paragraph(fill(within.leftOut ? texts.edit.inOtherLeftOut : texts.edit.inOther, { other: within.in }), "note"));
        }
      }).catch(() => {});
    };
    const add = button(texts.edit.addFolder, async () => {
      const picked = await work(texts.edit.dialog, "pickFolder", { draft: draft() });
      if (!picked?.path && !picked?.again) return;
      const old = this.#folders.find((folder) => folder.path === picked.again);
      if (old) old.removed = false;
      else this.#folders.push({ ...picked, every: "24h", everyText: "", rules: [], missing: false, isNew: true, removed: false });
      update();
      list.lastChild.querySelector("select").focus();
    });
    const next = async () => {
      if (there().length === 0) {
        say(words.noFolders, "");
        return;
      }
      const was = new Map(this.#was.folders.map((folder) => [folder.path, folder.every]));
      const change = {
        add: there().filter((folder) => folder.isNew).map(({ path, every }) => ({ path, every, exclude: [] })),
        remove: this.#folders.filter((folder) => folder.removed && !folder.isNew).map((folder) => folder.path),
        every: Object.fromEntries(there().filter((folder) => !folder.isNew && was.get(folder.path) !== folder.every).map((folder) => [folder.path, folder.every])),
        exclude: { add: [], remove: [] }, excludeIn: {}, cloudFiles: null, onBattery: null, photos: null, mail: null,
      };
      if (!await work(words.saving, "saveFolders", { change, version: this.#was.version, use: true })) return;
      this.#askMail();
    };
    update();
    page("folders", { title: words.foldersTitle, text: words.foldersText, body: [list, add, paragraph(words.foldersHint, "quiet")], main: [texts.setup.goOn, next], back });
  }

  // askMail is a step that can be passed without doing anything.
  #askMail() {
    const { page, work, say } = this.#stage;
    const back = [texts.setup.back, () => this.#chooseFolders()];
    const read = async () => {
      const settings = await work(texts.edit.reading, "folders");
      if (settings) show(settings);
    };
    const show = ({ mail: was, version }) => {
      const mail = new MailPart({ was, test: (args) => work(texts.mail.testing, "testMail", args), say, announce: this.#stage.announce });
      const next = async () => {
        if (!mail.check()) return;
        const change = { add: [], remove: [], every: {}, exclude: { add: [], remove: [] }, excludeIn: {}, cloudFiles: null, onBattery: null, photos: null, mail: mail.change() };
        if (change.mail && !await work(words.saving, "saveFolders", { change, version, use: true })) return;
        mail.forget();
        if (this.#joins) this.#join();
        else this.#makeCode();
      };
      page("mail", { title: words.mailTitle, text: words.mailText, body: mail.body, main: [texts.setup.goOn, next], back });
    };
    page("mail", { title: words.mailTitle, main: [texts.setup.again, read], back });
    read();
  }

  // makeCode also makes the place ready.
  #makeCode() {
    const { page, work } = this.#stage;
    const back = [texts.setup.back, () => this.#askMail()];
    const ask = async () => {
      const code = await work(words.codeMaking, "newCode", {}, {
        cancel: true,
        failed: (error) => {
          if (error.code !== "has-backups") return false;
          this.#joins = true;
          this.#found();
          return true;
        },
      });
      if (code) this.#showCode(code);
    };
    page("code", { title: words.codeTitle, main: [texts.setup.again, ask], back });
    ask();
  }

  #showCode(code) {
    const shown = make("code", "copy recovery", code.code);
    const box = make("div", "box", paragraph(words.codeLabel, "quiet"), shown, paragraph(words.codeOpens, "quiet"), make("p", "copy", code.address));
    this.#stage.page("code", { title: words.codeTitle, text: words.codeText, body: [box, this.#copy("code"), paragraph(words.codeWhere, "note")],
      main: [words.codeKept, () => this.#typeCode({ title: words.typeTitle, text: words.typeText, name: "confirmCode", back: [texts.setup.back, () => this.#showCode(code)] })],
      back: [texts.setup.back, () => this.#askMail()] });
  }

  #join() {
    this.#typeCode({ title: words.joinTitle, text: words.joinText, name: "joinBackups", back: [texts.setup.back, () => this.#askMail()] });
  }

  #typeCode({ title, text, name, back }) {
    const { page, work, finished } = this.#stage;
    const code = field(words.codeLabel, { mono: true, hint: words.codeHint });
    const use = async () => {
      const done = await work(words.finishing, name, { code: code.input.value }, {
        cancel: true,
        failed: (error) => {
          if (error.code === "wrong-code") code.input.select();
          return false;
        },
      });
      if (!done) return;
      code.input.value = "";
      finished(done);
    };
    page("type", { title, text, body: [code.all], main: [words.finish, use], back, focus: code.input });
  }
}
