// SPDX-License-Identifier: MPL-2.0

// The pages for somebody who was given a setup file: the file, its password, what will be
// backed up, the start, and the access on a Mac. Each has one main thing to do. Without a file,
// those in newsetup.js come before the start.
import { bridge } from "./bridge.js";
import { NewSetup } from "./newsetup.js";
import { baseName, isPhotos, shortName, showPath } from "./paths.js";
import { fill, texts } from "./texts.js";

const words = texts.setup;
const largest = 1 << 20; // as transfer.MaxSize; a larger file is no setup
const lookEvery = 3000; // for the access, while the person is in System Settings
const forgetAfter = 5 * 60000; // in a window that nobody sees; as in first.go
const restartPatience = 20000; // before the page goes on without the app in its new place

const element = (id) => document.getElementById(id);

function make(name, className, ...children) {
  const made = document.createElement(name);
  if (className) made.className = className;
  made.append(...children);
  return made;
}

const upper = (text) => text.charAt(0).toUpperCase() + text.slice(1);
const paragraph = (text, className = "") => make("p", className, text);

// Setup shows the pages in place of the state. leave is called when the person has left them, with what the state should tell, if anything,
// system tells the system, announce tells a screen reader, and getBack shows the pages for
// restoring files and calls what it is given when the person has left those.
export class Setup {
  #leave;
  #system;
  #announce;
  #getBack;
  #step = ""; // the page that is shown; "" for none
  #visit = 0; // counts the pages, so that an answer for an earlier one is not used
  #working = false;
  #file = ""; // its name
  #preview = null;
  #others = null;
  #installed = null;
  #updating = false; // an older version makes the backups, so this is not the first start
  #onlyAccess = false; // the person came for that, from the state
  #timer = 0;
  #away = 0; // since when nobody can see the window; 0 if somebody can
  #awayTimer = 0;
  #settings = false; // System Settings was opened, and the person has not been back

