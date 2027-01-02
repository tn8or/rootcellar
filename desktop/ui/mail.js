// SPDX-License-Identifier: MPL-2.0

// The settings for mail about problems. They are a step of the first setup, and a part of the
// page for the settings. Until they are turned on, there is only a switch.
import { button, field, make, paragraph } from "./fields.js";
import { fill, texts } from "./texts.js";

const words = texts.mail;

// providers are those that many people have: the mail server, and what to know about it. A
// domain that is not here has its server typed.
const gmail = { host: "smtp.gmail.com", note: words.gmail };
const icloud = { host: "smtp.mail.me.com", note: words.icloud };
const outlook = { host: "", note: words.outlook };
const providers = {
  "gmail.com": gmail, "googlemail.com": gmail,
  "icloud.com": icloud, "me.com": icloud, "mac.com": icloud,
  "outlook.com": outlook, "hotmail.com": outlook, "live.com": outlook, "msn.com": outlook,
};

const domainOf = (address) => address.trim().split("@")[1]?.replace(/>$/, "").toLowerCase() ?? "";

// MailPart has body, the elements for a page. was is mail from Go. test calls Go to send a mail
// and returns null or undefined if that failed, which it has told then. say tells what is wrong,
// announce tells a screen reader, and changed is called after each change.
export class MailPart {
  #was;
  #say;
  #changed;
  #box = make("input");
  #fields;
  #more;
  body;

  constructor({ was, test, say, announce, changed = () => {} }) {
    this.#was = was;
    this.#say = say;
    this.#changed = changed;
    const isOn = was.to !== "";
    Object.assign(this.#box, { type: "checkbox", id: "mail", checked: isOn });
    this.#box.setAttribute("role", "switch");
    const to = field(words.to, { value: was.to });
    const host = field(words.host, { value: was.host, hint: words.hostHint });
    const user = field(words.user, { value: was.user });
    const password = field(words.password, { type: "password", mono: true, hint: was.user ? words.passwordKept : words.passwordHint });
    const from = field(words.from, { value: was.from, hint: words.fromHint });
    const port = field(words.port, { value: was.port ? String(was.port) : "", hint: words.portHint });
    port.input.inputMode = "numeric";
    this.#fields = { to: to.input, host: host.input, user: user.input, password: password.input, from: from.input, port: port.input };
    const note = paragraph("", "note");
    const sent = paragraph("", "note");
    this.#more = make("details", "", make("summary", "", texts.newSetup.more), from.all, port.all);
    this.#more.open = was.from !== "" || was.port !== 0;
    const send = button(words.test, async () => {
      sent.hidden = true;
      if (!this.check()) return;
      const mail = this.#typed();
      const done = await test({ mail });
      if (done === null || done === undefined) return;
      sent.textContent = fill(words.sent, { to: mail.to });
      sent.hidden = false;
      announce(sent.textContent);
      send.focus({ preventScroll: true });
    });
    const form = make("div", "form", to.all, note, host.all, user.all, password.all, this.#more, make("div", "controls", send), sent);

    // What the address tells is filled in, until the person has typed something else there.
    const filled = { host: "", user: "" };
    const suggest = () => {
      const provider = providers[domainOf(to.input.value)];
      note.textContent = provider?.note ?? "";
      note.hidden = !provider;
      const known = { host: provider?.host ?? "", user: provider && provider.host === "" ? "" : to.input.value.trim() };
      for (const [name, value] of Object.entries(known)) {
        if (this.#fields[name].value !== filled[name]) continue;
        this.#fields[name].value = filled[name] = value;
      }
    };
    const show = () => { form.hidden = !this.#box.checked; };
    this.#box.onchange = () => {
      show();
      if (this.#box.checked) to.input.focus();
      this.#changed();
    };
    form.addEventListener("input", (event) => {
      if (event.target === to.input) suggest();
      sent.hidden = true;
      this.#changed();
    });
    suggest();
    sent.hidden = true;
    show();
    this.body = [make("label", "switch", this.#box, words.switch), form];
  }

  #typed() {
    const { to, from, host, user, password, port } = this.#fields;
    return { enabled: true, to: to.value.trim(), from: from.value.trim(), host: host.value.trim(), port: Number(port.value.trim()), user: user.value.trim(), password: password.value };
  }

  // check tells the person what is missing, and returns false then. Go knows the rest.
  check() {
    if (!this.#box.checked) return true;
    const wrong = (name, text, what = "") => {
      this.#say(text, what);
      this.#fields[name].focus();
      return false;
    };
    if (!this.#fields.to.value.trim()) return wrong("to", words.noAddress);
    if (!this.#fields.host.value.trim()) return wrong("host", words.noServer, words.noServerDo);
    if (!/^\d{0,5}$/.test(this.#fields.port.value.trim())) {
      this.#more.open = true;
      return wrong("port", texts.newSetup.badPort, texts.newSetup.badPortDo);
    }
    return true;
  }

  // change is what to change for Go, or null.
  change() {
    const was = this.#was;
    if (!this.#box.checked) return was.to === "" ? null : { enabled: false, to: "", from: "", host: "", port: 0, user: "", password: "" };
    const now = this.#typed();
    const same = ["to", "from", "host", "port", "user"].every((name) => now[name] === was[name]) && now.password === "";
    return same ? null : now;
  }

  // forget is for when the password is not needed again.
  forget() { this.#fields.password.value = ""; }
}
