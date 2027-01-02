// SPDX-License-Identifier: MPL-2.0

// How the pages write days and times.
import { fill, texts } from "./texts.js";

const words = texts.restore;

const part = (time, options) => new Intl.DateTimeFormat("en-GB", options).format(time);
export const clock = (time, seconds = false) => part(time, { hour: "2-digit", minute: "2-digit", hourCycle: "h23", ...(seconds ? { second: "2-digit" } : {}) });
export const sameDay = (a, b) => new Date(a).toDateString() === new Date(b).toDateString();

// dayOf says a day as people do, such as "Yesterday" or "Wednesday 30 December". The year is
// told if it is not this one.
export function dayOf(time, weekday = true) {
  const today = new Date();
  if (sameDay(time, today)) return words.today;
  if (sameDay(time, new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1))) return words.yesterday;
  const day = `${part(time, { day: "numeric" })} ${part(time, { month: "long" })}`;
  const year = new Date(time).getFullYear() === today.getFullYear() ? "" : ` ${new Date(time).getFullYear()}`;
  return `${weekday ? `${part(time, { weekday: "long" })} ` : ""}${day}${year}`;
}

export const at = (time, weekday) => fill(words.at, { day: dayOf(time, weekday), time: clock(time) });

// within is for the middle of a sentence. The names of days keep their capital.
export function within(time, weekday) {
  const text = at(time, weekday);
  return [words.today, words.yesterday].includes(dayOf(time)) ? text.charAt(0).toLowerCase() + text.slice(1) : text;
}
