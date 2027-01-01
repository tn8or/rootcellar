// SPDX-License-Identifier: MPL-2.0

// The pages for somebody who was given a setup file: the file, its password, what will be
// backed up, the start, and the access on a Mac. Each has one main thing to do.
import { bridge } from "./bridge.js";
import { showPath } from "./paths.js";
import { fill, texts } from "./texts.js";

const words = texts.setup;
const largest = 1 << 20; // as transfer.MaxSize; a larger file is no setup
const lookEvery = 3000; // for the access, while the person is in System Settings
const restartPatience = 20000; // before the page goes on without the app in its new place

const element = (id) => document.getElementById(id);

function make(name, className, ...children) {
  const made = document.createElement(name);
  if (className) made.className = className;
  made.append(...children);
  return made;
}

const paragraph = (text, className = "") => make("p", className, text);

// Setup shows the pages in place of the state. leave is called when the person has left them,
// system tells the system, and announce tells a screen reader.
export class Setup {
  #leave;
  #system;
  #announce;
  #step = ""; // the page that is shown; "" for none
  #visit = 0; // counts the pages, so that an answer for an earlier one is not used
  #working = false;
  #file = ""; // its name
  #preview = null;
  #others = null;
  #installed = null;
  #onlyAccess = false; // the person came for that, from the state
  #timer = 0;
  #settings = false; // System Settings was opened, and the person has not been back

  constructor({ leave, system, announce }) {
    this.#leave = leave;
    this.#system = system;
    this.#announce = announce;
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
    for (const id of ["begin", "status"]) element(id).hidden = true;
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
    const file = make("p", "chosen", make("span", "sheet small"), this.#path(name));
    const open = async () => {
      const preview = await this.#work(words.opening, "openSetup", { password: field.value }, {
        failed: (error) => {
          if (error.code === "not-a-setup" || error.code === "no-file") {
            field.value = "";
            this.file(error);
            return true;
          }
          if (error.code === "wrong-password") {
            field.focus();
            field.select();
          }
          return false;
        },
      });
      if (!preview) return;
      field.value = ""; // Go has used it, and nothing else needs it
      this.#preview = preview;
      this.#showPreview();
    };
    this.#page("password", { title: words.passwordTitle, body: [file, label, make("div", "field", field, show), hint],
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
      showPath(row.firstChild, folder.path);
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
      const section = make("section", "", make("h2", "", words.leftOut), left);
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
    this.#page("preview", { title: words.previewTitle, text: words.previewText, body, main: [words.use, use], back: [words.back, () => this.#password(this.#file)] });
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

  #showOthers() {
    const o = this.#others;
    const folder = make("p", "strong copy", this.#path(o.folder));
    const box = make("div", "box", folder, paragraph(fill(texts.last, { time: o.when }), "quiet"));
    this.#page("others", { title: words.othersTitle, text: words.othersText, body: [box, paragraph(words.othersWhy)],
      main: [words.restoreFirst, () => this.#restore()], other: [words.startNow, () => this.#start()] });
  }

  // Until the app can restore files itself, this tells how the commands do it.
  #restore() {
    const terminal = words.terminal[this.#system()] ?? words.terminal.other;
    const steps = make("ol", "steps",
      make("li", "", fill(words.restoreOpen, { terminal })),
      make("li", "", words.restoreSee, make("code", "copy", this.#others.commands[0])),
      make("li", "", words.restoreGet, make("code", "copy", this.#others.commands[1])),
      make("li", "", words.restoreMove));
    this.#page("restore", { title: words.restoreTitle, text: words.restoreText, body: [steps],
      main: [words.restored, () => this.#start()], other: [words.later, () => this.leave()], back: [words.back, () => this.#showOthers()] });
  }

  #start() {
    const windows = this.#system() === "windows";
    const body = windows ? [paragraph(words.startWindows), paragraph(words.startWindowsReads, "note")] : [paragraph(words.startText)];
    const install = async () => {
      const installed = await this.#work(windows ? words.installingWindows : words.installing, "install", {}, {
        failed: () => { element("setup-main").textContent = words.again; return false; },
      });
      if (!installed) return;
      this.#installed = installed;
      if (installed.restarts) this.#restarts();
      else this.#afterInstall(installed.noFullAccess);
    };
    const back = this.#others ? () => this.#showOthers() : this.#preview ? () => this.#showPreview() : () => this.leave();
    this.#page("start", { title: words.startTitle, body, main: [words.start, install], back: [words.back, back] });
  }

  // restarts is for the moment before the app opens again in its new place, where finish goes on.
  #restarts() {
    this.#page("restarts", { title: words.restartsTitle, text: words.restartsText });
    element("setup-work-text").textContent = words.restartsTitle;
    element("setup-work").hidden = false;
    element("setup-cancel").hidden = true;
    this.#timer = setTimeout(() => this.#afterInstall(this.#installed.noFullAccess), restartPatience);
  }

  // finish goes on after the install, when the app was closed or has opened again since.
  async finish() {
    // It can take a minute, as the background job may just be started again for the access.
    this.#page("finish", { title: words.finishTitle });
    const access = await this.#work(words.finishing, "access", { again: false }, { failed: () => true });
    if (this.#step !== "finish") return;
    await this.#afterInstall(!!access?.known && !access.granted);
  }

  #afterInstall(noAccess) {
    if (noAccess && this.#system() === "darwin") return this.access(false);
    return this.#done();
  }

  // access helps the person to let Rootcellar read all files. alone means that they came from
  // the state for that, and go back there.
  access(alone = true) {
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
    this.#page("access", { title: words.accessTitle, text: words.accessText, body: [steps, paragraph(words.accessMissing, "quiet")],
      main: [words.accessOpen, open], other: [words.later, next] });
    this.#look();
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
    let overview = null;
    try {
      overview = await bridge.call("overview");
    } catch {
      // So nothing is said about how it goes.
    }
    if (visit !== this.#visit) return;
    const isAccess = (problem) => problem.fix === "access"; // which the person knows by now
    const wrong = !overview || overview.level === "stopped" || overview.level === "unknown" || !overview.problems.every(isAccess);
    const body = [
      paragraph(wrong ? words.doneWrong : words.doneText, wrong ? "note" : ""),
      ...(overview?.problems.some(isAccess) ? [paragraph(words.doneAccess, "note")] : []),
      make("section", "", make("h2", "", words.codeTitle), paragraph(words.codeText)),
      make("section", "", make("h2", "", words.deleteTitle), paragraph(this.#file ? fill(words.deleteNamed, { file: this.#file }) : words.deleteText, "copy")),
    ];
    this.#page("done", { title: wrong ? words.doneWrongTitle : words.doneTitle, body, main: [words.showState, () => {
      bridge.call("finish").catch(() => {});
      this.#hide();
    }] });
  }

  leave() {
    bridge.call("leaveSetup").catch(() => {});
    this.#hide();
  }

  #hide() {
    this.#step = "";
    this.#visit++;
    this.#working = false;
    clearTimeout(this.#timer);
    this.#file = "";
    this.#preview = this.#others = this.#installed = null;
    element("setup").hidden = true;
    element("setup-body").replaceChildren();
    this.#leave();
  }
}
