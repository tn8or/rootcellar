// SPDX-License-Identifier: MPL-2.0

// The pages for getting files back: which folder, which backup, what of it, where to, how it
// goes, and how it went. The page never names a place: only Go chooses that.
import { bridge } from "./bridge.js";
import { baseName, shortName, showPath } from "./paths.js";
import { fill, texts } from "./texts.js";

const words = texts.restore;
const lookEvery = 1000; // while files are restored and the window can be seen
const daysAtATime = 30;
const manyFiles = 20; // from this on, a name can be looked for
const typingPause = 250;
const longBackup = 3600000; // from this on, its end is told among the times

const element = (id) => document.getElementById(id);
const number = (n) => new Intl.NumberFormat("en").format(n);
const count = (text, n) => fill(n === 1 ? text.one : text.more, { count: number(n) });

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

const paragraph = (text, className = "") => make("p", className, text);

function pathIn(name, className, text, base) {
  const made = make(name, `path ${className}`);
  showPath(made, text, base);
  return made;
}

function list(className, ...rows) {
  const made = make("ul", className, ...rows);
  made.setAttribute("role", "list");
  return made;
}

function symbol(kind) {
  const space = "http://www.w3.org/2000/svg";
  const made = document.createElementNS(space, "svg");
  made.setAttribute("class", "kind");
  made.setAttribute("aria-hidden", "true");
  const use = document.createElementNS(space, "use");
  use.setAttribute("href", `#${kind === "folder" ? "folder" : "file"}`);
  made.append(use);
  return made;
}

// A folder of another computer can be from another system than this one.
const nameOf = (folder) => baseName(folder, /^([A-Za-z]:|\\\\)/.test(folder) ? "windows" : "other");

const part = (time, options) => new Intl.DateTimeFormat("en-GB", options).format(time);
const clock = (time, seconds = false) => part(time, { hour: "2-digit", minute: "2-digit", hourCycle: "h23", ...(seconds ? { second: "2-digit" } : {}) });
const sameDay = (a, b) => new Date(a).toDateString() === new Date(b).toDateString();

// dayOf says a day as people do, such as "Yesterday" or "Wednesday 30 December". The year is
// told if it is not this one.
function dayOf(time, weekday = true) {
  const today = new Date();
  if (sameDay(time, today)) return words.today;
  if (sameDay(time, new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1))) return words.yesterday;
  const day = `${part(time, { day: "numeric" })} ${part(time, { month: "long" })}`;
  const year = new Date(time).getFullYear() === today.getFullYear() ? "" : ` ${new Date(time).getFullYear()}`;
  return `${weekday ? `${part(time, { weekday: "long" })} ` : ""}${day}${year}`;
}

const at = (time, weekday) => fill(words.at, { day: dayOf(time, weekday), time: clock(time) });

// within is for the middle of a sentence. The names of days keep their capital.
function within(time, weekday) {
  const text = at(time, weekday);
  return [words.today, words.yesterday].includes(dayOf(time)) ? text.charAt(0).toLowerCase() + text.slice(1) : text;
}

// RestorePages is shown in place of the state, or of the pages for the first start.
export class RestorePages {
  #announce;
  #leave = null; // what to do when the person leaves
  #step = ""; // the page that is shown; "" for none
  #visit = 0; // counts the pages, so that an answer for an earlier one is not used
  #working = false;
  #cancelled = false; // the person does not want to wait for what goes on
  #history = null;
  #source = null; // the folder that was chosen, of the history
  #backup = null; // the time that was chosen
  #trail = []; // the folders from the top to the one that is shown, each with name and path
  #item = null; // what is restored
  #got = false; // something was restored in this visit
  #day = ""; // when the page was made, as it says "today"
  #timer = 0;
  #main = null;
  #other = null;
  #back = null;

