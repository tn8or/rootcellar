// SPDX-License-Identifier: MPL-2.0

// The page with how each backup went. It stands beside the state, as the other tab.
import { bridge } from "./bridge.js";
import { clock, dayOf, sameDay, within } from "./dates.js";
import { baseName, isPhotos, showPath } from "./paths.js";
import { fill, texts } from "./texts.js";

const words = texts.history;
const atATime = 200;

const element = (id) => document.getElementById(id);
const number = (n) => new Intl.NumberFormat("en").format(n);
const count = (text, n) => fill(n === 1 ? text.one : text.more, { count: number(n) });

function make(name, className, ...children) {
  const made = document.createElement(name);
  if (className) made.className = className;
  made.append(...children);
  return made;
}

const paragraph = (text, className = "") => make("p", className, text);

// lasted says how long something took, as the state does.
function lasted(ms) {
  const minutes = Math.round(ms / 60000);
  if (ms < 60000) return words.short;
  if (minutes < 60) return count(words.minutes, minutes);
  if (minutes >= 600 || minutes % 60 === 0) return count(words.hours, Math.round(minutes / 60));
  return fill(words.and, { hours: count(words.hours, Math.floor(minutes / 60)), minutes: count(words.minutes, minutes % 60) });
}

const keyOf = (run) => `${run.id} ${run.folder}`;

export class HistoryPage {
  #system;
  #shown = false;
  #visit = 0; // so that an answer for an earlier visit is not used
  #asking = false;
  #seen = ""; // what the state told when the history was last asked for
  #drawn = ""; // what the page is made of
  #runs = [];
  #rows = new Map(); // by key: what it is made of, and the element
  #folder = ""; // the one to show; "" for all
  #most = atATime;
  #wanted = ""; // the folder whose files are to be opened

  constructor({ system }) {
    this.#system = system;
    element("history-title").textContent = words.title;
    element("history-which").querySelector("span").textContent = words.which;
    element("history-which").querySelector("select").onchange = (event) => {
      this.#folder = event.target.value;
      this.#most = atATime;
      this.#draw();
    };
    element("history-older").textContent = words.older;
    element("history-older").onclick = () => {
      const before = this.#most;
      this.#most += atATime;
      this.#draw();
      const next = element("history-days").querySelectorAll(".run")[before];
      next?.setAttribute("tabindex", "-1");
      next?.focus();
    };
  }