  constructor({ leave, system, announce, getBack }) {
    this.#leave = leave;
    this.#system = system;
    this.#announce = announce;
    this.#getBack = getBack;
    element("setup-main").type = "submit";
    element("setup-form").addEventListener("submit", (event) => {
      event.preventDefault();
      if (!this.#working) this.#main?.();
    });
    element("setup-other").onclick = () => { if (!this.#working) this.#other?.(); };
    element("setup-back").onclick = () => { if (!this.#working) this.#back?.(); };
    element("setup-cancel").textContent = words.cancel;
    element("setup-cancel").onclick = () => {
      element("setup-work-text").textContent = words.cancelling;
      bridge.call("cancel").catch(() => {});
    };
    addEventListener("focus", () => this.#cameBack());
    addEventListener("visibilitychange", () => this.#seen());
    this.#acceptDrops();
  }

  #main = null;
  #other = null;
  #back = null;

  // shown tells if one of the pages is there.
  get shown() { return this.#step !== ""; }

  // page shows a new page. It gets the keyboard, and so a screen reader reads its title.
  #page(step, { title, text = "", body = [], main, other, back, focus }) {
    this.#step = step;
    this.#visit++;
    this.#working = false;
    clearTimeout(this.#timer);
    for (const id of ["begin", "tabs", "status"]) element(id).hidden = true;
    const page = element("setup");
    page.hidden = false;
    page.dataset.step = step;
    element("setup-title").textContent = title;
    element("setup-text").textContent = text;
    element("setup-text").hidden = text === "";
    element("setup-body").replaceChildren(...body);
    this.#say("");
    element("setup-work").hidden = true;
    this.#buttons(main, other, back);
    element("main").scrollTop = 0;
    this.#announce("");
    (focus ?? element("setup-title")).focus({ preventScroll: true });
  }

  // buttons sets the three: each has a text and what it does, or is not there.
  #buttons(main, other, back) {
    [this.#main, this.#other, this.#back] = [main?.[1], other?.[1], back?.[1]];
    for (const [id, button] of Object.entries({ "setup-main": main, "setup-other": other, "setup-back": back })) {
      element(id).hidden = !button;
      element(id).textContent = button?.[0] ?? "";
      element(id).ariaDisabled = "false";
    }
  }

  // say shows what is wrong, or that something went well.
  #say(text, what = "", good = false) {
    const box = element("setup-answer");
    box.dataset.good = good;
    element("setup-answer-text").textContent = text;
    element("setup-answer-do").textContent = what;
    box.hidden = text === "";
  }

  // work calls Go and shows that it goes on. It returns undefined if that failed, which failed
  // can tell about, or if the person has left the page meanwhile.
  async #work(text, name, args = {}, { cancel = false, failed } = {}) {
    if (this.#working) return undefined;
    const visit = this.#visit;
    this.#working = true;
    this.#say("");
    element("setup-work-text").textContent = text;
    element("setup-work").hidden = false;
    element("setup-cancel").hidden = !cancel;
    this.#announce(text);
    for (const id of ["setup-main", "setup-other", "setup-back"]) element(id).ariaDisabled = "true";
    let result;
    let error = null;
    try {
      result = await bridge.call(name, args);
    } catch (wrong) {
      error = wrong;
    }
    if (visit !== this.#visit) return undefined;
    this.#working = false;
    const hadFocus = document.activeElement === element("setup-cancel");
    element("setup-work").hidden = true;
    this.#announce("");
    for (const id of ["setup-main", "setup-other", "setup-back"]) element(id).ariaDisabled = "false";
    if (hadFocus) element("setup-main").focus();
    if (!error) return result ?? {};
    if (error.code === "no-answer") this.#say(texts.noAnswer, texts.noAnswerShort);
    else if (!failed?.(error)) this.#say(error.message, error.do);
    return undefined;
  }

  // seen is for when the window is hidden or shown. What a password opens, or the password
  // itself, is not kept for long where nobody sees it. A hidden page may get no time for
  // that, so it is also done when it is seen again. Go forgets by itself too.
  #seen() {
    clearTimeout(this.#awayTimer);
    if (document.visibilityState !== "visible") {
      this.#away ||= Date.now();
      this.#awayTimer = setTimeout(() => this.#forget(), forgetAfter);
      return;
    }
    if (this.#away && Date.now() - this.#away >= forgetAfter) this.#forget();
    this.#away = 0;
  }

  #forget() {
    if (this.#working) return;
    for (const secret of element("setup-body").querySelectorAll(".entry input[type=password]")) secret.value = "";
    const field = document.getElementById("password");
    if (this.#step === "preview") {
      this.#close();
    } else if (this.#step !== "password" || field.value === "") {
      return;
    }
    this.#password(this.#file);
    this.#say(words.passwordGone, words.passwordGoneDo);
  }

  // close makes Go forget what the password has opened. The file itself is still chosen.
  #close() {
    this.#preview = null;
    bridge.call("forgetOpened").catch(() => {});
  }

  // begin makes a setup without a file, or goes on with one that was begun.
  begin() {
    this.#file = "";
    this.#preview = this.#others = this.#installed = null;
    new NewSetup({
      page: (...args) => this.#page(...args),
      work: (...args) => this.#work(...args),
      say: (...args) => this.#say(...args),
      announce: this.#announce,
      leave: () => this.leave(),
      resume: () => this.resume(),
      finished: (imported) => this.#imported(imported),
    }, this.#system).open();
  }

  // file asks for the file. A problem with one that was dropped elsewhere is shown here.
  file(problem) {
    this.#preview = this.#others = this.#installed = null;
    this.#onlyAccess = false;
    const zone = make("div", "drop", make("div", "sheet"), paragraph(words.dropHere, "strong"), paragraph(words.or, "quiet"));
    const choose = make("button", "main", words.choose);
    choose.type = "button";
    choose.onclick = () => this.#choose();
    zone.append(choose);
    this.#page("file", { title: words.fileTitle, text: words.fileText, body: [zone], back: [words.back, () => this.leave()], focus: choose });
    if (problem) this.#say(problem.message, problem.do);
  }

  async #choose() {
    const chosen = await this.#work(words.dialog, "chooseFile");
    if (chosen?.name) this.#password(chosen.name);
  }

  // A page cannot read a file by itself, only one that the person has dropped on it or chosen.
  #acceptDrops() {
    const accepts = () => !this.#working && (this.shown ? ["file", "password", "preview"].includes(this.#step) : !element("begin").hidden);
    const hasFile = (event) => event.dataTransfer?.types.includes("Files");
    const mark = (on) => { document.documentElement.toggleAttribute("data-dropping", on); };
    addEventListener("dragover", (event) => {
      if (!hasFile(event)) return;
      const yes = accepts();
      event.dataTransfer.dropEffect = yes ? "copy" : "none";
      mark(yes);
    });
    addEventListener("dragleave", (event) => { if (!event.relatedTarget) mark(false); });
    addEventListener("drop", async (event) => {
      mark(false);
      const files = event.dataTransfer?.files;
      if (!files?.length || !accepts()) return;
      const file = files[0];
      if (files.length > 1) return this.file({ message: words.oneFile, do: "" });
      if (file.size > largest) return this.file({ message: words.notASetup, do: words.notASetupDo });
      let text;
      try {
        text = await file.text();
      } catch { // a folder, or it is gone
        return this.file({ message: words.notRead, do: words.notReadDo });
      }
      if (this.#step !== "file") this.file();
      const chosen = await this.#work(words.choosing, "dropFile", { name: file.name, text });
      if (chosen?.name) this.#password(chosen.name);
    });
  }

  #password(name) {
    this.#file = name;
    const field = make("input");
    Object.assign(field, { id: "password", type: "password", autocomplete: "off", spellcheck: false });
    field.setAttribute("autocapitalize", "none");
    field.setAttribute("aria-describedby", "password-hint");
    const label = make("label", "strong", words.passwordLabel);
    label.htmlFor = "password";
    const show = make("button", "", words.show);
    show.type = "button";
    show.setAttribute("aria-controls", "password");
    show.onclick = () => {
      const hidden = field.type === "password";
      field.type = hidden ? "text" : "password";
      show.textContent = hidden ? words.hide : words.show;
      field.focus();
    };
    const hint = paragraph(words.passwordHint, "quiet");
    hint.id = "password-hint";
    const wrong = paragraph("", "problem");
    wrong.id = "password-problem";
    wrong.role = "alert";
    wrong.hidden = true;
    const mark = (text) => {
      wrong.textContent = text;
      wrong.hidden = text === "";
      field.setAttribute("aria-invalid", String(text !== ""));
      field.setAttribute("aria-describedby", text === "" ? "password-hint" : "password-problem password-hint");
    };
    const file = make("p", "chosen", make("span", "sheet small"), this.#path(name));
    const open = async () => {
      mark("");
      const preview = await this.#work(words.opening, "openSetup", { password: field.value }, {
        cancel: true,
        failed: (error) => {
          if (error.code === "not-a-setup" || error.code === "no-file") {
            field.value = "";
            this.file(error);
            return true;
          }
          if (error.code === "cancelled") return true;
          if (error.code !== "wrong-password") return false;
          mark([error.message, error.do].filter(Boolean).join(" "));
          field.focus();
          field.select();
          return true;
        },
      });
      if (!preview) return;
      field.value = ""; // Go has used it, and nothing else needs it
      this.#preview = preview;
      this.#showPreview();
    };
    this.#page("password", { title: words.passwordTitle, body: [file, label, make("div", "field", field, show), wrong, hint],
      main: [words.open, open], back: [words.back, () => { field.value = ""; this.file(); }], focus: field });
  }

  #path(text) {
    const made = make("span", "path");
    showPath(made, text);
    return made;
  }

  #showPreview() {
    const p = this.#preview;
    const list = make("ul", "card");
    list.setAttribute("role", "list");
    for (const folder of p.folders) {
      const row = make("li", "", make("h3", "path copy"));
      showPath(row.firstChild, isPhotos(folder.path) ? texts.photos : folder.path);
      if (folder.missing) row.append(paragraph(words.missing, "problem"));
      list.append(row);
    }
    const left = make("ul", "bullets copy", ...p.leftOut.map((text) => make("li", "", text)));
    left.setAttribute("role", "list");
    const body = [];
    if (p.converted) body.push(paragraph(words.converted, "note"));
    if (p.edited) body.push(paragraph(words.edited, "note"));
    body.push(list);
    body.push(make("section", "", make("h2", "", words.to), paragraph(fill(words.toText, { target: p.target }), "copy")));
    if (p.network.length) body.push(make("section", "", make("h2", "", words.network), paragraph(fill(words.networkText, { folders: p.network.join("\n") }), "copy lines")));
    if (p.leftOut.length) {
      const count = p.leftOut.length;
      const section = make("details", "", make("summary", "", count === 1 ? words.leftOut.one : fill(words.leftOut.more, { count })), left);
      if (p.rules.length) section.append(make("details", "", make("summary", "", words.rules), make("pre", "message copy", p.rules.join("\n"))));
      body.push(section);
    }
    const use = async () => {
      const imported = await this.#work(words.using, "useSetup", {}, {
        cancel: true,
        failed: (error) => {
          if (error.code === "not-a-setup" || error.code === "no-file") {
            this.file(error);
            return true;
          }
          element("setup-text").hidden = true; // as something may have been put in place
          if (error.code === "cancelled") {
            this.#say(words.cancelled, words.cancelledDo);
            return true;
          }
          element("setup-main").textContent = words.again;
          return false;
        },
      });
      if (imported) this.#imported(imported);
    };
    this.#page("preview", { title: words.previewTitle, text: words.previewText, body, main: [words.use, use], back: [words.back, () => { this.#close(); this.#password(this.#file); }] });
  }

