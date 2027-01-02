// Takes the pictures of the app on the front page, in light and dark, with invented data.
// The page is the real one from desktop/ui, at the size that the window has at first.
//
//   node site/scripts/app-pictures.cjs <folder>
//
// It saves PNG files. site/README.md tells how they become the files in static/app/.
const path = require("node:path");
const { chromium } = require("playwright");
const ui = path.join(__dirname, "../../desktop/ui/test");
const { about, restore, serve, states } = require(path.join(ui, "server.cjs"));

const out = process.argv[2];
if (!out) throw new Error("usage: node app-pictures.cjs <folder>");

const now = new Date("2027-01-02T12:16:00+01:00");
const at = (text) => new Date(`${text}+01:00`).getTime();
const home = "/Users/anna";

const ok = states.ok.folders[0];
const overview = { ...states.ok,
  headline: "All folders are backed up, the oldest backup 3 hours ago",
  folders: [
    { ...ok, path: `${home}/Documents`, lastBackup: "2 January 2027 at 12:04 (12 minutes ago)", began: "It began 2 January 2027 at 11:59, and took 5 minutes", next: "today at 16:04" },
    { ...ok, path: `${home}/Pictures`, lastBackup: "2 January 2027 at 09:10 (3 hours ago)", began: "It began 2 January 2027 at 09:10, and took less than a minute", next: "tomorrow at 09:10" },
    { ...ok, path: `${home}/Music`, lastBackup: "2 January 2027 at 10:31 (1 hour ago)", began: "It began 2 January 2027 at 10:30, and took 1 minute", next: "tomorrow at 10:31" },
  ] };

const entry = (name, kind, size, changed) => ({ name, path: `${home}/Documents/${name}`, kind, size, changed: at(changed) });
const entries = [
  entry("Garden", "folder", "", "2026-12-28T10:12:00"),
  entry("Recipes", "folder", "", "2026-12-01T17:40:00"),
  entry("Taxes", "folder", "", "2026-11-02T20:05:00"),
  entry("beetroot soup.docx", "file", "84 kB", "2026-12-20T17:40:00"),
  entry("budget 2027.xlsx", "file", "46 kB", "2027-01-01T15:22:00"),
  entry("letter to the bank.docx", "file", "1.2 MB", "2026-11-03T09:00:00"),
  entry("notes.txt", "file", "512 bytes", "2027-01-02T10:02:00"),
];
const times = ["2027-01-02T11:59:00", "2027-01-02T07:58:00", "2027-01-01T19:55:00", "2027-01-01T15:51:00"];
const documents = { ...restore.history.folders[0], folder: `${home}/Documents`, path: `${home}/Documents`,
  backups: times.map((t, i) => ({ id: String(i + 1).padStart(64, "0"), began: at(t), ended: at(t) + 300000, files: 1234 })) };

const answers = { about, ready: null, suggestions: [], overview,
  backups: { folders: [documents], partly: false }, listBackup: { entries, total: entries.length, found: entries.length },
  restoring: restore.none, cancelReading: null };

const pictures = {
  status: async () => {},
  restore: async (page) => {
    await page.locator("#restore").click();
    await page.getByRole("button", { name: "Yesterday at 19:55", exact: true }).click();
    await page.getByText("notes.txt").first().waitFor();
  },
};

(async () => {
  const server = await serve((name) => {
    if (!(name in answers)) throw new Error(`no answer for ${name}`);
    return answers[name];
  });
  const browser = await chromium.launch();
  for (const colorScheme of ["light", "dark"]) {
    for (const [name, go] of Object.entries(pictures)) {
      const page = await browser.newPage({ viewport: { width: 904, height: 761 }, deviceScaleFactor: 1.5, colorScheme, timezoneId: "Europe/Copenhagen" });
      page.setDefaultTimeout(10000);
      await page.clock.setFixedTime(now);
      await page.goto(`http://127.0.0.1:${server.address().port}`);
      await page.locator("#headline").getByText("All folders").waitFor();
      await go(page);
      await page.evaluate(() => document.activeElement.blur());
      await page.mouse.move(0, 0);
      await page.screenshot({ path: path.join(out, `${name}-${colorScheme}.png`) });
      await page.close();
    }
  }
  await browser.close();
  server.closeAllConnections();
  server.close();
})();