  get shown() { return this.#shown; }

  // open shows the page. With a folder, the newest backup of it that could not read all files
  // is opened.
  open(folder = "") {
    this.#shown = true;
    this.#visit++;
    this.#asking = false;
    this.#seen = this.#drawn = this.#folder = "";
    this.#most = atATime;
    this.#wanted = folder;
    this.#runs = [];
    this.#rows.clear();
    element("history").hidden = false;
    for (const id of ["history-which", "history-older", "history-keep"]) element(id).hidden = true;
    element("history-days").replaceChildren();
    this.#say(words.looking);
    this.#ask();
  }

  close() {
    this.#shown = false;
    this.#visit++;
    element("history").hidden = true;
  }

  // look asks again if the state tells that a backup may have begun or ended. It has the age of
  // the last ones too, so this is once in a minute at least, which is also how what failed gets here.
  look(overview) {
    const seen = JSON.stringify(overview.folders.map((f) => [f.path, f.lastBackup, f.problem, f.unread, f.progress !== null]));
    if (seen === this.#seen || this.#asking) return;
    const first = this.#seen === "";
    this.#seen = seen;
    if (!first) this.#ask();
  }

  #say(text) {
    element("history-text").textContent = text;
    element("history-text").hidden = text === "";
  }

  async #ask() {
    const visit = this.#visit;
    this.#asking = true;
    try {
      const { keep, runs } = await bridge.call("history");
      if (visit !== this.#visit) return;
      this.#runs = runs;
      this.#say(runs.length === 0 ? words.none : "");
      element("history-keep").hidden = runs.length === 0;
      element("history-keep").textContent = keep === 0 ? words.off : `${count(words.keep, keep)} ${words.keepHow}`;
      this.#choices();
      this.#draw();
      this.#openWanted();
    } catch (error) {
      if (visit !== this.#visit) return;
      this.#runs = [];
      this.#draw();
      for (const id of ["history-which", "history-keep"]) element(id).hidden = true;
      this.#say([error.message, error.do].filter(Boolean).join(" "));
    } finally {
      if (visit === this.#visit) this.#asking = false;
    }
  }

  #choices() {
    const all = [...new Set(this.#runs.map((run) => run.folder))].sort();
    if (!all.includes(this.#folder)) this.#folder = "";
    element("history-which").hidden = all.length < 2;
    const select = element("history-which").querySelector("select");
    const names = all.map((folder) => baseName(folder, this.#system()));
    const options = [["", words.all], ...all.map((folder, i) => [folder, names.indexOf(names[i]) === names.lastIndexOf(names[i]) ? names[i] : folder])];
    if (JSON.stringify(options) !== select.dataset.options) {
      select.dataset.options = JSON.stringify(options);
      select.replaceChildren(...options.map(([value, text]) => {
        const option = make("option", "", text);
        option.value = value;
        return option;
      }));
    }
    select.value = this.#folder;
  }

  // draw writes the list if it has changed. A row that stays the same is kept, so that it stays
  // open and the keyboard stays on it.
  #draw() {
    const chosen = this.#runs.filter((run) => !this.#folder || run.folder === this.#folder);
    const shown = chosen.slice(0, this.#most);
    element("history-older").hidden = shown.length === chosen.length;
    const drawn = JSON.stringify([new Date().toDateString(), shown]); // as it says "today"
    if (drawn === this.#drawn) return;
    this.#drawn = drawn;
    const focused = document.activeElement;
    const rows = new Map();
    const days = [];
    for (const run of shown) {
      if (days.length === 0 || !sameDay(days.at(-1).at, run.ended)) days.push({ at: run.ended, rows: [] });
      const made = JSON.stringify([new Date().toDateString(), run]);
      const old = this.#rows.get(keyOf(run));
      const row = old?.made === made ? old.row : this.#row(run, old?.row.querySelector("details")?.open);
      rows.set(keyOf(run), { made, row });
      days.at(-1).rows.push(row);
    }
    this.#rows = rows;
    element("history-days").replaceChildren(...days.map((day) => {
      const list = make("ul", "card", ...day.rows);
      list.setAttribute("role", "list");
      return make("li", "", make("h2", "", dayOf(day.at)), list);
    }));
    if (focused !== document.activeElement && focused.isConnected) focused.focus({ preventScroll: true });
  }

  #row(run, isOpen = false) {
    const name = make("h3", "path");
    showPath(name, baseName(run.folder, this.#system()));
    if (!isPhotos(run.folder)) name.title = run.folder;
    const facts = make("div", "facts");
    if (run.code) facts.append(paragraph(run.title, "wrong"));
    if (run.tries > 1) {
      facts.append(paragraph(fill(words.tries, { count: number(run.tries), began: within(run.began), ended: sameDay(run.began, run.ended) ? clock(run.ended) : within(run.ended) }), "quiet"));
    }
    const told = [];
    // A failure has mostly nothing to tell here, but some come after a part was backed up.
    if (run.new >= 0 && (!run.code || run.new + run.changed > 0)) {
      told.push(fill(words.files, { new: number(run.new), changed: number(run.changed) }), fill(words.added, { size: run.added }));
    }
    if (run.tries === 1) told.push(fill(words.took, { time: lasted(run.ended - run.began) }));
    if (told.length > 0) facts.append(paragraph(told.join(" · ").replace(/^./, (c) => c.toUpperCase()), "quiet"));
    if (run.more) facts.append(paragraph(words.early, "quiet"));
    if (run.unread > 0) facts.append(paragraph(count(texts.unread, run.unread), "wrong"));
    const row = make("li", "run", make("div", "line", make("span", "when", clock(run.ended)), name), facts);
    if (run.details) row.append(this.#details(run, isOpen));
    return row;
  }

  #details(run, isOpen) {
    const inside = make("div", "inside");
    const summary = make("summary", "", texts.details);
    summary.ariaLabel = `${texts.details}: ${baseName(run.folder, this.#system())}, ${within(run.ended)}`;
    const made = make("details", "", summary, inside);
    let asked = false;
    made.ontoggle = async () => {
      if (!made.open || asked) return;
      asked = true;
      inside.replaceChildren(paragraph(words.opening, "quiet"));
      try {
        inside.replaceChildren(...this.#inside(await bridge.call("historyOf", { id: run.id, folder: run.folder })));
      } catch (error) {
        asked = false; // to open it again tries again
        inside.replaceChildren(paragraph([error.message, error.do].filter(Boolean).join(" ")));
      }
    };
    made.open = isOpen;
    return made;
  }

  #inside({ error, noSnapshot, unread, notListed }) {
    const text = (content) => {
      const made = make("pre", "message copy", content);
      made.tabIndex = 0; // so that the keys scroll it
      return made;
    };
    const all = [];
    if (error) all.push(text(error));
    if (noSnapshot) all.push(paragraph(words.noSnapshot), text(noSnapshot));
    for (const { why, files } of unread) {
      const title = fill(words.group, { why: why || words.unknownWhy, count: number(files.length) });
      const list = text(files.join("\n"));
      list.ariaLabel = title;
      list.setAttribute("role", "group");
      all.push(make("div", "", paragraph(title, "strong copy"), list));
    }
    if (notListed > 0) all.push(paragraph(count(words.notListed, notListed), "quiet"));
    return all;
  }

  #openWanted() {
    const run = this.#wanted && this.#runs.find((r) => r.folder === this.#wanted && r.unread > 0);
    this.#wanted = "";
    if (!run) return;
    while (!this.#rows.has(keyOf(run))) {
      this.#most += atATime;
      this.#draw();
    }
    const { row } = this.#rows.get(keyOf(run));
    row.querySelector("details").open = true;
    row.scrollIntoView({ block: "start" });
    row.querySelector("summary").focus({ preventScroll: true });
  }
}
