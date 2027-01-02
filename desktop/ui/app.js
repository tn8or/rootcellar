// SPDX-License-Identifier: MPL-2.0

import { bridge } from "./bridge.js";
import { FoldersPage } from "./folders.js";
import { HistoryPage } from "./history.js";
import { baseName, isPhotos, shortName, showPath } from "./paths.js";
import { RestorePages } from "./restore.js";
import { Setup } from "./setup.js";
import { SuggestionsPage } from "./suggestions.js";
import { fill, texts } from "./texts.js";

const askEvery = 2000; // while the window can be seen
const patience = 15000; // before no answer is told as that
const oldAfter = 10000; // when an answer is no longer shown as how it is now
const firstPatience = 1500; // before the window is shown without the state

const root = document.documentElement;
const element = (id) => document.getElementById(id);

// A window is not a web page: nothing that is dropped on it opens, and there is no menu
// with Reload. Fields keep their menu, for Paste.
for (const type of ["dragover", "drop"]) {
  addEventListener(type, (event) => event.preventDefault());
}
addEventListener("contextmenu", (event) => {
  const field = event.target.closest?.("input, textarea");
  if (!field && getSelection().isCollapsed) event.preventDefault();
});

// What a person opens comes in sight, and not only its first line at the end of the window. The
// click comes before it opens.
addEventListener("click", (event) => {
  const opened = event.target.closest?.("summary")?.parentElement;
  if (opened && !opened.open) requestAnimationFrame(() => opened.scrollIntoView({ block: "nearest" }));
});

let system = navigator.userAgent.includes("Macintosh") ? "darwin" : navigator.userAgent.includes("Windows") ? "windows" : "other";
const own = (choices) => choices[system] ?? choices.other;

// useSystem takes the system from Go.
function useSystem(about) {
  system = about.system;
  root.dataset.system = system;
}

// The page is written again every two seconds, so nothing is touched that stays the same: a
// person may be reading it, have selected a text, or have the keyboard on a button.
function say(at, text) {
  if (at.textContent !== text) at.textContent = text;
  const hide = text === "";
  if (at.hidden !== hide) at.hidden = hide;
}

// list shows one element for each item. make gives a new one, and update fills it in.
function list(at, items, key, make, update) {
  const old = new Map(Array.from(at.children, (child) => [child.dataset.key, child]));
  const all = items.map((item, i) => {
    let name = key(item);
    if (items.findIndex((other) => key(other) === name) < i) name += `\0${i}`;
    const child = old.get(name) ?? make();
    child.dataset.key = name;
    update(child, item);
    return child;
  });
  if (all.length !== at.children.length || all.some((child, i) => child !== at.children[i])) at.replaceChildren(...all);
}

function make(name, className, ...children) {
  const made = document.createElement(name);
  if (className) made.className = className;
  made.append(...children);
  return made;
}

const part = (of, name) => of.querySelector(`.${name}`);

function makeFolder() {
  const button = make("button", "one");
  button.type = "button";
  button.textContent = texts.backUp;
  const words = make("div", "words", make("h3", "name path"), make("p", "where path quiet copy"), make("p", "photos quiet lines"), make("p", "times"),
    make("p", "problem"), make("p", "unread quiet"));
  const progress = make("div", "progress", make("progress"), make("p", "done quiet"), make("p", "note quiet"));
  return make("li", "folder", words, button, progress);
}

