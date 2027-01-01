// SPDX-License-Identifier: MPL-2.0

import { texts } from "./texts.js";

// isPhotos tells if Go means the Photos library, which has no path to show.
export const isPhotos = (path) => path === "photos";

const graphemes = new Intl.Segmenter("en", { granularity: "grapheme" });

// baseName gives the last name in a path, or all of it for a disk.
export function baseName(path, system) {
  if (isPhotos(path)) return texts.photos;
  const names = path.split(system === "windows" ? /[\\/]/ : "/").filter(Boolean);
  return names.length > 1 || (names.length === 1 && system !== "windows") ? names.at(-1) : path;
}

// cut divides a text in two, so that the first part can be shortened and the end is always
// seen. It does not divide an emoji.
function cut(text, base) {
  const longest = 28;
  const all = Array.from(graphemes.segment(text), (s) => s.segment);
  if (all.length <= longest) return ["", text];
  const ofBase = text === base ? longest + 1 : Array.from(graphemes.segment(base)).length + 1;
  const at = Math.max(0, all.length - (ofBase <= longest ? ofBase : Math.ceil(longest / 2)));
  return [all.slice(0, at).join(""), all.slice(at).join("")];
}

// shortName leaves out the middle of a name that is too long for a sentence.
export function shortName(name) {
  const all = Array.from(graphemes.segment(name), (s) => s.segment);
  return all.length <= 40 ? name : `${all.slice(0, 25).join("")}…${all.slice(-14).join("")}`;
}

// showPath puts a path, or a name in one, in an element. What there is no room for is left
// out in the middle. The whole is shown by the mouse, and read by a screen reader.
export function showPath(element, text, base = text) {
  if (element.title === text && element.firstChild) return;
  const [start, end] = cut(text, base);
  const part = (name, content) => {
    const span = document.createElement("span");
    span.className = name;
    span.textContent = content;
    return span;
  };
  const seen = part("seen", "");
  seen.ariaHidden = "true";
  seen.append(part("start", start), part("end", end));
  element.title = text;
  element.replaceChildren(seen, part("unseen", text));
}
