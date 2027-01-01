// SPDX-License-Identifier: MPL-2.0

// All texts of the window, so that other languages can follow. A name in {braces} is
// filled in, always as text and never as HTML. What is wrong and when is told by Go, in the
// same words as the command "rootcellar status".
export const texts = {
  name: "Rootcellar",
  version: "Version {version}",
  versionUnknown: "Version unknown",
  main: "How your backups are",

  level: {
    ok: "All is well",
    working: "Working",
    attention: "Needs attention",
    stopped: "Not backing up",
    unknown: "Not known",
  },
  fix: { start: "Start", restart: "Start again" },
  fixing: "Starting…",
  backUp: "Back up now",
  backUpAll: "Back up all now",
  backUpOne: "Back up {name} now",
  asked: "Rootcellar has been asked to back up.",
  askedDo: "It starts within a minute, or when the backup that runs now is done.",

  folders: "Folders",
  last: "Last backup: {time}",
  next: "Next: {time}",
  waiting: "A backup has been asked for",
  unread: { one: "1 file could not be read", more: "{count} files could not be read" },
  progress: "Backup of {name}",
  running: "Backing up now",
  runningFor: "Backing up for {time}",
  left: "Time left: {time}",
  speed: "Reading {speed}",

  folderProblem: "Needs attention",
  otherProblems: "Also wrong",
  since: "Since {time}",
  details: "Details",
  notes: "Good to know",
  leftOut: "What is not backed up",

  none: "Welcome to Rootcellar",
  noneText: "Nothing is backed up yet, as Rootcellar is not set up on this computer. There are two ways to begin.",
  unfinished: "The setup is not finished",
  unfinishedText: "Nothing is backed up before it is.",
  // Each has what it is for, and the command to type.
  ways: {
    import: ["Somebody has given you a setup file", "{command} import <file>"],
    setup: ["You make the setup yourself", "{command} setup"],
    finish: ["To go on, open {terminal} and type", "{command} setup"],
  },
  inTerminal: "Open {terminal} and type the command.",
  terminal: { darwin: "Terminal", windows: "PowerShell", other: "a terminal" },

  looking: "Looking at your backups…",
  noAnswer: "The window gets no answer from Rootcellar",
  noAnswerDo: "If this does not change soon, quit Rootcellar from its icon {place}, and open it again. Backups that run in the background go on.",
  place: { darwin: "in the menu bar", windows: "on the taskbar", other: "in the panel" },
};

export function fill(text, values) {
  return text.replace(/\{(\w+)\}/g, (all, name) => (Object.hasOwn(values, name) ? values[name] : all));
}