function updateFolder(row, folder) {
  const name = baseName(folder.path, system);
  showPath(part(row, "name"), name);
  part(row, "where").hidden = isPhotos(folder.path);
  showPath(part(row, "where"), folder.path, name);
  say(part(row, "photos"), folder.photos.join("\n"));
  const times = [fill(texts.last, { time: folder.lastBackup })];
  if (folder.noAccess) {
    times.push(texts.noAccess);
  } else if (folder.noPower) {
    times.push(texts.noPower);
    if (folder.cutOff) times.push(texts.cutOff);
  } else if (folder.waitsFor) {
    times.push(fill(texts.waits, { name: baseName(folder.waitsFor, system) }));
    if (folder.cutOff) times.push(texts.cutOff);
  } else if (folder.asked) times.push(texts.waiting);
  else if (folder.next) times.push(fill(texts.next, { time: folder.next }));
  say(part(row, "times"), times.join(" · "));
  // What was changed after it began may not be in it.
  part(row, "times").title = folder.began || "";
  // What is wrong is told once, above or below.
  say(part(row, "problem"), folder.problem && texts.folderProblem);
  say(part(row, "unread"), folder.unread && !folder.problem ? (folder.unread === 1 ? texts.unread.one : fill(texts.unread.more, { count: folder.unread })) : "");

  const button = part(row, "one");
  button.ariaLabel = fill(texts.backUpOne, { name });
  button.onclick = () => act(button, "backUpNow", { folder: folder.path });

  const now = folder.progress;
  const box = part(row, "progress");
  button.hidden = !!now || row.dataset.quiet === "true";
  box.hidden = !now;
  if (!now) return;
  const bar = box.querySelector("progress");
  bar.ariaLabel = fill(texts.progress, { name });
  if (now.percent < 0) bar.removeAttribute("value");
  else {
    bar.max = 100;
    bar.value = now.percent;
  }
  const told = [now.running ? fill(texts.runningFor, { time: now.running }) : texts.running];
  if (now.left) told.push(fill(texts.left, { time: now.left }));
  if (now.speed) told.push(fill(texts.speed, { speed: now.speed }));
  say(part(box, "done"), [now.done, told.join(" · "), now.network && fill(texts.network, { network: now.network })].filter(Boolean).join("\n"));
  say(part(box, "note"), now.note);
}

// shortTitle has only the name of a folder. Its path is shown below.
const shortTitle = ({ title, folder }) => (folder ? title.replace(`"${folder}"`, () => `"${shortName(baseName(folder, system))}"`) : title);

function makeProblem(element) {
  const solve = make("button", "solve");
  solve.type = "button";
  const files = make("button", "show-files", texts.showFiles);
  files.type = "button";
  return make(element, "trouble", make("h3", "title"), make("p", "todo copy"), solve, make("p", "where path quiet copy"), make("p", "since quiet"), files,
    make("details", "", make("summary", "", texts.details), make("pre", "message copy")));
}

// solve does what the button of a problem is for.
function solve(button, fix, code) {
  if (acting) return;
  const pages = { install: () => setup.resume(), update: () => setup.update(), access: () => setup.access(true, code === "waits-for-access") };
  (pages[fix] ?? (() => act(button, fix)))();
}

// updateProblem fills it in. offered is the fix that has its button at the top, and headline is
// the code of what the headline tells already.
function updateProblem(row, problem, offered, headline = "") {
  const button = part(row, "solve");
  say(button, problem.fix && problem.fix !== offered ? texts.fix[problem.fix] : "");
  button.onclick = () => solve(button, problem.fix, problem.code);
  say(part(row, "title"), problem.code === headline ? "" : shortTitle(problem));
  const where = part(row, "where");
  where.hidden = !problem.folder || isPhotos(problem.folder);
  if (problem.folder) showPath(where, problem.folder, baseName(problem.folder, system));
  say(part(row, "since"), problem.since && fill(texts.since, { time: problem.since }));
  say(part(row, "todo"), problem.do);
  say(part(row, "message"), problem.details);
  // There can be very many, so the history has them.
  const isFiles = problem.code === "files";
  part(row, "show-files").hidden = !isFiles;
  part(row, "show-files").onclick = () => { if (!acting) showHistory(problem.folder); };
  row.querySelector("details").hidden = isFiles || !problem.details;
}

const makeLine = () => document.createElement("li");

