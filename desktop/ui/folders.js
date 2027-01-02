// SPDX-License-Identifier: MPL-2.0

// The page about which folders are backed up and what is left out. It keeps what the person
// does in a draft, and sends only the difference when they press Save.
import { bridge } from "./bridge.js";
import { MailPart } from "./mail.js";
import { baseName, shortName, showPath } from "./paths.js";
import { fill, texts } from "./texts.js";

const words = texts.edit;
const choices = Object.keys(words.every);
// After these, the changes are saved, and the state tells the rest.
export const afterSaving = ["not-used", "not-started", "not-resumed"];

// savedAs is what to tell when the changes are saved, by how they are used.
export const savedAs = (state) => ({ text: words[state], do: words[`${state}Do`] ?? "", start: state === "waits", good: state === "used" });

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
// what to tell them there, and deleteOld when they go on to delete old backups.
export class FoldersPage {
  #leave;
  #deleteOld;
  #system;
  #announce;
  #shown = false;
  #visit = 0; // so that an answer for an earlier visit is not used
  #working = false;
  #was = null; // as the file is
  #folders = []; // the draft: path, full, every, rules, and was, or null for a new one
  #rules = [];
  #cloud = "";
  #battery = true;
  #photos = null; // on, portion and keepFree, the last two as in their fields
  #keep = null; // days and months, as in their fields
  #mail = null; // the MailPart on the page
  #editors = new Set(); // of the rules on the page
  #told = false; // what Go knows of changes that are not saved
  #asks = 0; // about the folders that are new or removed

