// SPDX-License-Identifier: MPL-2.0

// The page that comes up when this version suggests exclude rules that the person has not been
// asked about. Nothing is excluded without an answer.
import { bridge } from "./bridge.js";
import { afterSaving, savedAs } from "./folders.js";
import { fill, texts } from "./texts.js";

const words = texts.offer;
const element = (id) => document.getElementById(id);

function make(name, className, ...children) {
  const made = document.createElement(name);
  if (className) made.className = className;
  made.append(...children);
  return made;
}

function box(checked, label) {
  const made = make("input");
  Object.assign(made, { type: "checkbox", checked });
  if (label) made.ariaLabel = label;
  return made;
}

// SuggestionsPage is shown in place of the state. leave is called when the person has left it,
// with what to tell them there.
export class SuggestionsPage {
  #leave;
  #announce;
  #shown = false;
  #asked = false; // once for each time that the app is opened
  #working = false;
  #rules = new Map(); // the box of each rule on the page

  constructor({ leave, announce }) {
    this.#leave = leave;
    this.#announce = announce;
    element("offer-title").textContent = words.title;
    element("offer-text").textContent = words.text;
    element("offer-back").textContent = words.later;
    element("offer-back").onclick = () => { if (!this.#working) this.#close(); };
    element("offer-save").onclick = () => this.#save();
  }

  get shown() { return this.#shown; }

  // look asks Go if there is something to suggest, and shows it if the person is still where
  // they were. That is what free tells.
  async look(free) {
    if (this.#asked) return;
    this.#asked = true;
    let groups;
    try {
      groups = await bridge.call("suggestions");
    } catch {
      return; // the state tells what is wrong
    }
    if (groups.length === 0) return;
    if (free()) this.#show(groups);
    else this.#asked = false;
  }

  #show(groups) {
    this.#shown = true;
    this.#rules.clear();
    this.#say("");
    for (const id of ["tabs", "status"]) element(id).hidden = true;
    element("offer").hidden = false;
    const list = make("ul", "card", ...groups.map((group) => this.#group(group)));
    list.setAttribute("role", "list");
    element("offer-body").replaceChildren(list, make("p", "quiet", words.after));
    this.#update();
    element("main").scrollTop = 0;
    element("offer-title").focus({ preventScroll: true });
  }

  // group has one box for all of its rules, and one for each. What can be data of the person is
  // not marked before they do it.
  #group({ about, data, rules }) {
    const all = box(!data);
    const each = rules.map((rule) => {
      const one = box(!data);
      this.#rules.set(rule, one);
      return one;
    });
    all.onchange = () => {
      for (const one of each) one.checked = all.checked;
      this.#update();
    };
    for (const one of each) {
      one.onchange = () => {
        const marked = each.filter((e) => e.checked).length;
        all.checked = marked === each.length;
        all.indeterminate = marked > 0 && marked < each.length;
        this.#update();
      };
    }
    const items = make("ul", "rules", ...rules.map((rule, i) => make("li", "", make("label", "", each[i], make("code", "", rule)))));
    items.setAttribute("role", "list");
    const summary = make("summary", "", fill(words.rules, { count: rules.length }));
    summary.ariaLabel = `${summary.textContent}. ${about}`;
    return make("li", "suggestion", make("label", "", all, make("span", "", about)), ...(data ? [make("p", "problem", words.data)] : []), make("details", "", summary, items));
  }

  #marked() { return Array.from(this.#rules).filter(([, one]) => one.checked).map(([rule]) => rule); }

  #update() { element("offer-save").textContent = this.#marked().length > 0 ? words.exclude : words.nothing; }

  async #save() {
    if (this.#working) return;
    const add = this.#marked();
    this.#say("");
    this.#busy(true);
    let told = null;
    let failed = null;
    try {
      const { state } = await bridge.call("saveSuggestions", { add, shown: Array.from(this.#rules.keys()) });
      if (state) told = savedAs(state);
    } catch (error) {
      if (afterSaving.includes(error.code)) told = { text: error.message, do: error.do, start: error.code === "not-started" };
      else failed = error;
    }
    this.#busy(false);
    if (!failed) this.#close(told);
    else if (failed.code === "no-answer") this.#say(texts.noAnswer, texts.noAnswerShort);
    else this.#say(failed.message, failed.do);
  }

  #busy(working) {
    this.#working = working;
    element("offer-body").inert = working;
    element("offer-work").textContent = words.saving;
    element("offer-work").hidden = !working;
    for (const id of ["offer-save", "offer-back"]) element(id).ariaDisabled = String(working);
    if (working) this.#announce(words.saving);
  }

  #say(text, what = "") {
    element("offer-answer-text").textContent = text;
    element("offer-answer-do").textContent = what;
    element("offer-answer").hidden = text === "";
  }

  #close(told) {
    this.#shown = false;
    element("offer").hidden = true;
    element("offer-body").replaceChildren();
    this.#leave(told);
  }
}