function showOverview(overview) {
  if (overview.setup === "none" || overview.setup === "unfinished") {
    showBegin(overview);
    return;
  }
  element("begin").hidden = true;
  for (const id of ["tabs", "status"]) element(id).hidden = false;
  // The first thing to do stands under the headline, and the rest below the folders.
  const { problems, headlineCode } = overview;
  const lead = problems.find((p) => p.code === headlineCode) ?? problems.find((p) => p.service) ?? problems[0];
  const others = problems.filter((p) => p !== lead);
  showState(overview.level, overview.headline, "", problems);
  const keyOf = (p) => `${p.code} ${p.folder}`;
  const makeRow = (element) => () => {
    const row = makeProblem(element);
    // Without working settings, the message is all there is to go by.
    row.querySelector("details").open = overview.setup === "broken";
    return row;
  };
  const fixable = problems.find((p) => p.fix);
  list(element("lead"), lead ? [lead] : [], keyOf, makeRow("div"), (row, p) => updateProblem(row, p, fixable?.fix, headlineCode));
  const fix = element("fix");
  say(fix, fixable ? texts.fix[fixable.fix] : "");
  say(element("restore"), texts.getBack);
  fix.onclick = () => solve(fix, fixable.fix, fixable.code);
  if (fixable?.fix === "start") element("answer-start").hidden = true; // one is enough
  // Where nothing runs, it could only fail.
  const stopped = overview.level === "stopped";
  say(element("all"), stopped ? "" : ["", texts.backUp][overview.folders.length] ?? texts.backUpAll);

  element("folders").hidden = overview.folders.length === 0; // as when the settings cannot be used
  list(element("folders").querySelector("ul"), overview.folders, (f) => f.path, makeFolder, (row, folder) => {
    row.dataset.quiet = stopped || overview.folders.length === 1; // the button for all is enough then
    updateFolder(row, folder);
  });
  element("problems").hidden = others.length === 0;
  list(element("problems").querySelector("ul"), others, keyOf, makeRow("li"), (row, p) => updateProblem(row, p, fixable?.fix));
  element("notes").hidden = overview.notes.length === 0;
  list(element("notes").querySelector("ul"), overview.notes, (n) => `${n.code} ${n.text}`, makeLine, (row, n) => say(row, n.text));
  element("left-out").hidden = overview.leftOut.length === 0;
  list(element("left-out").querySelector("ul"), overview.leftOut, (l) => l, makeLine, say);
}

// What a screen reader has heard: the state, and each problem by its code and folder.
let heard = { state: "", problems: [] };

// announce tells a screen reader when the state changes or a problem is new, and not each
// percent.
function announce(state, text, problems = []) {
  const all = problems.map((p) => `${p.code} ${p.folder}`);
  const fresh = problems.filter((p, i) => !heard.problems.includes(all[i]) && shortTitle(p) !== text);
  const changed = state !== heard.state || all.length !== heard.problems.length || all.some((p) => !heard.problems.includes(p));
  const first = heard.state === "";
  heard = { state, problems: all };
  if (!changed) return;
  const what = Object.hasOwn(texts.level, state) ? `${texts.level[state]}. ${text}` : text;
  element("announce").textContent = [what, ...(first ? [] : fresh.map(shortTitle))].join(". ");
}

function showState(level, headline, what, problems) {
  const known = Object.hasOwn(texts.level, level) ? level : "unknown";
  element("state").dataset.level = known;
  const symbol = element("symbol");
  if (symbol.getAttribute("href") !== `#${known}`) symbol.setAttribute("href", `#${known}`);
  say(element("level"), texts.level[known]);
  say(element("headline"), headline);
  element("headline").title = headline;
  say(element("do"), what);
  if (problems) announce(known, headline, problems);
}

// showBegin is for a computer that is not set up yet.
function showBegin(overview) {
  const none = overview.setup === "none";
  for (const id of ["tabs", "status"]) element(id).hidden = true;
  element("begin").hidden = false;
  const title = none ? texts.none : texts.unfinished;
  say(element("begin-title"), title);
  announce(overview.setup, title);
  say(element("begin-restore"), none ? "" : texts.getBack); // without a setup, there is nowhere to look
  say(element("begin-new"), none ? texts.beginNew : texts.goOnNew);
  say(element("begin-text"), none ? texts.noneText : texts.unfinishedText);
  say(element("by-hand").querySelector("summary"), none ? texts.byHand : texts.byHandGoOn);
  say(element("by-hand-text"), fill(texts.byHandText, { terminal: own(texts.terminal) }));
  say(element("by-hand-command"), `${overview.command} setup`);
}

// showNothing leaves nothing that may no longer be true.
function showNothing(headline, what, problems) {
  element("begin").hidden = true;
  for (const id of ["tabs", "status"]) element(id).hidden = false;
  showState("unknown", headline, what, problems);
  element("lead").replaceChildren();
  for (const id of ["folders", "problems", "notes", "left-out", "fix", "all", "restore"]) element(id).hidden = true;
}

function showNoAnswer(error) {
  if (error.code === "no-answer" || error.code === "cancelled") {
    showNothing(texts.noAnswer, fill(texts.noAnswerDo, { place: own(texts.place) }), []);
  } else {
    showNothing(error.message, error.do, []);
  }
}

