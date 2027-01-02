// SPDX-License-Identifier: MPL-2.0

// The page with a bridge that is not Go. It is served as ui.go does it, with the same policy.
// "node server.cjs <state>" shows one of states.json in any browser.
const fs = require("node:fs");
const http = require("node:http");
const path = require("node:path");

const folder = path.dirname(__dirname);
const kinds = { ".html": "text/html", ".css": "text/css", ".js": "text/javascript", ".svg": "image/svg+xml" };
const policy = /const policy = ([^]*?)\n\n/.exec(fs.readFileSync(path.join(folder, "ui.go"), "utf8"))[1]
  .split(/\+\s*/).map((part) => JSON.parse(part)).join("");

// serve calls answer(name, args) for each call of the page. What it returns is the result, and
// a thrown { code, text, do } is an error. Without a result for ever, it is a promise that
// stays open.
function serve(answer, port = 0) {
  const server = http.createServer(async (request, response) => {
    response.setHeader("Content-Security-Policy", policy);
    if (request.url === "/bridge") {
      let body = "";
      for await (const part of request) body += part;
      const { name, args } = JSON.parse(body);
      let out;
      try {
        out = { result: (await answer(name, args)) ?? null };
      } catch (error) {
        out = { error };
      }
      response.setHeader("Content-Type", "application/json");
      response.end(JSON.stringify(out));
      return;
    }
    const file = { "/": path.join(folder, "index.html"), "/icon.svg": path.join(folder, "../../assets/icon/icon.svg") }[request.url]
      ?? path.join(folder, path.basename(request.url));
    if (!fs.existsSync(file) || !kinds[path.extname(file)]) {
      response.writeHead(404).end();
      return;
    }
    response.setHeader("Content-Type", kinds[path.extname(file)]);
    response.end(fs.readFileSync(file));
  });
  return new Promise((ready) => server.listen(port, "127.0.0.1", () => ready(server)));
}

const states = JSON.parse(fs.readFileSync(path.join(__dirname, "states.json"), "utf8"));
const setup = JSON.parse(fs.readFileSync(path.join(__dirname, "setup.json"), "utf8"));
const folders = JSON.parse(fs.readFileSync(path.join(__dirname, "folders.json"), "utf8"));
const restore = JSON.parse(fs.readFileSync(path.join(__dirname, "restore.json"), "utf8"));
const history = JSON.parse(fs.readFileSync(path.join(__dirname, "history.json"), "utf8"));
const about = { version: "0.1.42", system: "darwin", setup: false };

// within is how Go answers for the folders in the files here.
const within = ({ draft }) => draft.folders.map(({ path }) => {
  const around = draft.folders.find((f) => !f.removed && path.startsWith(`${f.path}/`));
  return { path, in: around?.path ?? "", leftOut: !!around && [...draft.rules, ...around.rules].includes(path.split("/").at(-1)) };
});

module.exports = { within, about, folders, history, restore, serve, setup, states };

if (require.main === module) {
  const state = states[process.argv[2] ?? "ok"];
  // Any password opens the file, and the access is there when it is asked for.
  const answers = { about, overview: state, chooseFile: { name: "for anna.rootcellar" }, dropFile: { name: "for anna.rootcellar" },
    openSetup: setup.preview, useSetup: setup.others, resumeSetup: setup.others,
    install: { state: "opened", noFullAccess: true, noShare: false, app: "", restarts: false },
    placed: { app: "/Applications/Rootcellar.app", other: "", version: "version 0.1.42", before: "" },
    access: { known: true, granted: false },
    folders: folders.settings, pickFolder: folders.picked, pickRule: folders.rules, history: history.history, unsaved: null, saveFolders: { state: "used" },
    suggestions: [], saveSuggestions: { state: "used" } };
  // Without a file: the key is unknown to the server until it is added.
  let allowed = false;
  Object.assign(answers, { begunSetup: setup.begun, pickPlace: { path: "/Volumes/Backup disk" }, askServer: setup.offered, approveServer: null, ownKey: setup.key,
    newCode: setup.code, confirmCode: { others: null }, copyText: null, openHelp: null, testMail: null });
  // What is restored takes 20 seconds here.
  let began = 0;
  const restoring = () => {
    if (!began) return restore.none;
    const percent = Math.floor((Date.now() - began) / 200);
    return percent < 100 ? { ...restore.fetching, progress: { ...restore.fetching.progress, percent } } : restore.done;
  };
  Object.assign(answers, { backups: state.setup === "done" ? restore.history : restore.others, restorePlace: restore.place, oldBackups: restore.old, deleteBackups: restore.deleted });
  serve((name, args) => {
    if (name === "suggestions" && process.argv[3] === "suggest") return folders.suggestions;
    if (name === "historyOf") return [5, 4].includes(args.id) ? history.failed : history.files;
    if (name === "setPlace") return args.place.kind === "server" ? setup.onServer : setup.onDisk;
    if (name === "installKey") allowed = true;
    if (name === "checkPlace") {
      if (!allowed) throw { code: "key-rejected", text: "The server does not let this computer log in yet.", do: "Add the key of this computer to the server." };
      return { hasBackups: false };
    }
    if (name === "listBackup") return args.path.endsWith("/Documents") ? restore.top : restore.work;
    if (name === "restore") began = Date.now();
    if (name === "cancelRestore" || name === "leaveRestore") began = 0;
    if (name === "restoring") return restoring();
    if (name === "checkRule") return [{ rule: args.rule.trim(), about: "" }];
    if (name === "within") return within(args);
    return name === "access" && args.again ? { known: true, granted: true } : answers[name];
  }, 8080).then(() => console.log("http://127.0.0.1:8080/"));
}
