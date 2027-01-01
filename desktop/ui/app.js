// SPDX-License-Identifier: MPL-2.0

import { bridge } from "./bridge.js";
import { fill, texts } from "./texts.js";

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

// useSystem takes the system and its accent colour from Go, as not all web views know the
// colour.
function useSystem({ system, accent }) {
  root.dataset.system = system;
  const rgb = /^rgb\((\d+),\s*(\d+),\s*(\d+)\)$/.exec(accent);
  if (!rgb) return;
  const [r, g, b] = rgb.slice(1).map((v) => {
    const c = v / 255;
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  });
  // White text, as the systems do, until it is hard to read.
  const luminance = 0.2126 * r + 0.7152 * g + 0.0722 * b;
  root.style.setProperty("--accent", accent);
  root.style.setProperty("--on-accent", 1.05 / (luminance + 0.05) >= 3 ? "#fff" : "#000");
}

function show(about) {
  const own = (choices) => choices[about.system] ?? choices.other;
  document.title = texts.name;
  element("name").textContent = texts.name;
  element("message").textContent = texts.notYet;
  element("do").textContent = fill(texts.useTerminal, { terminal: own(texts.terminal) });
  element("command").textContent = texts.command;
  element("version").textContent = about.version ? fill(texts.version, about) : texts.versionUnknown;
}

function showNoAnswer() {
  const mac = navigator.userAgent.includes("Macintosh");
  const system = mac ? "darwin" : navigator.userAgent.includes("Windows") ? "windows" : "other";
  element("name").textContent = texts.name;
  element("message").textContent = texts.noAnswer;
  element("do").textContent = fill(texts.noAnswerDo, { place: texts.place[system] });
  element("command").hidden = true;
  element("version").textContent = "";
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
  try {
    const about = await bridge.call("about");
    useSystem(about);
    show(about);
    // The window is shown after this.
    await bridge.call("ready", { version: about.version, guarded: inlineIsRefused() });
  } catch {
    showNoAnswer();
    return;
  }
  // The person may have changed the accent colour.
  addEventListener("focus", () => bridge.call("about").then(useSystem, () => {}));
}

start();