// What is shown was true at this time; 0 if nothing is.
let shownAt = 0;
let latest = null; // the last answer

// forgetOld is for when the window was hidden or the computer slept. The clock goes on then,
// and timers do not. A new answer comes soon, so a screen reader is not told.
function forgetOld() {
  if (away() || shownAt === 0 || Math.abs(Date.now() - shownAt) <= oldAfter) return;
  shownAt = 0;
  showNothing(texts.looking, "");
}

function answer(text, what = "", start = false, good = false) {
  const box = element("answer");
  element("answer-text").textContent = text;
  element("answer-do").textContent = what;
  element("answer-start").hidden = !start;
  box.dataset.good = good;
  box.hidden = text === "";
}

const past = new RestorePages({ announce: (text) => { element("announce").textContent = text; } });

// backToState is for when another page was left.
function backToState() {
  heard = { state: "", problems: [] };
  shownAt = 0;
  showNothing(texts.looking, "");
  element("main").focus();
  refresh();
}

// leftWith is backToState with something to tell there, or nothing.
function leftWith(told) {
  clearTimeout(act.timer);
  answer(told?.text ?? "", told?.do, told?.start, told?.good);
  backToState();
}

// The pages for the first start stand in place of the state.
const setup = new Setup({
  getBack: (leave) => past.open(leave),
  system: () => system,
  announce: (text) => { element("announce").textContent = text; },
  leave: leftWith,
});

const folders = new FoldersPage({
  deleteOld: () => past.openDelete(() => folders.open()),
  system: () => system,
  announce: (text) => { element("announce").textContent = text; },
  leave: leftWith,
});

const suggestions = new SuggestionsPage({
  announce: (text) => { element("announce").textContent = text; },
  leave: leftWith,
});

// suggest comes up with new exclude rules, if the person has begun nothing else. An update goes
// first, and so does what keeps the backups from running.
function suggest(overview) {
  if (overview.setup !== "done" || !["running", "starting"].includes(overview.service) || overview.problems.some((p) => p.fix && p.fix !== "access")) return;
  suggestions.look(() => !acting && !away() && !element("licences").open);
}

const history = new HistoryPage({ system: () => system });

// selectTab marks the one that is shown. The arrows go between them, and Tab past them.
function selectTab(name) {
  for (const tab of ["status", "history"]) {
    element(`${tab}-tab`).ariaSelected = String(tab === name);
    element(`${tab}-tab`).tabIndex = tab === name ? 0 : -1;
  }
}

// showHistory shows the history in place of the state. With a folder, it opens the newest
// backup that could not read all files in that one.
function showHistory(folder = "") {
  selectTab("history");
  element("status").hidden = true;
  element("main").scrollTop = 0;
  history.open(folder);
}

function showStatus() {
  history.close();
  selectTab("status");
  element("main").scrollTop = 0;
  if (latest && shownAt !== 0 && Math.abs(Date.now() - shownAt) <= oldAfter) showOverview(latest);
  else showNothing(texts.looking, "");
  refresh();
}

// away tells if another page stands in place of the state.
const away = () => suggestions.shown || history.shown || setup.shown || folders.shown || past.shown;

let acting = false;

// act asks Go to do something, one thing at a time.
async function act(button, name, args = {}) {
  if (acting) return;
  acting = true;
  answer("");
  clearTimeout(act.timer);
  // Not disabled, as that takes the keyboard away from it.
  button.ariaDisabled = "true";
  const label = button.textContent;
  if (name !== "backUpNow") button.textContent = texts.fixing;
  try {
    await bridge.call(name, args);
    if (name === "backUpNow") {
      answer(texts.asked, texts.askedDo, false, true);
      act.timer = setTimeout(() => answer(""), 30000);
    }
  } catch (error) {
    if (error.code === "no-answer") answer(texts.noAnswer, fill(texts.noAnswerDo, { place: own(texts.place) }));
    else answer(error.message, error.do, error.code === "not-running" || error.code === "not-started");
  }
  button.ariaDisabled = "false";
  if (button.textContent === texts.fixing) button.textContent = label;
  acting = false;
  refresh();
}

let asking = null;
let timer = 0;

// refresh asks how the backups are, and again after a while for as long as the window can be
// seen. The tray icon asks by itself.
function refresh() {
  clearTimeout(timer);
  asking ??= ask().finally(() => {
    asking = null;
    if (document.visibilityState === "visible") timer = setTimeout(refresh, askEvery);
  });
  return asking;
}