  constructor({ leave, deleteOld, system, announce }) {
    this.#leave = leave;
    this.#deleteOld = deleteOld;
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
    this.#asks++;
    this.#was = null;
    this.#editors.clear();
    this.#tell();
    for (const id of ["begin", "tabs", "status"]) element(id).hidden = true;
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
    this.#folders = settings.folders.map((f) => ({ ...f, was: f, removed: false, notes: [], within: null }));
    this.#rules = [...settings.rules];
    this.#cloud = settings.cloud;
    this.#battery = settings.onBattery;
    this.#photos = { on: settings.photos === "on", portion: String(settings.photosPortion), keepFree: String(settings.photosKeepFree) };
    this.#keep = { days: String(settings.keepAllDays), months: String(settings.keepMonthly) };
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
    everywhere.append(this.#rulesEditor({ where: words.whereAll, rules: () => this.#rules, set: (rules) => { this.#rules = rules; }, folders: () => this.#there() }));
    const body = [
      make("section", "", make("h2", "", words.folders), list, add),
      ...(settings.photos ? [this.#photosPart()] : []),
      everywhere,
      make("section", "", make("h2", "", words.always), make("p", "quiet", words.alwaysText), pathIn("p", "always copy", settings.ownFiles)),
    ];
    if (settings.cloud) body.push(this.#cloudSwitch());
    body.push(this.#switch("battery", words.battery, words.batterySwitch, words.batteryText, this.#battery, (on) => { this.#battery = on; }));
    this.#mail = new MailPart({
      was: settings.mail,
      test: (args) => this.#work(texts.mail.testing, "testMail", args, null, {}),
      say: (text, what) => this.#say(text, what),
      announce: this.#announce,
      changed: () => this.#tell(),
    });
    body.push(make("section", "", make("h2", "", texts.mail.title), make("p", "quiet", texts.mail.text), ...this.#mail.body));
    const old = button(words.deleteOld, words.deleteOld, () => this.#goDelete());
    old.id = "delete-old";
    const advanced = make("details", "", make("summary", "", words.advanced), ...this.#keepPart(),
      make("h3", "", words.oldTitle), make("p", "quiet", words.advancedText), old);
    advanced.id = "advanced";
    body.push(make("section", "", advanced));
    element("edit-body").replaceChildren(...body);
  }

  // goDelete leaves for the pages where old backups are deleted. What is changed here would be
  // lost by that, and a folder that is removed counts only when that is saved.
  #goDelete() {
    if (this.#working) return;
    if (this.#isChanged()) this.#say(words.saveFirst, words.saveFirstDo);
    else this.#close(null, this.#deleteOld);
  }

  // there are the folders that are backed up after this, as they are written.
  #there() { return this.#folders.filter((f) => !f.removed).map((f) => f.path); }

  // draft is the page for Go, which knows links and what a rule leaves out.
  #draft() {
    return { folders: this.#folders.map(({ path, rules, removed }) => ({ path, rules: names(rules), removed })), rules: names(this.#rules) };
  }

  // changed is called after each change. It returns when what the page says is right again.
  #changed() {
    this.#tell();
    return this.#askWithin();
  }

  // tell lets Go know if there are changes that are not saved, so that it asks before the app
  // ends.
  #tell() {
    const changed = this.#isChanged();
    if (changed === this.#told) return;
    this.#told = changed;
    bridge.call("unsaved", { changed }).catch(() => {});
  }

  // askWithin finds out if the folders that are new or removed are in another one.
  async #askWithin() {
    const ask = ++this.#asks;
    const asked = this.#folders.filter((f) => f.removed || !f.was);
    if (asked.length === 0) return;
    let all = [];
    try {
      all = await bridge.call("within", { draft: this.#draft() });
    } catch (error) {
      if (ask === this.#asks && this.#was) this.#fault(error);
    }
    if (ask !== this.#asks || !this.#was) return;
    for (const folder of asked) {
      folder.within = all.find((r) => r.path === folder.path) ?? null;
      const at = element("edit-folders").children[this.#folders.indexOf(folder)].querySelector(".within");
      const text = folder.removed ? this.#stillIn(folder) : this.#alsoIn(folder);
      if (!folder.removed) at.hidden = text === "";
      if (at.textContent !== text) at.textContent = text;
    }
  }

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
        this.#changed();
      }, "keep");
      const details = make("details", "", make("summary", "", texts.details), make("p", "kept-for", this.#keptFor()));
      details.firstChild.ariaLabel = `${texts.details}. ${name}`;
      row.replaceChildren(head, keep, make("div", "note", make("p", "", make("span", "within", this.#stillIn(folder)), words.removedKept), details));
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
    select.onchange = () => { folder.every = select.value; this.#changed(); };
    const remove = button(words.remove, fill(words.removeOne, { name }), () => this.#removeFolder(row, folder), "remove");
    const summary = make("summary");
    const where = fill(words.whereHere, { name });
    const count = () => {
      summary.textContent = fill(words.onlyHere, { count: folder.rules.length || words.none });
      summary.ariaLabel = `${summary.textContent}. ${where}`;
    };
    count();
    const rules = make("details", "", summary, this.#rulesEditor({
      where, name, rules: () => folder.rules, folders: () => [folder.path],
      set: (now) => { folder.rules = now; count(); },
    }, row));
    const also = folder.was ? [] : [make("p", "note within", this.#alsoIn(folder))];
    for (const note of also) note.hidden = note.textContent === "";
    row.replaceChildren(head, make("div", "controls", select, remove), ...folder.notes.map((text) => make("p", "note", text)), ...also, rules);
  }

  // stillIn tells what becomes of a folder that is removed, or "" while that is not known.
  #stillIn({ within }) {
    if (!within) return "";
    const text = within.in === "" ? words.removed : within.leftOut ? words.removedLeftOut : words.removedWithin;
    return `${fill(text, { other: within.in })} `;
  }

  // alsoIn is for a new folder.
  #alsoIn({ within }) {
    return within?.in ? fill(within.leftOut ? words.inOtherLeftOut : words.inOther, { other: within.in }) : "";
  }

  async #removeFolder(row, folder) {
    if (this.#working) return;
    this.#say("");
    if (this.#there().length === 1) {
      this.#say(words.last);
      return;
    }
    if (folder.was) {
      folder.removed = true;
      folder.within = null;
      this.#fillRow(row, folder);
      row.querySelector(".keep").focus();
      await this.#changed();
      if (folder.removed && row.isConnected) this.#announce(row.querySelector(".note p").textContent);
      return;
    }
    this.#folders = this.#folders.filter((f) => f !== folder);
    row.remove();
    element("add-folder").focus();
    this.#changed();
  }

  async #addFolder() {
    const picked = await this.#work(words.dialog, "pickFolder", { draft: this.#draft() });
    if (!picked) return;
    const list = element("edit-folders");
    const old = picked.again ? this.#folders.findIndex((f) => f.path === picked.again) : -1;
    if (old >= 0) { // which was removed before
      this.#folders[old].removed = false;
      this.#fillRow(list.children[old], this.#folders[old]);
      list.children[old].querySelector("select").focus();
      this.#changed();
      return;
    }
    const folder = { ...picked, every: "24h", rules: [], missing: false, removed: false, within: null, was: null };
    this.#folders.push(folder);
    const row = this.#row(folder);
    list.append(row);
    row.querySelector("select").focus();
    await this.#changed();
    if (row.isConnected) this.#announce([fill(words.added, { name: this.#name(folder) }), ...folder.notes, this.#alsoIn(folder)].join(" "));
  }

  #cloudSwitch() {
    const text = fill(words.cloudText, { on: words.cloudOn[this.#system() === "windows" ? "windows" : "darwin"] });
    return this.#switch("cloud", words.cloud, words.cloudSwitch, text, this.#cloud === "on", (on) => { this.#cloud = on ? "on" : "off"; });
  }

  // switch is a part of the page with one switch. set is called when the person uses it.
  #switch(id, title, name, about, on, set) {
    const box = make("input");
    Object.assign(box, { type: "checkbox", id, checked: on });
    box.setAttribute("role", "switch");
    box.setAttribute("aria-describedby", `${id}-text`);
    box.onchange = () => { set(box.checked); this.#changed(); };
    const text = make("p", "quiet", about);
    text.id = `${id}-text`;
    return make("section", "", make("h2", "", title), make("label", "switch", box, name), text);
  }

  // photosPart is about the Photos library. What it says is for the switch and the sizes as they
  // are on the page.
  #photosPart() {
    const was = this.#was;
    const box = make("input");
    Object.assign(box, { type: "checkbox", id: "photos", checked: this.#photos.on });
    box.setAttribute("role", "switch");
    box.setAttribute("aria-describedby", "photos-text");
    const text = make("p", "quiet");
    text.id = "photos-text";
    const notes = make("div", "photos-notes");
    const size = (name, label, least) => {
      const field = make("input");
      Object.assign(field, { type: "number", id: `photos-${name}`, min: least, step: 1, value: this.#photos[name] });
      field.setAttribute("aria-describedby", "photos-sizes");
      field.oninput = () => { this.#photos[name] = field.value; update(); this.#changed(); };
      return make("label", "size", make("span", "", label), field, words.gigabytes);
    };
    const help = make("p", "quiet", words.photosSizes);
    help.id = "photos-sizes";
    const sizes = make("div", "sizes", size("portion", words.photosPortion, 1), size("keepFree", words.photosKeepFree, was.photosLeastFree), help);
    const update = () => {
      const { on, keepFree } = this.#photos;
      text.textContent = on ? fill(words.photosOn, { saved: was.photosSaved }).trim() : words.photosOff;
      const told = [];
      if (on) told.push(fill(words.photosFills, { free: Number(keepFree) >= was.photosLeastFree ? keepFree : was.photosLeastFree }));
      if (on && was.photos === "off") told.push(words.photosAsks);
      if (!on && was.photos === "on") told.push(`${words.photosStops} ${words.removedKept}`);
      notes.replaceChildren(...told.map((note) => make("p", "note", note)));
      notes.hidden = told.length === 0;
      sizes.hidden = !on;
    };
    box.onchange = () => {
      this.#photos.on = box.checked;
      update();
      this.#announce(notes.hidden ? text.textContent : Array.from(notes.children, (note) => note.textContent).join(" "));
      this.#changed();
    };
    update();
    return make("section", "", make("h2", "", texts.photos), make("label", "switch", box, words.photosSwitch), text, notes, sizes);
  }

  // photosChange is what to change about the Photos library, or null.
  #photosChange() {
    const { on, portion, keepFree } = this.#photos;
    const was = this.#was;
    const same = on === (was.photos === "on") && (!on || (Number(portion) === was.photosPortion && Number(keepFree) === was.photosKeepFree));
    if (!was.photos || same) return null;
    return on ? { enabled: true, portion: Number(portion), keepFree: Number(keepFree) } : { enabled: false, portion: was.photosPortion, keepFree: was.photosKeepFree };
  }

  // wrongSize is the field for the photos with what cannot be a size, or null.
  #wrongSize() {
    if (!this.#was.photos || !this.#photos.on) return null;
    return ["portion", "keepFree"].map((name) => element(`photos-${name}`)).find((field) => field.value === "" || !field.checkValidity()) ?? null;
  }

  // keepPart is how long backups are kept, in all folders.
  #keepPart() {
    const note = make("p", "note", words.keepLess);
    note.id = "keep-less";
    const update = () => {
      note.hidden = !this.#keepsLess();
      for (const text of element("edit-body").querySelectorAll(".kept-for")) text.textContent = this.#keptFor();
    };
    const size = (name, label, least, unit) => {
      const field = make("input");
      Object.assign(field, { type: "number", id: `keep-${name}`, min: least, step: 1, value: this.#keep[name] });
      field.setAttribute("aria-describedby", "keep-text");
      field.oninput = () => {
        const told = !note.hidden;
        this.#keep[name] = field.value;
        update();
        if (!note.hidden && !told) this.#announce(words.keepLess);
        this.#changed();
      };
      return make("label", "size", make("span", "", label), field, unit);
    };
    const text = make("p", "quiet", words.keepText);
    text.id = "keep-text";
    update();
    return [make("h3", "", words.keepTitle), text,
      make("div", "sizes", size("days", words.keepDays, 1, words.days), size("months", words.keepMonths, 0, words.months), note)];
  }

  // wrongKeep is the field with what cannot be how long backups are kept, or null.
  #wrongKeep() {
    return ["days", "months"].map((name) => element(`keep-${name}`)).find((field) => field.value === "" || !field.checkValidity()) ?? null;
  }

  // keepChange is what to change about how long backups are kept, or null.
  #keepChange() {
    const { days, months } = this.#keep;
    const same = days !== "" && months !== "" && Number(days) === this.#was.keepAllDays && Number(months) === this.#was.keepMonthly;
    return same ? null : { keepAllDays: Number(days), keepMonthly: Number(months) };
  }

  // keepsLess tells whether backups may be deleted that are kept now. An empty field is not a
  // choice yet.
  #keepsLess() {
    const { days, months } = this.#keep;
    return days !== "" && Number(days) < this.#was.keepAllDays || months !== "" && Number(months) < this.#was.keepMonthly;
  }

  // keptFor tells how long backups are kept, as it is on the page.
  #keptFor() {
    const days = this.#keep.days || this.#was.keepAllDays;
    const months = this.#keep.months || this.#was.keepMonthly;
    return fill(Number(months) > 0 ? words.removedDetails : words.removedDetailsDays, { days, months });
  }

  // rulesEditor is a list of rules that can be changed. rules returns them, set changes them,
  // and folders are those that they are for. where says that to a screen reader. row and name are
  // the folder that it is in, if any.
  #rulesEditor({ where, name, rules, set, folders }, row = null) {
    const labelled = (text, onclick) => button(text, `${text} ${where}`, onclick);
    const lists = make("div", "groups");
    let shown = new Map(); // the groups on the page, by what they are for
    // update writes the lists again. A group that is open stays so, and that is asked of the
    // group, as its event comes late. opened has those to open.
    const update = (opened = []) => {
      const open = new Set([...opened, ...Array.from(shown).filter(([, group]) => group.open).map(([about]) => about)]);
      shown = new Map();
      const groups = new Map([["", []]]);
      for (const rule of rules()) groups.set(rule.about, [...(groups.get(rule.about) ?? []), rule]);
      if (groups.size > 1 && groups.get("").length === 0) groups.delete("");
      lists.replaceChildren(...Array.from(groups, ([about, all]) => {
        const list = make("ul", "rules", ...all.map((rule) => make("li", "", make("code", "copy", rule.rule),
          button(words.remove, row ? fill(words.removeHere, { rule: rule.rule, name }) : fill(words.removeOne, { name: rule.rule }), (event) => remove(rule, event)))));
        list.setAttribute("role", "list");
        if (about === "") return make("div", "", ...(groups.size > 1 ? [make("h3", "", words.own)] : []), ...(all.length ? [list] : row ? [] : [make("p", "quiet", words.nothing)])); // its summary tells it
        const group = make("details", "", make("summary", "", fill(words.group, { about, count: all.length })), list);
        group.open = open.has(about);
        shown.set(about, group);
        return group;
      }));
    };
    const remove = (rule, event) => {
      if (this.#working) return;
      const all = Array.from(lists.querySelectorAll("button"));
      const at = all.indexOf(event.currentTarget);
      set(rules().filter((r) => r !== rule));
      update();
      // The keyboard goes to what has come in its place, if that can be seen.
      const next = Array.from(lists.querySelectorAll("button"))[at];
      (next?.checkVisibility?.() ?? next?.getClientRects().length ? next : field).focus({ preventScroll: event.detail > 0 }); // which is a mouse
      this.#announce(fill(words.ruleRemoved, { rule: rule.rule }));
      this.#changed();
    };
    const add = (found) => {
      const fresh = found.filter((rule) => !names(rules()).includes(rule.rule));
      const told = { rule: names(fresh.length ? fresh : found).join(", ") };
      if (fresh.length === 0) {
        this.#say(fill(words.ruleThere, told));
        return;
      }
      set([...rules(), ...fresh]);
      update(fresh.map((rule) => rule.about));
      this.#announce(fill(words.ruleAdded, told));
    };
    const pick = async (kind) => {
      const found = await this.#work(words.dialog, "pickRule", { kind, folders: folders() });
      if (!found) return;
      add(found);
      this.#changed();
    };
    const field = make("input");
    Object.assign(field, { type: "text", autocomplete: "off", spellcheck: false, ariaLabel: `${words.type}. ${where}` });
    field.setAttribute("autocapitalize", "none");
    field.oninput = () => this.#tell();
    const help = make("p", "quiet lines", words.help);
    help.id = `rule-help-${++this.#helps}`;
    field.setAttribute("aria-describedby", help.id);
    // typed adds what is in the field. It returns false if that is no rule.
    const typed = async () => {
      if (field.value.trim() === "") return true;
      const found = await this.#work("", "checkRule", { rule: field.value, folders: folders() });
      if (!found) {
        field.focus();
        return false;
      }
      field.value = "";
      add(found);
      this.#changed();
      return true;
    };
    field.onkeydown = (event) => { if (event.key === "Enter" && !event.isComposing) typed(); };
    update();
    for (const old of this.#editors) if (row && old.row === row) this.#editors.delete(old);
    this.#editors.add({ row, typed, used: () => field.value.trim() !== "" && !(row?.dataset.removed === "true") && (!row || row.isConnected) });
    return make("div", "rules-editor", lists,
      make("div", "controls", labelled(words.leaveFolder, () => pick("folder")), labelled(words.leaveFile, () => pick("file"))),
      make("p", "type", words.type), make("div", "field", field, labelled(words.add, typed)), help);
  }

  #helps = 0;

  // change is what the person has changed.
  #change() {
    const change = { add: [], remove: [], every: {}, exclude: difference(this.#was.rules, this.#rules), excludeIn: {},
      cloudFiles: this.#cloud === this.#was.cloud ? null : this.#cloud === "on", onBattery: this.#battery === this.#was.onBattery ? null : this.#battery, photos: this.#photosChange(), retention: this.#keepChange(), mail: this.#mail.change() };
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
    return c.add.length + c.remove.length + Object.keys(c.every).length + Object.keys(c.excludeIn).length > 0 || !isSame(c.exclude) || c.cloudFiles !== null || c.onBattery !== null || c.photos !== null || c.retention !== null || c.mail !== null ||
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
    const wrong = this.#wrongSize();
    if (wrong) {
      this.#say(fill(words.photosWrong, { least: this.#was.photosLeastFree }));
      wrong.focus();
      return;
    }
    const wrongKeep = this.#wrongKeep();
    if (wrongKeep) {
      element("advanced").open = true;
      this.#say(words.keepWrong);
      wrongKeep.focus();
      return;
    }
    if (!this.#mail.check()) return;
    if (this.#keepsLess() && await this.#ask(words.keepAskTitle, fill(words.keepAskText, { kept: this.#keptFor() }), [words.cancel, words.keepAskDo]) !== 1) return;
    // Without an answer, it is not known if this stops a backup.
    const overview = await this.#work(words.saving, "overview", {});
    if (!overview) return;
    const running = overview.service === "running" && overview.folders.find((f) => f.progress);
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
    if (saved) this.#close(savedAs(saved.state));
  }

  // work calls Go. It returns null if that failed, which failed can tell about, and nothing if
  // Go has nothing to return.
  async #work(text, name, args, failed, nothing = null) {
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
    return error ? null : result ?? nothing;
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

  #close(told, leave = this.#leave) {
    this.#shown = false;
    this.#visit++;
    this.#busy("");
    this.#was = null;
    this.#editors.clear();
    this.#tell();
    element("edit").hidden = true;
    element("edit-body").replaceChildren();
    leave(told);
  }
}
