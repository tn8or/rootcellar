// SPDX-License-Identifier: MPL-2.0

// The page about which folders are backed up and what is left out. It keeps what the person
// does in a draft, and sends only the difference when they press Save.
import { bridge } from "./bridge.js";
import { baseName, shortName, showPath } from "./paths.js";
import { fill, texts } from "./texts.js";

const words = texts.edit;
const choices = Object.keys(words.every);
// After these, the changes are saved, and the state tells the rest.
const afterSaving = ["not-used", "not-started", "not-resumed"];

const element = (id) => document.getElementById(id);

function make(name, className, ...children) {
  const made = document.createElement(name);
  if (className) made.className = className;
  made.append(...children);
  return made;
}

function button(text, label, onclick, className = "") {
  const made = make("button", className, text);
  made.type = "button";
  if (label !== text) made.ariaLabel = label;
  made.onclick = onclick;
  return made;
}

function pathIn(name, className, text, base) {
  const made = make(name, `path ${className}`);
  showPath(made, text, base);
  return made;
}

const names = (rules) => rules.map((r) => r.rule);
const without = (all, others) => all.filter((rule) => !others.includes(rule));
const difference = (was, now) => ({ add: without(names(now), names(was)), remove: without(names(was), names(now)) });
const isSame = ({ add, remove }) => add.length + remove.length === 0;

// FoldersPage is shown in place of the state. leave is called when the person has left it, with
// what to tell them there.
export class FoldersPage {
  #leave;
  #system;
  #announce;
  #shown = false;
  #visit = 0; // so that an answer for an earlier visit is not used
  #working = false;
  #was = null; // as the file is
  #folders = []; // the draft: path, full, every, rules, and was, or null for a new one
  #rules = [];
  #cloud = "";
  #editors = new Set(); // of the rules on the page

