// SPDX-License-Identifier: MPL-2.0

// All texts of the window, so that other languages can follow. A name in {braces} is
// filled in, always as text and never as HTML.
export const texts = {
  name: "Rootcellar",
  notYet: "This window cannot show your backups yet.",
  useTerminal: "Until it can, open {terminal} and type:",
  terminal: { darwin: "Terminal", windows: "PowerShell", other: "a terminal" },
  command: "rootcellar status",
  version: "Version {version}",
  versionUnknown: "Version unknown",
  noAnswer: "The window gets no answer from Rootcellar.",
  noAnswerDo: "Quit Rootcellar from its icon {place}, and open it again.",
  place: { darwin: "in the menu bar", windows: "on the taskbar", other: "in the panel" },
};

export function fill(text, values) {
  return text.replace(/\{(\w+)\}/g, (all, name) => (Object.hasOwn(values, name) ? values[name] : all));
}
