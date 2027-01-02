// SPDX-License-Identifier: MPL-2.0

// What the pages with fields to fill in are made of.

export function make(name, className, ...children) {
  const made = document.createElement(name);
  if (className) made.className = className;
  made.append(...children);
  return made;
}

export const paragraph = (text, className = "") => make("p", className, text);

export function button(text, onclick, label = text) {
  const made = make("button", "", text);
  made.type = "button";
  if (label !== text) made.ariaLabel = label;
  made.onclick = onclick;
  return made;
}

let fields = 0;

// field is a labelled input. Its value is in input.
export function field(label, { value = "", hint = "", type = "text", mono = false } = {}) {
  const input = make("input", mono ? "" : "plain");
  input.id = `new-${++fields}`;
  Object.assign(input, { type, value, autocomplete: "off", spellcheck: false });
  input.setAttribute("autocapitalize", "none");
  input.setAttribute("autocorrect", "off");
  const name = make("label", "strong", label);
  name.htmlFor = input.id;
  const line = make("div", "field", input);
  const all = make("div", "entry", name, line);
  if (hint) {
    const text = paragraph(hint, "quiet");
    text.id = `${input.id}-hint`;
    input.setAttribute("aria-describedby", text.id);
    all.append(text);
  }
  return { all, input, line };
}