  constructor({ announce }) {
    this.#announce = announce;
    for (const [id, name] of [["past-main", "main"], ["past-other", "other"], ["past-back", "back"]]) {
      element(id).onclick = () => { if (!this.#working) this.#press(name); };
    }
    element("past-cancel").textContent = words.cancel;
    element("past-cancel").onclick = () => {
      this.#cancelled = true;
      element("past-work-text").textContent = words.stopping;
      bridge.call("cancelReading").catch(() => {});
    };
    addEventListener("visibilitychange", () => this.#seen());
  }

  get shown() { return this.#step !== ""; }

  #press(name) { ({ main: this.#main, other: this.#other, back: this.#back })[name]?.(); }

  // open shows the first page, or the restore that goes on. leave is called when the person
  // has left the pages, and is told if files were restored.
  open(leave) {
    this.#leave = leave;
    this.#history = this.#source = this.#backup = this.#item = null;
    this.#got = false;
    this.#load();
  }

  async #load() {
    this.#page("looking", { title: words.title, back: [words.back, () => this.#close()] });
    const failed = (error) => {
      if (error.code === "cancelled") {
        this.#close();
        return true;
      }
      this.#buttons([words.again, () => this.#load()], null, [words.back, () => this.#close()]);
      return false;
    };
    const now = await this.#work(words.looking, "restoring", {}, { failed });
    if (!now) return;
    if (now.state !== "none") {
      this.#went(now);
      return;
    }
    const history = await this.#work(words.looking, "backups", { folder: "" }, { cancel: true, failed });
    if (!history) return;
    this.#history = history;
    this.#first();
  }

  // first is the first page with a choice. Where there is only one folder, that is the time.
  #first() {
    if (this.#history.folders.length === 1) this.#times(this.#history.folders[0]);
    else this.#folders();
  }

  // page shows a new page. It gets the keyboard, and so a screen reader reads its title.
  #page(step, { title, text = "", body = [], main, other, back }) {
    this.#step = step;
    this.#visit++;
    this.#working = false;
    this.#day = new Date().toDateString();
    clearTimeout(this.#timer);
    for (const id of ["begin", "status", "setup"]) element(id).hidden = true;
    const page = element("past");
    page.hidden = false;
    page.dataset.step = step;
    if (element("past-title").textContent !== title) element("past-title").textContent = title;
    element("past-title").title = title;
    element("past-text").textContent = text;
    element("past-text").hidden = text === "";
    element("past-body").replaceChildren(...body);
    this.#say("");
    element("past-work").hidden = true;
    this.#buttons(main, other, back);
    element("main").scrollTop = 0;
    this.#announce("");
    element("past-title").focus({ preventScroll: true });
  }

  // buttons sets the three: each has a text and what it does, or is not there.
  #buttons(main, other, back) {
    [this.#main, this.#other, this.#back] = [main?.[1], other?.[1], back?.[1]];
    for (const [id, it] of Object.entries({ "past-main": main, "past-other": other, "past-back": back })) {
      element(id).hidden = !it;
      element(id).textContent = it?.[0] ?? "";
      element(id).ariaDisabled = "false";
    }
  }

  #say(text, what = "") {
    if (element("past-answer-text").textContent !== text) element("past-answer-text").textContent = text;
    if (element("past-answer-do").textContent !== what) element("past-answer-do").textContent = what;
    element("past-answer").hidden = text === "";
  }

  #fault(error) {
    if (error.code === "no-answer") this.#say(texts.noAnswer, texts.noAnswerShort);
    else this.#say(error.message, error.do);
  }

  // work calls Go and shows that it goes on. It returns undefined if that failed, which failed
  // can tell about, or if there is another page meanwhile.
  async #work(text, name, args = {}, { cancel = false, failed } = {}) {
    if (this.#working) return undefined;
    const visit = this.#visit;
    const buttons = ["past-main", "past-other", "past-back"];
    clearTimeout(this.#timer);
    this.#working = true;
    this.#cancelled = false;
    this.#say("");
    element("past-work-text").textContent = text;
    element("past-work").hidden = false;
    element("past-cancel").hidden = !cancel;
    this.#announce(text);
    for (const id of buttons) element(id).ariaDisabled = "true";
    let result;
    let error = null;
    try {
      result = await bridge.call(name, args);
    } catch (wrong) {
      error = wrong;
    }
    if (visit !== this.#visit) return undefined;
    this.#working = false;
    const hadFocus = document.activeElement === element("past-cancel");
    element("past-work").hidden = true;
    this.#announce("");
    for (const id of buttons) element(id).ariaDisabled = "false";
    if (hadFocus) element("past-title").focus({ preventScroll: true });
    // The answer can have been on its way when the person pressed Cancel.
    if (this.#cancelled) error = { code: "cancelled" };
    if (!error) return result;
    if (!failed?.(error) && error.code !== "cancelled") this.#fault(error);
    return undefined;
  }

  // whose tells of another computer, and nothing for this one.
  #whose(source) {
    if (!source.other) return "";
    return source.computer ? fill(words.otherNamed, { computer: source.computer }) : words.other;
  }

  #folders() {
    const rows = this.#history.folders.map((source) => {
      const name = nameOf(source.folder);
      const head = make("span", "line", pathIn("span", "strong", name));
      if (source.other) head.append(make("span", "tag", this.#whose(source)));
      const choose = make("button", "row", head);
      if (name !== source.folder) choose.append(pathIn("span", "quiet where", source.folder, name));
      choose.append(make("span", "", fill(words.newest, { time: within(source.backups[0].began) })));
      choose.type = "button";
      choose.onclick = () => { if (!this.#working) this.#times(source); };
      return make("li", "", choose);
    });
    const body = [list("card rows", ...rows)];
    if (this.#history.folders.some((source) => source.other)) body.push(paragraph(words.otherText, "quiet"));
    this.#page("folders", { title: words.foldersTitle, text: words.foldersText, body, back: [words.back, () => this.#close()] });
  }

  // times shows the backups of one folder by day. Most people want one of the newest.
  #times(source) {
    this.#source = source;
    const days = [];
    for (const backup of source.backups) {
      if (days.length === 0 || !sameDay(days.at(-1)[0].began, backup.began)) days.push([]);
      days.at(-1).push(backup);
    }
    const all = list("days");
    all.id = "past-days";
    const older = button(words.older, words.older, () => {
      const first = all.children.length;
      add();
      all.children[first]?.querySelector("button").focus();
    });
    const add = () => {
      all.append(...days.slice(all.children.length, all.children.length + daysAtATime).map((day) => this.#dayRow(day)));
      older.hidden = all.children.length === days.length;
    };
    add();
    const body = [pathIn("p", "strong copy", source.folder, nameOf(source.folder))];
    if (source.other) body.push(paragraph(source.computer ? fill(words.madeByNamed, { computer: source.computer }) : words.madeBy, "quiet"));
    if (this.#history.partly) body.push(paragraph(words.partly, "note"));
    body.push(all, older);
    const back = this.#history.folders.length === 1 ? () => this.#close() : () => this.#folders();
    this.#page("times", { title: words.timesTitle, text: words.timesText, body, back: [words.back, back] });
  }

  #dayRow(day) {
    const times = day.map((backup) => {
      const twice = day.some((other) => other !== backup && clock(other.began) === clock(backup.began));
      const time = clock(backup.began, twice);
      let ended = "";
      if (backup.ended - backup.began >= longBackup) {
        ended = sameDay(backup.began, backup.ended) ? fill(words.endedAt, { time: clock(backup.ended) }) : fill(words.endedOn, { time: within(backup.ended) });
      }
      return button(time + ended, fill(words.at, { day: dayOf(backup.began), time }) + ended, () => {
        if (!this.#working) this.#choose(backup);
      });
    });
    return make("li", "", make("h2", "", dayOf(day[0].began)), make("div", "controls", ...times));
  }

  #choose(backup) {
    this.#backup = backup;
    this.#browse([{ name: nameOf(this.#source.folder), path: this.#source.path }]);
  }

  #ask(path, find = "", from = 0) { return { snapshot: this.#backup.id, path, find, from }; }

  // browse shows one folder of the backup. trail has the way to it.
  async #browse(trail) {
    const here = trail.at(-1);
    const listing = await this.#work(words.opening, "listBackup", this.#ask(here.path), { cancel: true });
    if (!listing) return;
    this.#trail = trail;
    const { began, ended } = this.#backup;
    const done = sameDay(began, ended) ? fill(words.doneAt, { time: clock(ended) }) : fill(words.doneOn, { time: within(ended) });
    const text = ended ? fill(words.browseText, { began: within(began), done }) : fill(words.browseUnknown, { began: within(began) });

    const body = [];
    if (trail.length > 1) {
      const way = make("nav", "way", ...trail.slice(0, -1).map(({ name }, i) => {
        const up = button(shortName(name), name, () => this.#browse(trail.slice(0, i + 1)));
        up.title = name;
        return up;
      }));
      way.ariaLabel = words.way;
      body.push(way);
    }
    if (listing.total === 0) body.push(paragraph(words.empty));
    else body.push(...this.#files(trail, listing));
    const back = trail.length > 1 ? () => this.#browse(trail.slice(0, -1)) : () => this.#times(this.#source);
    this.#page("browse", { title: here.name, text, body, main: [words.all, () => this.#place(here)], back: [words.back, back] });
  }

  // files is the list, in parts, as a folder can have a million.
  #files(trail, listing) {
    const here = trail.at(-1);
    const rows = list("card files");
    rows.id = "past-list";
    const told = paragraph("", "quiet");
    told.role = "status";
    let find = "";
    const more = button(words.more, words.more, async () => {
      const first = rows.children.length;
      const next = await this.#work(words.opening, "listBackup", this.#ask(here.path, find, first), { cancel: true });
      if (!next) return;
      show(next);
      rows.children[first]?.querySelector(".get").focus();
    });
    const show = (part) => {
      rows.append(...part.entries.map((entry) => this.#row(trail, entry)));
      const shown = rows.children.length;
      rows.hidden = shown === 0;
      more.hidden = shown >= part.found || part.entries.length === 0;
      if (part.found === 0) told.textContent = words.notFound;
      else if (shown < part.found) told.textContent = fill(find ? words.someFound : words.some, { shown: number(shown), all: number(part.found) });
      else told.textContent = find ? fill(words.found, { count: number(part.found) }) : "";
    };
    show(listing);
    const all = [rows, make("div", "controls more", told, more)];
    if (listing.total <= manyFiles) return all;

    const field = make("input");
    Object.assign(field, { type: "search", id: "past-find", autocomplete: "off", spellcheck: false });
    field.setAttribute("autocapitalize", "none");
    const label = make("label", "strong", words.find);
    label.htmlFor = field.id;
    // An answer for what was typed before is not used. The field stays as it is meanwhile.
    let asked = 0;
    field.oninput = () => {
      const mine = ++asked;
      clearTimeout(this.#timer);
      this.#timer = setTimeout(async () => {
        const visit = this.#visit;
        const wanted = field.value.trim();
        try {
          const found = await bridge.call("listBackup", this.#ask(here.path, wanted));
          if (visit !== this.#visit || mine !== asked) return;
          find = wanted;
          rows.replaceChildren();
          this.#say("");
          show(found);
        } catch (error) {
          if (visit === this.#visit && mine === asked && error.code !== "cancelled") this.#fault(error);
        }
      }, typingPause);
    };
    return [label, make("div", "field", field), ...all];
  }

  #row(trail, entry) {
    const isFolder = entry.kind === "folder";
    const name = isFolder ? make("button", "name path") : make("span", "name path");
    showPath(name, entry.name);
    if (isFolder) {
      name.type = "button";
      name.ariaLabel = fill(words.open, { name: entry.name });
      name.onclick = () => this.#browse([...trail, entry]);
    }
    const facts = [words.kinds[entry.kind] ?? entry.size, entry.changed ? fill(words.changed, { time: within(entry.changed, false) }) : ""];
    const get = button(words.get, fill(words.getOne, { name: entry.name }), () => this.#place(entry), "get");
    return make("li", "", symbol(entry.kind), make("div", "words", name, paragraph(facts.filter(Boolean).join(" · "), "quiet")), get);
  }

  // place shows where the files will be. Go suggests a new folder, or the person chooses in
  // the dialog of the system.
  async #place(item, problem = null) {
    if (this.#working) return;
    this.#item = item;
    let wrong = problem;
    const failed = (error) => {
      wrong ??= error;
      return true;
    };
    const suggested = await this.#work(words.placing, "restorePlace", { snapshot: this.#backup.id, choose: false }, { failed });
    if (!suggested && !wrong) return;

    const where = make("div", "box");
    const title = make("h2", "", words.into);
    const choose = button("", "", async () => {
      const chosen = await this.#work(words.dialog, "restorePlace", { snapshot: this.#backup.id, choose: true });
      if (!chosen) return; // they have changed their mind, or it is told what was wrong
      show(chosen.place);
      this.#announce(fill(words.chosen, { place: chosen.place }));
    });
    const show = (place) => {
      where.replaceChildren(title, ...(place ? [pathIn("p", "strong copy", place, nameOf(place)), paragraph(words.newFolder, "quiet")] : [paragraph(words.noPlace)]), choose);
      choose.textContent = place ? words.otherPlace : words.choosePlace;
      this.#buttons(place ? [words.getIt, () => this.#start()] : null, null, [words.back, () => this.#browse(this.#trail)]);
    };
    const what = make("div", "", pathIn("p", "strong copy", item.name), paragraph(fill(words.from, { time: within(this.#backup.began) }), "quiet"));
    this.#page("place", { title: words.placeTitle, body: [what, where, paragraph(words.safe)] });
    show(suggested?.place ?? "");
    if (wrong) this.#fault(wrong);
  }

  async #start() {
    const began = await this.#work(words.starting, "restore", { snapshot: this.#backup.id, path: this.#item.path }, {
      failed: (error) => {
        if (error.code === "busy") {
          this.#run();
          return true;
        }
        if (error.code !== "no-place") return false;
        this.#place(this.#item, error);
        return true;
      },
    });
    if (began !== undefined) this.#run();
  }

  // run shows a restore that goes on, until it has ended.
  #run(now = null) {
    const name = this.#item?.name ?? "";
    const bar = make("progress");
    bar.ariaLabel = words.runTitle;
    const phase = paragraph("", "strong");
    const done = paragraph("", "quiet lines");
    const room = paragraph(words.roomUnknown, "note");
    room.hidden = true;
    const body = [...(name ? [pathIn("p", "strong copy", name)] : []), make("div", "going", phase, bar, done), room, paragraph(words.runText, "quiet")];
    const stop = async () => {
      const visit = this.#visit;
      if (await this.#confirm(words.stopTitle, words.stopText, [words.goOn, words.stopNow]) !== 1 || visit !== this.#visit) return;
      element("past-other").focus();
      this.#stopping = true;
      element("past-other").textContent = words.stopping;
      element("past-other").ariaDisabled = "true";
      bridge.call("cancelRestore").catch((error) => {
        if (visit !== this.#visit) return;
        this.#stopping = false;
        element("past-other").textContent = words.stop;
        element("past-other").ariaDisabled = "false";
        this.#fault(error);
      });
    };
    this.#stopping = false;
    this.#page("run", { title: words.runTitle, body, other: [words.stop, () => { if (!this.#stopping) stop(); }] });
    this.#show = ({ progress: p }) => {
      const text = words.phases[p.phase] ?? words.phases.looking;
      if (phase.textContent !== text) {
        phase.textContent = text;
        this.#announce(text);
      }
      if (p.percent < 0 || p.phase === "checking") bar.removeAttribute("value");
      else {
        bar.max = 100;
        bar.value = p.percent;
      }
      const told = [p.total && p.phase === "fetching" ? fill(words.doneOf, { done: p.done, total: p.total }) : "", p.left ? fill(texts.left, { time: p.left }) : ""];
      done.textContent = told.filter(Boolean).join(" · ");
      room.hidden = !p.roomUnknown;
    };
    if (now) this.#show(now);
    this.#look();
  }

  #show = null;
  #stopping = false;

  // look asks how the restore goes, and again after a while for as long as the window can be
  // seen.
  async #look() {
    clearTimeout(this.#timer);
    const visit = this.#visit;
    try {
      const now = await bridge.call("restoring");
      if (visit !== this.#visit) return;
      if (now.state !== "running") {
        this.#went(now);
        return;
      }
      this.#say("");
      this.#show(now);
    } catch (error) {
      if (visit !== this.#visit) return;
      this.#fault(error); // it may still go on
    }
    clearTimeout(this.#timer);
    if (document.visibilityState === "visible") this.#timer = setTimeout(() => this.#look(), lookEvery);
  }

  // went shows what there is to tell about a restore.
  #went(now) {
    element("ask").close(); // what it asks is over
    if (now.state === "running") {
      this.#run(now);
      return;
    }
    const went = now.outcome;
    if (!went) {
      this.#page("ended", { title: words.lostTitle, text: words.lostText, main: [words.again, () => this.#load()], back: [words.close, () => this.#close()] });
      return;
    }
    if (went.folder) this.#got = true;
    const nothing = !went.folder && went.failed.length === 0;
    if (nothing && went.problem && this.#item && this.#backup) {
      this.#place(this.#item, { code: "nothing", message: went.problem.text, do: went.problem.do });
      return;
    }
    const open = went.folder ? [words.openFolder, () => this.#work(words.openingFolder, "openRestored")] : null;
    const where = went.folder ? [make("div", "box", pathIn("p", "strong copy", went.folder, nameOf(went.folder)))] : [];
    if (!went.problem) {
      const none = went.files === 0;
      this.#page("ended", { title: none ? words.noneTitle : words.doneTitle, text: none ? words.noneText : count(words.doneText, went.files),
        body: none ? where : [...where, paragraph(words.move)], main: open, other: [words.getMore, () => this.#again()], back: [words.done, () => this.#close()] });
      return;
    }
    const body = [];
    if (went.failed.length) {
      const names = went.failed.map((name) => pathIn("li", "copy", name));
      if (went.more) names.push(make("li", "", fill(words.andMore, { count: number(went.more) })));
      body.push(make("section", "", make("h2", "", words.failed), list("card names", ...names)));
    }
    if (where.length) body.push(make("section", "", make("h2", "", words.there), ...where));
    if (went.details) body.push(make("details", "", make("summary", "", texts.details), make("pre", "message copy", went.details)));
    this.#page("ended", { title: nothing ? words.nothingTitle : words.partlyTitle, body, main: open, other: [words.otherTime, () => this.#again(true)], back: [words.close, () => this.#close()] });
    this.#say(went.problem.text, went.problem.do);
  }

  // again is for more files, or for another time of the same folder.
  #again(sameFolder = false) {
    if (!this.#history) this.#loadAnew();
    else if (sameFolder && this.#source) this.#times(this.#source);
    else this.#first();
  }

  // loadAnew forgets how the last restore went, which would be shown again.
  async #loadAnew() {
    if (await this.#work(words.looking, "leaveRestore") !== undefined) this.#load();
  }

  // seen is for when the window is hidden or shown.
  #seen() {
    if (this.#step === "run") {
      clearTimeout(this.#timer);
      if (document.visibilityState === "visible") this.#look();
      return;
    }
    if (document.visibilityState !== "visible" || !this.shown) return;
    // What says "today" is no longer true the day after.
    if (!this.#working && this.#step !== "ended" && this.#day !== new Date().toDateString()) this.#load();
  }

  // confirm shows a question in front of the page, and returns the number of the button that
  // was pressed, or -1 after Escape. The first one is the main one.
  #confirm(title, text, buttons) {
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

  #close() {
    bridge.call("leaveRestore").catch(() => {});
    this.#step = "";
    this.#visit++;
    this.#working = false;
    clearTimeout(this.#timer);
    this.#history = this.#source = this.#backup = this.#item = null;
    element("past").hidden = true;
    element("past-body").replaceChildren();
    this.#leave(this.#got);
  }
}