async function ask() {
  const began = Date.now();
  const stop = new AbortController();
  const limit = setTimeout(() => stop.abort(), patience);
  try {
    const overview = await bridge.call("overview", {}, { signal: stop.signal });
    const old = Math.abs(Date.now() - began) > oldAfter; // it was asked for before the computer slept
    // What is being started has a button that says so.
    if (!old && !acting && !away()) {
      showOverview(overview);
      suggest(overview);
    }
    if (old) return;
    shownAt = began;
    latest = overview;
    if (!history.shown) return;
    if (overview.setup === "none" || overview.setup === "unfinished") showStatus();
    else history.look(overview);
  } catch (error) {
    shownAt = 0;
    if (!away()) showNoAnswer(error);
  } finally {
    clearTimeout(limit);
  }
}

// showLicences shows what is in Rootcellar that others made.
async function showLicences() {
  let text;
  try {
    text = await bridge.call("licences");
  } catch {
    text = fill(texts.noAnswerDo, { place: own(texts.place) });
  }
  element("licences-text").textContent = text;
  if (!element("licences").open) element("licences").showModal();
  element("licences-text").focus();
}

// inlineIsRefused tells if the Content-Security-Policy works in this web view.
function inlineIsRefused() {
  const script = document.createElement("script");
  script.textContent = "document.documentElement.dataset.inline = 'ran'";
  document.head.append(script);
  script.remove();
  return root.dataset.inline === undefined;
}

async function start() {
  document.title = texts.name;
  for (const [id, text] of Object.entries({ "folders-title": texts.folders, "problems-title": texts.otherProblems, "notes-title": texts.notes, "answer-start": texts.fix.start, change: texts.change })) {
    element(id).textContent = text;
  }
  element("main").ariaLabel = texts.main;
  element("tabs").ariaLabel = texts.tabs;
  element("status-tab").textContent = texts.statusTab;
  element("history-tab").textContent = texts.historyTab;
  const show = { status: showStatus, history: () => showHistory() };
  for (const [name, other] of [["status", "history"], ["history", "status"]]) {
    const choose = (to) => { if (!acting && element(`${to}-tab`).ariaSelected !== "true") show[to](); };
    element(`${name}-tab`).onclick = () => choose(name);
    element(`${name}-tab`).onkeydown = (event) => {
      if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
      event.preventDefault();
      choose(other);
      element(`${other}-tab`).focus();
    };
  }
  element("main").focus(); // so that the keys scroll it at once
  element("left-out").querySelector("summary").textContent = texts.leftOut;
  element("all").onclick = () => act(element("all"), "backUpNow", { folder: "" });
  element("change").onclick = () => { if (!acting) folders.open(); };
  for (const id of ["restore", "begin-restore"]) element(id).onclick = () => { if (!acting) past.open(backToState); };
  element("use-file").textContent = texts.useFile;
  element("use-file").onclick = () => setup.file();
  element("begin-new").onclick = () => setup.begin();
  element("answer-start").onclick = () => act(element("answer-start"), "start");
  addEventListener("visibilitychange", () => {
    if (document.visibilityState !== "visible") {
      clearTimeout(timer);
      return;
    }
    forgetOld();
    refresh();
  });
  setInterval(() => { if (document.visibilityState === "visible") forgetOld(); }, 1000);

  let about = null;
  try {
    about = await bridge.call("about");
    useSystem(about);
  } catch {
    // The state says that there is no answer.
  }
  element("version").textContent = about?.version ? fill(texts.version, about) : texts.versionUnknown;
  element("licences-open").textContent = element("licences-title").textContent = texts.licences;
  element("licences-close").textContent = texts.close;
  element("licences-open").onclick = showLicences;
  element("website").textContent = texts.website;
  // Go opens it in the person's browser. If that fails, the address can still be read here.
  element("website").onclick = () => bridge.call("website").catch(() => {});
  element("licences-close").onclick = () => element("licences").close();
  if (about?.setup) setup.finish();
  await Promise.race([refresh(), new Promise((done) => setTimeout(done, firstPatience))]);
  // The window is shown after this.
  if (about) bridge.call("ready", { version: about.version, guarded: inlineIsRefused() }).catch(() => {});
}

start();