  constructor({ leave, system, announce }) {
    this.#leave = leave;
    this.#system = system;
    this.#announce = announce;
    element("edit-title").textContent = words.title;
    element("edit-save").textContent = words.save;
    element("edit-save").onclick = () => this.#save();
    element("edit-back").onclick = () => this.#back();
    element("edit-again").textContent = words.readAgain;
    element("edit-again").onclick = () => { if (!this.#working) this.open(); };
  }

  get shown() { return this.#shown; }

  async open() {
    this.#shown = true;
    const visit = ++this.#visit;
    this.#was = null;
    this.#editors.clear();
    for (const id of ["begin", "status"]) element(id).hidden = true;
    element("edit").hidden = false;
    element("edit-text").textContent = words.reading;
    element("edit-body").replaceChildren();
    element("edit-save").hidden = true;
    element("edit-back").textContent = words.close;
    this.#say("");
    element("main").scrollTop = 0;
    element("edit-title").focus({ preventScroll: true });
    try {
      const settings = await bridge.call("folders");
      if (visit !== this.#visit) return;
      this.#show(settings);
    } catch (error) {
      if (visit !== this.#visit) return;
      element("edit-text").textContent = "";
      this.#fault(error);
    }
  }

  #show(settings) {
    this.#was = settings;
    this.#folders = settings.folders.map((f) => ({ ...f, was: f, removed: false, notes: [] }));
    this.#rules = [...settings.rules];
    this.#cloud = settings.cloud;
    element("edit-text").textContent = words.text;
    element("edit-save").hidden = false;
    element("edit-back").textContent = words.cancel;

    const list = make("ul", "card");
    list.id = "edit-folders";
    list.setAttribute("role", "list");
    list.append(...this.#folders.map((f) => this.#row(f)));
    const add = button(words.addFolder, words.addFolder, () => this.#addFolder());
    add.id = "add-folder";
    const everywhere = make("section", "", make("h2", "", words.everywhere));
    if (settings.rules.some((r) => r.about)) everywhere.append(make("p", "quiet", words.everywhereText));
    everywhere.append(this.#rulesEditor({ title: words.everywhere, rules: () => this.#rules, set: (rules) => { this.#rules = rules; }, folders: () => this.#there() }));
    const body = [
      make("section", "", make("h2", "", words.folders), list, add),
      everywhere,
      make("section", "", make("h2", "", words.always), make("p", "quiet", words.alwaysText), pathIn("p", "always copy", settings.ownFiles)),
    ];
    if (settings.cloud) body.push(this.#cloudSwitch());
    element("edit-body").replaceChildren(...body);
  }

  // there are the folders that are backed up after this, as they are written.
  #there() { return this.#folders.filter((f) => !f.removed).map((f) => f.path); }

  #name(folder) { return shortName(baseName(folder.full, this.#system())); }

  #row(folder) {
    const row = make("li", "edit-folder");
    this.#fillRow(row, folder);
    return row;
  }

  #fillRow(row, folder) {
    const name = this.#name(folder);
    const base = baseName(folder.full, this.#system());
    const head = make("div", "words", make("h3", "", pathIn("span", "", base)), pathIn("p", "where quiet copy", folder.full, base));
    if (!folder.was) head.firstChild.append(make("span", "tag", words.isNew));
    row.dataset.removed = folder.removed;
    if (folder.removed) {
      const keep = button(words.keep, fill(words.keepOne, { name }), () => {
        folder.removed = false;
        this.#fillRow(row, folder);
        row.querySelector(".remove").focus();
      }, "keep");
      row.replaceChildren(head, keep, make("p", "note", `${this.#stillIn(folder)} ${this.#kept()}`));
      return;
    }
    if (folder.missing) head.append(make("p", "problem", words.missing));
    const select = make("select");
    select.ariaLabel = fill(words.how, { name });
    const option = (value, text) => {
      const made = make("option", "", text);
      made.value = value;
      return made;
    };
    // What was written by hand stays, and can be chosen again.
    if (folder.was && !choices.includes(folder.was.every)) select.append(option(folder.was.every, fill(words.everyOther, { time: folder.was.everyText })));
    select.append(...choices.map((value) => option(value, words.every[value])));
    select.value = folder.every;
    select.onchange = () => { folder.every = select.value; };
    const remove = button(words.remove, fill(words.removeOne, { name }), () => this.#removeFolder(row, folder), "remove");
    const summary = make("summary");
    const count = () => { summary.textContent = fill(words.onlyHere, { count: folder.rules.length || words.none }); };
    count();
    const rules = make("details", "", summary, this.#rulesEditor({
      title: fill(words.onlyHereTitle, { name }), rules: () => folder.rules, folders: () => [folder.path],
      set: (now) => { folder.rules = now; count(); },
    }, row));
    row.replaceChildren(head, make("div", "controls", select, remove), ...folder.notes.map((text) => make("p", "note", text)), rules);
  }

  // stillIn tells what becomes of a folder that is removed. It may be in another one.
  #stillIn(folder) {
    const separator = this.#system() === "windows" ? "\\" : "/";
    const within = (other) => folder.full.startsWith(other.full.endsWith(separator) ? other.full : other.full + separator);
    const other = this.#folders.find((f) => f !== folder && !f.removed && within(f));
    return other ? fill(words.removedWithin, { other: other.path }) : words.removed;
  }

  #kept() {
    const { keepAllDays: days, keepMonthly: months } = this.#was;
    return fill(months > 0 ? words.removedKept : words.removedKeptDays, { days, months });
  }

  #removeFolder(row, folder) {
    if (this.#working) return;
    this.#say("");
    if (this.#there().length === 1) {
      this.#say(words.last);
      return;
    }
    if (folder.was) {
      folder.removed = true;
      this.#fillRow(row, folder);
      row.querySelector(".keep").focus();
      this.#announce(row.querySelector(".note").textContent);
      return;
    }
    this.#folders = this.#folders.filter((f) => f !== folder);
    row.remove();
    element("add-folder").focus();
  }

  async #addFolder() {
    const picked = await this.#work(words.dialog, "pickFolder", { there: this.#there() });
    if (!picked) return;
    const list = element("edit-folders");
    const old = this.#folders.findIndex((f) => f.full === picked.full);
    if (old >= 0) { // which was removed before
      this.#folders[old].removed = false;
      this.#fillRow(list.children[old], this.#folders[old]);
      list.children[old].querySelector("select").focus();
      return;
    }
    const folder = { ...picked, every: "24h", rules: [], missing: false, removed: false, was: null };
    this.#folders.push(folder);
    const row = this.#row(folder);
    list.append(row);
    this.#announce([fill(words.added, { name: this.#name(folder) }), ...folder.notes].join(" "));
    row.querySelector("select").focus();
  }

  #cloudSwitch() {
    const box = make("input");
    Object.assign(box, { type: "checkbox", id: "cloud", checked: this.#cloud === "on" });
    box.setAttribute("role", "switch");
    box.setAttribute("aria-describedby", "cloud-text");
    box.onchange = () => { this.#cloud = box.checked ? "on" : "off"; };
    const label = make("label", "switch", box, words.cloudSwitch);
    const text = make("p", "quiet", words.cloudText);
    text.id = "cloud-text";
    return make("section", "", make("h2", "", words.cloud), label, text);
  }

  // rulesEditor is a list of rules that can be changed. rules returns them, set changes them,
  // and folders are those that they are for. row is the folder that it is in, if any.
  #rulesEditor({ title, rules, set, folders }, row = null) {
    const lists = make("div", "groups");
    const open = new Set([""]);
    const update = () => {
      const groups = new Map([["", []]]);
      for (const rule of rules()) groups.set(rule.about, [...(groups.get(rule.about) ?? []), rule]);
      if (groups.size > 1 && groups.get("").length === 0) groups.delete("");
      lists.replaceChildren(...Array.from(groups, ([about, all]) => {
        const list = make("ul", "rules", ...all.map((rule) => make("li", "", make("code", "copy", rule.rule),
          button(words.remove, fill(words.removeOne, { name: rule.rule }), () => remove(rule)))));
        list.setAttribute("role", "list");
        if (about === "") return make("div", "", ...(groups.size > 1 ? [make("h3", "", words.own)] : []), ...(all.length ? [list] : row ? [] : [make("p", "quiet", words.nothing)])); // its summary tells it
        const group = make("details", "", make("summary", "", fill(words.group, { about, count: all.length })), list);
        group.open = open.has(about);
        group.ontoggle = () => { if (group.open) open.add(about); else open.delete(about); };
        return group;
      }));
    };
    const remove = (rule) => {
      if (this.#working) return;
      const all = Array.from(lists.querySelectorAll("button"));
      const at = all.indexOf(document.activeElement);
      set(rules().filter((r) => r !== rule));
      update();
      // The keyboard goes to what has come in its place, if that can be seen.
      const next = Array.from(lists.querySelectorAll("button"))[at];
      (next?.checkVisibility?.() ?? next?.getClientRects().length ? next : field).focus();
      this.#announce(fill(words.ruleRemoved, { rule: rule.rule }));
    };
    const add = (rule) => {
      if (rules().some((r) => r.rule === rule.rule)) {
        this.#say(fill(words.ruleThere, { rule: rule.rule }));
        return;
      }
      set([...rules(), rule]);
      open.add(rule.about);
      update();
      this.#announce(fill(words.ruleAdded, { rule: rule.rule }));
    };
    const pick = async (kind) => {
      const rule = await this.#work(words.dialog, "pickRule", { kind, folders: folders() });
      if (rule) add(rule);
    };
    const field = make("input");
    Object.assign(field, { type: "text", autocomplete: "off", spellcheck: false, ariaLabel: `${words.type}. ${title}` });
    field.setAttribute("autocapitalize", "none");
    const help = make("p", "quiet", words.help);
    help.id = `rule-help-${++this.#helps}`;
    field.setAttribute("aria-describedby", help.id);
    // typed adds what is in the field. It returns false if that is no rule.
    const typed = async () => {
      if (field.value.trim() === "") return true;
      const rule = await this.#work("", "checkRule", { rule: field.value, folders: folders() });
      if (!rule) {
        field.focus();
        return false;
      }
      field.value = "";
      add(rule);
      return true;
    };
    field.onkeydown = (event) => { if (event.key === "Enter" && !event.isComposing) typed(); };
    update();
    for (const old of this.#editors) if (row && old.row === row) this.#editors.delete(old);
    this.#editors.add({ row, typed, used: () => field.value.trim() !== "" && !(row?.dataset.removed === "true") && (!row || row.isConnected) });
    return make("div", "rules-editor", lists,
      make("div", "controls", button(words.leaveFolder, words.leaveFolder, () => pick("folder")), button(words.leaveFile, words.leaveFile, () => pick("file"))),
      make("p", "type", words.type), make("div", "field", field, button(words.add, words.add, typed)), help);
  }

  #helps = 0;

  // change is what the person has changed.
  #change() {
    const change = { add: [], remove: [], every: {}, exclude: difference(this.#was.rules, this.#rules), excludeIn: {},
      cloudFiles: this.#cloud === this.#was.cloud ? null : this.#cloud === "on" };
    for (const f of this.#folders) {
      if (!f.was) change.add.push({ path: f.path, every: f.every, exclude: names(f.rules) });
      else if (f.removed) change.remove.push(f.path);
      else {
        if (f.every !== f.was.every) change.every[f.path] = f.every;
        const rules = difference(f.was.rules, f.rules);
        if (!isSame(rules)) change.excludeIn[f.path] = rules;
      }
    }
    return change;
  }

  #isChanged() {
    if (!this.#was) return false;
    const c = this.#change();
    return c.add.length + c.remove.length + Object.keys(c.every).length + Object.keys(c.excludeIn).length > 0 || !isSame(c.exclude) || c.cloudFiles !== null ||
      Array.from(this.#editors).some((e) => e.used());
  }

  async #back() {
    if (this.#working) return;
    if (this.#isChanged() && await this.#ask(words.leaveTitle, words.leaveText, [words.stay, words.leave]) !== 1) return;
    this.#close();
  }

  async #save() {
    if (this.#working || !this.#was) return;
    this.#say("");
    // What was typed and not added is meant too.
    for (const editor of this.#editors) if (editor.used() && !await editor.typed()) return;
    if (!this.#isChanged()) {
      this.#close();
      return;
    }
    const visit = this.#visit;
    this.#busy(words.saving);
    const overview = await bridge.call("overview").catch(() => null);
    this.#busy("");
    if (visit !== this.#visit) return;
    const running = overview?.service === "running" && overview.folders.find((f) => f.progress);
    let use = true;
    if (running) {
      const name = shortName(baseName(running.path, this.#system()));
      const chosen = await this.#ask(words.busyTitle, fill(words.busyText, { name }), [words.busyNow, words.busyLater, words.cancel]);
      if (chosen !== 0 && chosen !== 1) return;
      use = chosen === 0;
    }
    const saved = await this.#work(use ? words.savingAndStarting : words.saving, "saveFolders", { change: this.#change(), version: this.#was.version, use }, (error) => {
      if (!afterSaving.includes(error.code)) return false;
      this.#close({ text: error.message, do: error.do, start: error.code === "not-started" });
      return true;
    });
    if (saved) this.#close({ text: words[saved.state], do: words[`${saved.state}Do`] ?? "", good: saved.state === "used" || saved.state === "waits" });
  }

  // work calls Go. It returns null if that failed, which failed can tell about.
  async #work(text, name, args, failed) {
    if (this.#working) return null;
    const visit = this.#visit;
    this.#say("");
    this.#busy(text, true);
    // What is changed while it is saved would be lost.
    element("edit-body").inert = name === "saveFolders";
    let result = null;
    let error = null;
    try {
      result = await bridge.call(name, args);
    } catch (wrong) {
      error = wrong;
    }
    if (visit !== this.#visit) return null;
    element("edit-body").inert = false;
    this.#busy("");
    if (error && !failed?.(error)) this.#fault(error, name === "saveFolders");
    return error ? null : result;
  }

  #busy(text, working = text !== "") {
    this.#working = working;
    element("edit-work").textContent = text;
    element("edit-work").hidden = text === "";
    for (const id of ["edit-save", "edit-back"]) element(id).ariaDisabled = String(working);
    if (text) this.#announce(text);
  }

  #fault(error, saving = false) {
    const lost = error.code === "no-answer";
    if (lost) this.#say(texts.noAnswer, saving ? words.unsure : texts.noAnswerShort);
    else this.#say(error.message, error.do);
    element("edit-again").hidden = !(error.code === "changed" || lost && saving);
  }

  #say(text, what = "") {
    element("edit-answer-text").textContent = text;
    element("edit-answer-do").textContent = what;
    element("edit-answer").hidden = text === "";
    element("edit-again").hidden = true;
  }

  // ask shows a question in front of the page, and returns the number of the button that was
  // pressed, or -1 after Escape. The first one is the main one.
  #ask(title, text, buttons) {
    const dialog = element("ask");
    element("ask-title").textContent = title;
    element("ask-text").textContent = text;
    return new Promise((done) => {
      let chosen = -1;
      element("ask-buttons").replaceChildren(...buttons.map((name, i) => button(name, name, () => {
        chosen = i;
        dialog.close();
      }, i === 0 ? "main" : "")));
      dialog.onclose = () => done(chosen);
      dialog.showModal();
      element("ask-buttons").firstChild.focus();
    });
  }

  #close(told) {
    this.#shown = false;
    this.#visit++;
    this.#busy("");
    this.#was = null;
    this.#editors.clear();
    element("edit").hidden = true;
    element("edit-body").replaceChildren();
    this.#leave(told);
  }
}