  #imported(imported) {
    this.#others = imported.others;
    if (this.#others) this.#showOthers();
    else this.#start();
  }

  // resume goes on with a setup that is in place, and was not started.
  resume() {
    this.#file = "";
    this.#preview = null;
    const check = async () => {
      const imported = await this.#work(words.checking, "resumeSetup", {}, {
        cancel: true,
        failed: (error) => {
          this.#buttons([words.again, check], [words.otherFile, () => this.file()], [words.back, () => this.leave()]);
          if (error.code === "cancelled") this.#say(words.cancelled, "");
          return error.code === "cancelled";
        },
      });
      if (imported) this.#imported(imported);
    };
    this.#page("resume", { title: words.resumeTitle, text: words.resumeText, main: [words.again, check], back: [words.back, () => this.leave()] });
    check();
  }

  // update puts this version in place of an older one that makes the backups. running has the
  // name of a backup that would be stopped by it, when that is known.
  update(running = "") {
    this.#updating = true;
    const body = [
      paragraph(words.updateText),
      ...(this.#system() === "windows" ? [paragraph(words.updateWindows)] : []),
      ...(running ? [paragraph(fill(words.updateStops, { name: running }), "note copy")] : []),
    ];
    const update = async () => {
      const overview = await this.#work(words.updateLooking, "overview");
      if (!overview) return;
      const folder = overview.folders.find((f) => f.progress);
      if (folder && !running) this.update(shortName(baseName(folder.path, this.#system())));
      else this.#install("");
    };
    this.#page("update", { title: words.updateTitle, body, main: [running ? words.updateAnyway : words.updateNow, update], back: [words.back, () => this.leave()] });
  }

  #updated() {
    const { state, version } = this.#installed;
    this.leave({ text: words.updated, do: upper(fill(state === "opened" ? words.updatedDo : words.updatedStarts, { version: version || words.thisVersion })), good: state === "opened" });
  }

  #showOthers() {
    const o = this.#others;
    const folder = make("p", "strong copy", this.#path(isPhotos(o.folder) ? texts.photos : o.folder));
    const box = make("div", "box", folder, paragraph(fill(texts.last, { time: o.when }), "quiet"));
    this.#page("others", { title: words.othersTitle, text: words.othersText, body: [box, paragraph(words.othersWhy)],
      main: [words.restoreFirst, () => this.#restore()], other: [words.startNow, () => this.#start()], back: [words.later, () => this.leave()] });
  }

  // restore leaves the place to the pages for that, as the setup is there by now.
  #restore() {
    this.#getBack((got) => {
      if (got) this.#restored();
      else this.#showOthers();
    });
  }

  #restored() {
    this.#page("restored", { title: words.restoredTitle, text: words.restoredText, main: [words.start, () => this.#start()],
      other: [words.restoreMore, () => this.#restore()], back: [words.later, () => this.leave()] });
  }

  #start() {
    const windows = this.#system() === "windows";
    const body = windows ? [paragraph(words.startWindows), paragraph(words.startWindowsReads, "note")] : [paragraph(words.startText)];
    const install = () => this.#install("");
    // The setup is in place by now, so the pages before have nothing more to do. The state
    // offers to go on from here.
    const back = this.#others ? () => this.#showOthers() : () => this.leave();
    this.#page("start", { title: words.startTitle, body, main: [words.start, install], back: [words.back, back] });
  }

  // install starts the backups. newer is "keep" or "replace" if a newer one is installed and
  // the person has chosen, or "".
  async #install(newer) {
    const text = this.#system() === "windows" ? words.installingWindows : this.#updating ? words.updating : words.installing;
    const installed = await this.#work(text, "install", { newer, update: this.#updating }, {
      failed: (error) => {
        if (error.code === "newer-installed") {
          this.#newer(error);
          return true;
        }
        if (this.#step === "start" || this.#step === "update") element("setup-main").textContent = words.again;
        return false;
      },
    });
    if (!installed) return;
    this.#installed = installed;
    if (installed.restarts) this.#restarts();
    else this.#afterInstall();
  }

  // newer asks before an older one takes the place of a newer one.
  #newer(error) {
    this.#page("newer", { title: words.newerTitle, text: error.message, body: [paragraph(words.newerText)],
      main: [words.keepNewer, () => this.#install("keep")], other: [words.useThis, () => this.#install("replace")], back: [words.back, () => (this.#updating ? this.update() : this.#start())] });
  }

  // restarts is for the moment before the app opens again in its new place, where finish goes on.
  #restarts() {
    this.#page("restarts", { title: words.restartsTitle, body: [paragraph(fill(this.#updating ? words.updateRestarts : this.#installed.state === "kept" ? words.restartsKept : words.restartsText, { app: this.#installed.app }), "copy")] });
    element("setup-work-text").textContent = words.restartsTitle;
    element("setup-work").hidden = false;
    element("setup-cancel").hidden = true;
    this.#timer = setTimeout(() => this.#afterInstall(), restartPatience);
  }

  // finish goes on after the install, when the app was closed or has opened again since.
  async finish() {
    // It can take a minute, as the background job may just be started again for the access.
    this.#page("finish", { title: words.finishTitle });
    const access = await this.#work(words.finishing, "access", { again: false }, { failed: () => true });
    if (this.#step !== "finish") return;
    await this.#next(!!access?.known && !access.granted, access?.waits);
  }

  #afterInstall() {
    const { state, app, noFullAccess, waits } = this.#installed;
    if (state !== "kept") return this.#updating ? this.#updated() : this.#next(noFullAccess, waits);
    return this.#page("kept", { title: words.keptTitle, body: [paragraph(fill(this.#updating ? words.updateKept : words.keptText, { app }), "copy")], back: [words.back, () => this.leave()] });
  }

  #next(noAccess, waits) {
    if (noAccess && this.#system() === "darwin") return this.access(false, waits);
    return this.#done();
  }

  // access helps the person to let Rootcellar read all files. alone means that they came from
  // the state for that, and go back there. waits means that the first backup waits for it, so
  // that to go on without it is a choice of its own.
  access(alone = true, waits = false) {
    this.#onlyAccess = alone;
    const steps = make("ol", "steps", ...words.accessSteps.map((text) => make("li", "", text)));
    const next = () => (alone ? this.leave() : this.#done());
    const open = async () => {
      this.#settings = true;
      const visit = this.#visit;
      const opened = await this.#work(words.accessOpening, "openAccess");
      if (!opened || visit !== this.#visit) return;
      this.#look();
    };
    const without = async () => {
      const visit = this.#visit;
      if (await this.#work(words.accessGoingOn, "withoutAccess") !== undefined && visit === this.#visit) next();
    };
    const missing = paragraph(fill(words.accessMissing, { app: words.accessApp }), "quiet copy");
    const places = make("div");
    this.#page("access", { title: words.accessTitle, text: waits ? `${words.accessText} ${words.accessWaits}` : words.accessText, body: [steps, missing, places],
      main: [words.accessOpen, open], other: waits ? [words.accessWithout, without] : [words.later, next], back: waits && alone ? [words.back, next] : undefined });
    const visit = this.#visit;
    this.#placed().then((placed) => {
      if (visit !== this.#visit || !placed) return;
      if (placed.app) missing.textContent = fill(words.accessMissing, { app: placed.app });
      places.append(...this.#otherCopy(placed));
    });
    this.#look();
  }

  // placed asks where the app is that makes the backups, and returns null if that is not known.
  async #placed() {
    try {
      return await bridge.call("placed");
    } catch {
      return null;
    }
  }

  #otherCopy({ app, other }) {
    if (!other) return [];
    const note = paragraph(fill(words.otherCopy, { other }), "note copy lines");
    if (app) note.append(`\n${fill(words.openThis, { app })}`);
    return [note];
  }

  // look asks now and then if the access is there. To ask costs little.
  #look() {
    clearTimeout(this.#timer);
    const visit = this.#visit;
    this.#timer = setTimeout(async () => {
      if (visit !== this.#visit) return;
      if (!this.#working && document.visibilityState === "visible") {
        try {
          const access = await bridge.call("access", { again: false });
          if (visit !== this.#visit) return;
          if (access.granted && !this.#working) return this.#granted();
        } catch {
          // The next look may work.
        }
      }
      if (visit === this.#visit) this.#look();
    }, lookEvery);
  }

  // cameBack is for when the window is in front again. The person may have turned it on then,
  // which only the background job can tell, when it is started again.
  async #cameBack() {
    if (this.#step !== "access" || !this.#settings || this.#working) return;
    this.#settings = false;
    const access = await this.#work(words.accessChecking, "access", { again: true });
    if (!access) return;
    if (access.granted) return this.#granted();
    this.#say(access.known ? words.accessNot : words.accessUnknown, access.known ? words.accessNotDo : "");
    this.#look();
  }

  #granted() {
    const next = () => (this.#onlyAccess ? this.leave() : this.#done());
    this.#page("granted", { title: words.grantedTitle, text: words.grantedText, main: [words.goOn, next] });
  }

  // done is the last page. It only says what is known.
  async #done() {
    const visit = this.#visit;
    // Without an answer, nothing is said about how it goes.
    const [overview, placed] = await Promise.all([bridge.call("overview").catch(() => null), this.#placed()]);
    if (visit !== this.#visit) return;
    const isAccess = (problem) => problem.fix === "access"; // which the person knows by now
    const [title, how, note] = this.#how(overview, isAccess);
    const body = [
      paragraph(how, note ? "note" : ""),
      ...(overview?.problems.some(isAccess) ? [paragraph(words.doneAccess, "note")] : []),
      ...(placed ? this.#otherCopy(placed) : []),
      ...(placed?.version && placed.before ? [paragraph(upper(fill(words.replaced, placed)), "quiet")] : []),
      make("section", "", make("h2", "", words.codeTitle), paragraph(placed?.own ? words.codeOwn : words.codeText)),
      ...(placed?.own ? [] : [make("section", "", make("h2", "", words.deleteTitle), paragraph(this.#file ? fill(words.deleteNamed, { file: this.#file }) : words.deleteText, "copy"))]),
    ];
    this.#page("done", { title, body, main: [words.showState, () => {
      bridge.call("finish").catch(() => {});
      this.#hide();
    }] });
  }

  // how returns the title and the text of the last page, and if the text is a warning.
  #how(overview, isKnown) {
    if (!overview || overview.level === "unknown") return [words.doneWrongTitle, words.doneUnknown, true];
    const offline = overview.notes.some((note) => note.code === "started-offline");
    if (overview.level === "stopped" || offline || !overview.problems.every(isKnown)) return [words.doneWrongTitle, words.doneWrong, true];
    if (overview.folders.some((folder) => folder.progress)) return [words.doneTitle, words.doneText, false];
    // Each folder may have a backup from before.
    const hasBackups = overview.folders.length > 0 && overview.folders.every((folder) => folder.lastBackup !== "never");
    if (overview.level === "ok" || hasBackups) return [words.doneTitle, words.doneOk, false];
    return [words.doneWrongTitle, words.doneStarting, false];
  }

  leave(told) {
    bridge.call("leaveSetup").catch(() => {});
    this.#hide(told);
  }

  #hide(told) {
    this.#updating = false;
    this.#step = "";
    this.#visit++;
    this.#working = false;
    clearTimeout(this.#timer);
    this.#file = "";
    this.#preview = this.#others = this.#installed = null;
    element("setup").hidden = true;
    element("setup-body").replaceChildren();
    this.#leave(told);
  }
}
