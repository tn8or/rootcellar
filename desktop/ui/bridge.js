// SPDX-License-Identifier: MPL-2.0

// An error from Go. code is for the page, message and what to do are for the person.
export class BridgeError extends Error {
  constructor({ code, text, do: what }) {
    super(text);
    this.code = code;
    this.do = what ?? "";
  }
}

// bridge.call is the only way to Go. It gives what the Go function returned, or throws a
// BridgeError. With a signal, the call can be cancelled.
export const bridge = {
  async call(name, args = {}, { signal } = {}) {
    let response;
    try {
      response = await fetch("/bridge", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name, args }),
        signal,
      });
    } catch (cause) {
      if (signal?.aborted) throw new BridgeError({ code: "cancelled", text: "" });
      throw new BridgeError({ code: "no-answer", text: String(cause) });
    }
    if (!response.ok) throw new BridgeError({ code: "no-answer", text: `${response.status}` });
    const answer = await response.json();
    if (answer.error) throw new BridgeError(answer.error);
    return answer.result;
  },
};
