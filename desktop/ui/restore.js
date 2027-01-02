// SPDX-License-Identifier: MPL-2.0

// The pages for getting files back: which folder, which backup, what of it, where to, how it
// goes, and how it went. The page never names a place: only Go chooses that. The pages for
// deleting old backups are here too, as they look the same.
import { bridge } from "./bridge.js";
import { at, clock, dayOf, sameDay, within } from "./dates.js";
import { baseName, isPhotos, shortName, showPath } from "./paths.js";
import { fill, texts } from "./texts.js";

const words = texts.restore;
const deleting = texts.deleting;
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

// details has what the system or restic said, for a person who helps.
const details = (text) => (text ? [make("details", "", make("summary", "", texts.details), make("pre", "message copy", text))] : []);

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

// What says "today" is written again the day after. The rest of the page stays.
const dated = new WeakMap();
function date(at, write) {
  write(at);
  dated.set(at, write);
  return at;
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
  #finding = 0; // the timer after something was typed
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
  #page(step, { title, text = "", body = [], main, other, back, danger = false }) {
    this.#step = step;
    this.#visit++;
    this.#working = false;
    this.#day = new Date().toDateString();
    clearTimeout(this.#timer);
    clearTimeout(this.#finding);
    for (const id of ["begin", "tabs", "status", "setup", "edit"]) element(id).hidden = true;
    const page = element("past");
    page.hidden = false;
    page.dataset.step = step;
    if (element("past-title").textContent !== title) element("past-title").textContent = title;
    element("past-title").title = title;
    dated.delete(element("past-text"));
    element("past-text").textContent = text;
    element("past-text").hidden = text === "";
    element("past-body").replaceChildren(...body);
    this.#say("");
    element("past-work").hidden = true;
    element("past-main").classList.toggle("danger", danger);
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

  // whose tells which computer made the backups, and nothing if it is this one.
  #whose(source) {
    if (!source.other) return source.computer ? fill(words.computer, { computer: source.computer }) : "";
    return source.computer ? fill(words.otherNamed, { computer: source.computer }) : words.other;
  }

  #folders() {
    const rows = this.#history.folders.map((source) => {
      const name = nameOf(source.folder);
      const head = make("span", "line", pathIn("span", "strong", name));
      if (this.#whose(source)) head.append(make("span", "tag", this.#whose(source)));
      const choose = make("button", "row", head);
      if (name !== source.folder && !isPhotos(source.folder)) choose.append(pathIn("span", "quiet where", source.folder, name));
      choose.append(date(make("span"), (at) => { at.textContent = fill(words.newest, { time: within(source.backups[0].began) }); }));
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
    const body = [isPhotos(source.folder) ? paragraph(texts.photos, "strong") : pathIn("p", "strong copy", source.folder, nameOf(source.folder))];
    const made = source.other ? [words.madeBy, words.madeByNamed] : ["", words.madeByComputer];
    if (this.#whose(source)) body.push(paragraph(source.computer ? fill(made[1], { computer: source.computer }) : made[0], "quiet"));
    if (this.#history.partly) body.push(paragraph(words.partly, "note"));
    body.push(all, older);
    const back = this.#history.folders.length === 1 ? () => this.#close() : () => this.#folders();
    this.#page("times", { title: words.timesTitle, text: words.timesText, body, back: [words.back, back] });
  }

  #dayRow(day) {
    const times = day.map((backup) => {
      const twice = day.some((other) => other !== backup && clock(other.began) === clock(backup.began));
      const time = clock(backup.began, twice);
      const choose = button("", "", () => { if (!this.#working) this.#choose(backup); });
      return date(choose, () => {
        let ended = "";
        if (backup.ended - backup.began >= longBackup) {
          ended = sameDay(backup.began, backup.ended) ? fill(words.endedAt, { time: clock(backup.ended) }) : fill(words.endedOn, { time: within(backup.ended) });
        }
        choose.textContent = time + ended;
        choose.ariaLabel = fill(words.at, { day: dayOf(backup.began), time }) + ended;
      });
    });
    return make("li", "", date(make("h2"), (at) => { at.textContent = dayOf(day[0].began); }), make("div", "controls", ...times));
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
    const text = () => {
      if (isPhotos(this.#source.folder)) return fill(words.browsePhotos, { began: within(began) });
      if (!ended) return fill(words.browseUnknown, { began: within(began) });
      const done = sameDay(began, ended) ? fill(words.doneAt, { time: clock(ended) }) : fill(words.doneOn, { time: within(ended) });
      return fill(words.browseText, { began: within(began), done });
    };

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
    this.#page("browse", { title: here.name, text: text(), body, main: [words.all, () => this.#place(here)], back: [words.back, back] });
    date(element("past-text"), (at) => { at.textContent = text(); });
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
    // An answer for what was typed before is not used. The field stays as it is meanwhile. Go
    // does one thing at a time, so this waits for what the person has pressed, and is done
    // again if that came in between.
    let asked = 0;
    const look = (mine) => {
      clearTimeout(this.#finding);
      this.#finding = setTimeout(async () => {
        if (this.#working) {
          look(mine);
          return;
        }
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
          if (visit !== this.#visit || mine !== asked) return;
          if (error.code === "cancelled") look(mine);
          else this.#fault(error);
        }
      }, typingPause);
    };
    field.oninput = () => look(++asked);
    return [label, make("div", "field", field), ...all];
  }

  #row(trail, entry) {
    const isFolder = entry.kind === "folder";
    const name = pathIn("span", "name", entry.name);
    const facts = date(make("p", "quiet"), (at) => {
      at.textContent = [words.kinds[entry.kind] ?? entry.size, entry.changed ? fill(words.changed, { time: within(entry.changed, false) }) : ""].filter(Boolean).join(" · ");
    });
    const get = button(words.get, fill(words.getOne, { name: entry.name }), () => this.#place(entry), "get");
    const row = make("li", "", symbol(entry.kind), make("div", "words", name, facts));
    if (isFolder) {
      const open = () => this.#browse([...trail, entry]);
      row.append(button(words.openIt, fill(words.open, { name: entry.name }), open));
      // The line opens it too, as people expect. The button is there for the keyboard.
      row.className = "opens";
      row.onclick = (event) => { if (!event.target.closest("button") && getSelection().isCollapsed) open(); };
    }
    row.append(get);
    return row;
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
    const what = make("div", "", pathIn("p", "strong copy", item.name), date(make("p", "quiet"), (at) => { at.textContent = fill(words.from, { time: within(this.#backup.began) }); }));
    this.#page("place", { title: words.placeTitle, body: [what, where, paragraph(words.safe), ...details(problem?.details)] });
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
      this.#place(this.#item, { code: "nothing", message: went.problem.text, do: went.problem.do, details: went.details });
      return;
    }
    const open = went.folder ? [words.openFolder, () => this.#work(words.openingFolder, "openRestored")] : null;
    const where = went.folder ? [make("div", "box", pathIn("p", "strong copy", went.folder, nameOf(went.folder)))] : [];
    if (!went.problem) {
      const none = went.files === 0;
      this.#page("ended", { title: none ? words.noneTitle : words.doneTitle, text: none ? words.noneText : count(words.doneText, went.files),
        body: [...where, ...(went.oldName ? [paragraph(words.oldName, "note")] : []), paragraph(none ? words.notIn : words.move)], main: open, other: [words.getMore, () => this.#again()], back: [words.done, () => this.#close()] });
      return;
    }
    const body = [];
    if (went.failed.length) {
      const names = went.failed.map(({ name, folder }) => make("li", "", pathIn("p", "copy", name), ...(folder ? [paragraph(words.allInIt, "problem")] : [])));
      if (went.more) names.push(make("li", "", fill(words.andMore, { count: number(went.more) })));
      body.push(make("section", "", make("h2", "", words.failed), list("card names", ...names)));
    }
    if (where.length) body.push(make("section", "", make("h2", "", words.there), ...where));
    body.push(...details(went.details));
    // Only another backup can help where this one is damaged.
    const same = went.problem.code !== "damaged" && this.#item && this.#backup;
    const other = same ? [words.again, () => this.#place(this.#item)] : [words.otherTime, () => this.#again(true)];
    this.#page("ended", { title: nothing ? words.nothingTitle : words.partlyTitle, body, main: open, other, back: [words.close, () => this.#close()] });
    this.#say(went.problem.text, went.problem.do);
  }

  // again is for more files, or for another time of the same folder. How the last restore went
  // is forgotten, or it would be shown again.
  async #again(sameFolder = false) {
    if (await this.#work(words.looking, "forgetOutcome") === undefined) return;
    if (!this.#history) this.#load();
    else if (sameFolder && this.#source) this.#times(this.#source);
    else this.#first();
  }

  // openDelete shows the folders with backups, to delete those of one. leave is called when the
  // person has left the pages.
  openDelete(leave) {
    this.#leave = leave;
    this.#history = this.#source = this.#backup = this.#item = null;
    this.#old();
  }

  async #old() {
    const back = [words.back, () => this.#close()];
    this.#page("old", { title: deleting.title, back });
    const old = await this.#work(words.looking, "oldBackups", {}, { cancel: true, failed: (error) => {
      if (error.code === "cancelled") this.#close();
      else this.#buttons([words.again, () => this.#old()], null, back);
      return error.code === "cancelled";
    } });
    if (!old) return;
    const rows = old.folders.map((folder) => {
      const name = nameOf(folder.folder);
      const head = make("span", "line", pathIn("span", "strong", name));
      if (this.#whose(folder)) head.append(make("span", "tag", this.#whose(folder)));
      const facts = [head];
      if (name !== folder.folder && !isPhotos(folder.folder)) facts.push(pathIn("span", "quiet where", folder.folder, name));
      facts.push(this.#span(folder));
      if (folder.inUse || old.partly) {
        if (folder.inUse) facts.push(make("span", "quiet", deleting.inUse));
        return make("li", "", make("div", "row", ...facts));
      }
      const choose = make("button", "row", ...facts);
      choose.type = "button";
      choose.onclick = () => { if (!this.#working) this.#confirmDelete(folder); };
      return make("li", "", choose);
    });
    const body = old.partly ? [paragraph(deleting.partly, "note")] : [];
    body.push(rows.length ? list("card rows", ...rows) : paragraph(deleting.none));
    if (old.folders.some((folder) => folder.other)) body.push(paragraph(words.otherText, "quiet"));
    this.#page("old", { title: deleting.title, text: rows.length && !old.partly ? deleting.text : "", body, back });
  }

  // span tells how many backups there are, and from when.
  #span(folder) {
    return date(make("span"), (at) => {
      at.textContent = fill(count(deleting.backups, folder.count), { oldest: within(folder.oldest, false), newest: within(folder.newest, false) });
    });
  }

  // confirmDelete asks for the recovery code, which Go checks before it deletes anything.
  #confirmDelete(folder) {
    const field = make("input");
    Object.assign(field, { id: "past-code", type: "password", autocomplete: "off", spellcheck: false });
    field.setAttribute("autocapitalize", "none");
    field.setAttribute("aria-describedby", "past-code-hint");
    const label = make("label", "strong", deleting.code);
    label.htmlFor = field.id;
    const show = button(texts.setup.show, texts.setup.show, () => {
      const hidden = field.type === "password";
      field.type = hidden ? "text" : "password";
      show.textContent = hidden ? texts.setup.hide : texts.setup.show;
    });
    show.setAttribute("aria-controls", field.id);
    const hint = paragraph(deleting.codeHint, "quiet");
    hint.id = "past-code-hint";
    const remove = async () => {
      const deleted = await this.#work(deleting.checking, "deleteBackups", { id: folder.id, code: field.value }, { failed: (error) => {
        if (error.code === "wrong-code") field.focus();
        if (["wrong-code", "locked"].includes(error.code)) return false; // and can be tried again
        field.value = "";
        if (error.code !== "no-answer") return false;
        this.#say(texts.noAnswer, deleting.unsure);
        return true;
      } });
      if (!deleted) return;
      field.value = "";
      this.#page("deleted", { title: deleting.doneTitle, text: count(deleting.done, deleted.count), body: [paragraph(deleted.paused ? deleting.paused : deleting.space)],
        other: [deleting.more, () => this.#old()], back: [words.done, () => this.#close()] });
    };
    const what = make("div", "box", isPhotos(folder.folder) ? paragraph(texts.photos, "strong") : pathIn("p", "strong copy", folder.folder, nameOf(folder.folder)), make("p", "", this.#span(folder)));
    const body = [what, ...(folder.other ? [paragraph(deleting.other, "note")] : []), paragraph(deleting.kept), label, make("div", "field", field, show), hint];
    this.#page("delete", { title: deleting.confirmTitle, text: deleting.confirmText, body, danger: true,
      main: [count(deleting.delete, folder.count), remove], back: [words.back, () => this.#old()] });
  }

  // seen is for when the window is hidden or shown.
  #seen() {
    if (this.#step === "run") {
      clearTimeout(this.#timer);
      if (document.visibilityState === "visible") this.#look();
      return;
    }
    if (document.visibilityState !== "visible" || !this.shown || this.#day === new Date().toDateString()) return;
    this.#day = new Date().toDateString();
    for (const at of element("past").querySelectorAll("*")) dated.get(at)?.(at);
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
    clearTimeout(this.#finding);
    this.#history = this.#source = this.#backup = this.#item = null;
    element("past").hidden = true;
    element("past-body").replaceChildren();
    this.#leave(this.#got);
  }
}
