// The settings page draws what the service describes: areas, their sections, fields
// and actions. It knows no setting of its own.
"use strict";

const $ = (id) => document.getElementById(id);
const state = {
  areas: [],      // the pages, in the sidebar's order
  current: "",    // the page shown
  shown: null,    // its area, as drawn
  latest: null,   // its area, as last heard
  watch: null,    // the EventSource following it
  held: {},       // "section/key" → values set and not applied yet
  wrongs: {},     // "section/key" → {field, message}
  picked: {},     // section → the device shown
  working: 0,
};

function el(tag, props, ...children) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(props || {})) {
    if (k === "class") e.className = v;
    else if (k === "text") e.textContent = v;
    else if (k.startsWith("on")) e.addEventListener(k.slice(2), v);
    else if (v !== undefined && v !== null && v !== false) e.setAttribute(k, v === true ? "" : v);
  }
  for (const c of children.flat()) if (c) e.append(c);
  return e;
}

// lock is the mark of what asks for an administrator's password.
const adminNote = "Asks for an administrator's password";
function lock() {
  const s = el("span", { class: "lock", title: adminNote, "aria-label": adminNote });
  s.innerHTML = '<svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true"><path d="M5 7V5a3 3 0 0 1 6 0v2" fill="none" stroke="currentColor" stroke-width="1.6"/><rect x="3" y="7" width="10" height="7" rx="1.5" fill="currentColor"/></svg>';
  return s;
}

// showApproval says how long an administrator's approval still holds for this page.
let approvalTimer = null;
async function showApproval() {
  clearTimeout(approvalTimer);
  let left = 0;
  try { left = (await (await fetch("/api/approval", { credentials: "same-origin" })).json()).left || 0; } catch (e) { left = 0; }
  const line = $("approval");
  line.hidden = left <= 0;
  if (left > 0) {
    const minutes = Math.ceil(left / 60);
    line.replaceChildren(lock(), "Approved for " + (minutes > 1 ? minutes + " more minutes" : "another minute"));
    approvalTimer = setTimeout(showApproval, Math.min(left, 30) * 1000);
  }
}

function toast(text) {
  const t = el("div", { class: "toast", text });
  $("toasts").append(t);
  setTimeout(() => t.remove(), 5000);
}

function sentence(s) {
  s = (s || "").trim();
  if (!s) return s;
  s = s[0].toUpperCase() + s.slice(1);
  return /[.!?]$/.test(s) ? s : s + ".";
}

async function getJSON(url, options) {
  const r = await fetch(url, Object.assign({ credentials: "same-origin" }, options));
  if (r.status === 401) throw new Error("Signed out: open a new link from system-config-wui link.");
  if (!r.ok) throw new Error(await r.text());
  return r.json();
}

// The sidebar.

async function loadAreas() {
  try {
    const a = await getJSON("/api/areas");
    if (a.error) throw new Error(a.error.message);
    state.areas = a.areas || [];
  } catch (e) {
    $("page").replaceChildren(el("p", { class: "muted", text: sentence(e.message) }));
    return;
  }
  drawSidebar();
  const [page, part] = linked();
  const first = state.areas.find((a) => a.id === page) || state.areas[0];
  if (first) open(first.id, first.id === page ? part : "");
  // A settings link followed in the page, or typed: #page or #page/section.
  window.addEventListener("hashchange", () => {
    const [page, part] = linked();
    if (page && (page !== state.current || part)) leaving(() => open(page, part));
  });
}

// linked is the page and section the address names: #power/battery.
function linked() {
  const [page, part] = decodeURIComponent(location.hash.slice(1)).split("/");
  return [page || "", part || ""];
}

function drawSidebar() {
  const typed = $("search").value.trim().toLowerCase();
  const list = $("pages");
  list.replaceChildren();
  let group = null;
  const hide = localStorage.getItem("hideMissing") === "1";
  const missing = state.areas.some((a) => a.absent);
  for (const a of state.areas) {
    if (typed && !(a.title + " " + (a.help || "")).toLowerCase().includes(typed)) continue;
    if (hide && a.absent && a.id !== state.current) continue;
    if ((a.group_title || "") !== group) {
      group = a.group_title || "";
      if (group) {
        const heading = el("li", { class: "group", text: group });
        if (a.group === "hardware" && missing) {
          // Hides the pages of devices this machine has none of, or shows them again.
          heading.append(el("button", { type: "button", class: "eye", text: hide ? "Show all" : "Hide missing",
            title: hide ? "Show pages of devices this machine does not have" : "Hide pages of devices this machine does not have",
            "aria-pressed": String(hide),
            onclick: () => { localStorage.setItem("hideMissing", hide ? "0" : "1"); drawSidebar(); } }));
        }
        list.append(heading);
      }
    }
    const link = el("a", { href: "#" + encodeURIComponent(a.id), text: a.title, title: a.help || "",
      onclick: (ev) => { ev.preventDefault(); leaving(() => open(a.id)); } });
    if (a.id === state.current) link.setAttribute("aria-current", "page");
    list.append(el("li", {}, link));
  }
}

// What was set and not applied is lost on leaving, unless the person keeps it.
function leaving(then) {
  if (!changed()) return then();
  ask("Unapplied changes", "Apply the changes made on this page first?", [
    ["Discard", () => { forget(); then(); }],
    ["Apply", () => applyHeld(then), true],
  ]);
}

function open(id, part) {
  if (state.watch) state.watch.close();
  forget();
  state.current = id;
  state.part = part || ""; // the section to bring into view once drawn
  state.shown = null;
  history.replaceState(null, "", "#" + encodeURIComponent(id));
  const known = state.areas.find((a) => a.id === id) || { title: id };
  $("title").textContent = known.title;
  $("help").textContent = known.help || "";
  $("page").replaceChildren(el("p", { class: "muted", text: "Reading…" }));
  drawSidebar();
  const w = new EventSource("/api/watch?area=" + encodeURIComponent(id));
  state.watch = w;
  w.onmessage = (ev) => heard(JSON.parse(ev.data));
  w.addEventListener("failure", (ev) => {
    const f = JSON.parse(ev.data) || {};
    $("page").replaceChildren(el("p", { class: "muted", text: sentence(f.message) }));
  });
}

// heard is the page as the service has it now. Sections with something being set stay
// as they are until it is applied or reset.
function heard(area) {
  if (state.shown && state.shown.id === area.id) {
    const [came, went] = devicesChanged(state.shown.sections || [], area.sections || []);
    came.forEach((d) => toast("Connected: " + d));
    went.forEach((d) => toast("Removed: " + d));
  }
  state.latest = area;
  if (state.working > 0 || document.querySelector(".arrange .held")) return; // drawn when done
  draw(area);
}

function devicesChanged(before, now) {
  const came = [], went = [];
  for (const s of now) {
    if (!s.pick) continue;
    const b = before.find((x) => x.id === s.id);
    if (!b) continue;
    const had = new Set((b.records || []).map((r) => r.key));
    const has = new Set((s.records || []).map((r) => r.key));
    for (const r of s.records || []) if (!had.has(r.key)) came.push(r.title);
    for (const r of b.records || []) if (!has.has(r.key)) went.push(r.title);
  }
  return [came, went];
}

// The page.

function draw(area) {
  const focused = document.activeElement && document.activeElement.dataset.at;
  state.shown = area;
  $("title").textContent = area.title;
  $("help").textContent = area.help || "";
  const page = $("page");
  const scroll = page.scrollTop;
  if (!area.sections || area.sections.length === 0) {
    page.replaceChildren(el("p", { class: "muted", text: "This machine has nothing to set here." }));
  } else {
    page.replaceChildren(...area.sections.map((s) => section(area, s)));
  }
  if ((area.related || []).length) {
    // Pages people look for next.
    page.append(el("section", { class: "related" }, el("h2", { text: "Related settings" }),
      el("ul", {}, area.related.map((r) => el("li", {}, el("a", { href: "#" + encodeURIComponent(r.id), text: r.title }))))));
  }
  page.scrollTop = scroll;
  if (state.part) {
    const there = document.getElementById("section-" + state.part);
    state.part = "";
    if (there) there.scrollIntoView({ block: "start" });
  }
  if (focused) {
    const again = page.querySelector(`[data-at="${CSS.escape(focused)}"]`);
    if (again) again.focus();
  }
  marks();
}

const keyOf = (s, r) => s.id + "/" + (r.key || "");
const has = (r, id) => !(r.lacks || []).includes(id);
const holds = (f) => !f.read_only && f.kind !== "try";

function fieldsOf(s, r) {
  return s.fields.map((f) => (r.options && r.options[f.id] ? Object.assign({}, f, { options: r.options[f.id] }) : f));
}

function section(area, s) {
  const box = el("section", { id: "section-" + s.id }, el("h2", {}, s.admin ? lock() : null, s.title));
  if (s.help) box.append(el("p", { class: "muted", text: s.help }));
  const records = s.records || [];
  const buttons = [];
  if ((s.list || s.pick || s.each) && records.length === 0 && s.none) box.append(el("p", { class: "muted", text: s.none }));
  if (s.pick && records.length > 0) {
    const r = records.find((x) => x.key === state.picked[s.id]) || records[0];
    if (s.arrange) box.append(arrangement(s, r));
    box.append(fields(area, s, r, records));
    if (r.defaults && Object.keys(r.defaults).length > 0) buttons.push(el("button", { type: "button", text: "Defaults", title: "The values " + r.title + " has of itself", onclick: () => defaults(s, r) }));
    for (const a of r.actions || []) buttons.push(actionButton(area, s, r, a));
  } else if (s.each && records.length > 0) {
    for (const r of records) {
      box.append(el("div", { class: "record-title", text: r.title }), fields(area, s, r));
      if ((r.actions || []).length) box.append(el("div", { class: "buttons" }, r.actions.map((a) => actionButton(area, s, r, a))));
    }
  } else if (s.list) {
    if (records.length) box.append(table(area, s));
  } else if (records.length > 0) {
    const r = records[0];
    box.append(fields(area, s, r));
    for (const a of r.actions || []) buttons.push(actionButton(area, s, r, a));
  }
  for (const a of s.actions || []) buttons.push(actionButton(area, s, {}, a));
  if (buttons.length) box.append(el("div", { class: "buttons" }, buttons));
  return box;
}

function table(area, s) {
  const shown = s.fields.filter((f) => f.kind !== "secret" && f.kind !== "file" && !f.hidden && f.kind !== "try");
  const head = el("tr", {}, el("th", { text: "Name" }), shown.map((f) => el("th", { text: f.title })), el("th", {}));
  const rows = (s.records || []).map((r) => {
    const fs = fieldsOf(s, r);
    return el("tr", {}, el("td", { text: r.title || r.key }),
      shown.map((f) => {
        const real = fs.find((x) => x.id === f.id);
        if (!has(r, f.id)) return el("td", {});
        if (holds(real) && real.kind === "switch") return el("td", {}, input(area, s, r, real));
        return el("td", { text: show(real, r.values[f.id]) });
      }),
      el("td", {}, el("div", { class: "buttons" }, (r.actions || []).map((a) => actionButton(area, s, r, a)))));
  });
  return el("table", {}, el("thead", {}, head), el("tbody", {}, rows));
}

function show(f, v) {
  const o = (f.options || []).find((x) => x.value === v);
  if (o) return o.title || o.value;
  if (f.kind === "switch") return v === "on" ? "On" : "Off";
  return v && f.unit ? v + " " + f.unit : v || "";
}

// fields are a record's values, each ready to be changed; a section of devices has the
// device to show chosen at its top.
function fields(area, s, r, devices) {
  const grid = el("div", { class: "rows" });
  if (devices) {
    const choose = el("select", { "aria-label": "Device", "data-at": s.id + "/device", onchange: (ev) => { state.picked[s.id] = ev.target.value; draw(state.shown); } },
      devices.map((d) => el("option", { value: d.key, text: d.title, selected: d.key === r.key })));
    choose.disabled = devices.length < 2;
    grid.append(el("label", { text: "Device" }), choose);
  }
  const key = keyOf(s, r);
  const wrong = state.wrongs[key];
  let line = null;
  for (const f of fieldsOf(s, r)) {
    if (!has(r, f.id) || f.hidden) continue;
    if (f.read_only) {
      const v = r.values[f.id];
      if (v && f.kind !== "secret" && f.kind !== "file") grid.append(el("div", { class: "label", text: f.title }), el("div", { text: show(f, v) }));
      line = null;
      continue;
    }
    const control = input(area, s, r, f);
    if (f.beside && line) {
      line.append(el("span", { class: "beside" }, el("span", { text: f.title + ":" }), control));
    } else {
      line = el("div", { class: "line" }, control);
      grid.append(el("label", { text: f.title }), line);
      if (f.help && f.kind !== "try") grid.append(el("div", { class: "help", text: f.help }));
    }
    if (wrong && wrong.field === f.id) grid.append(el("div", { class: "wrong", role: "alert", text: sentence(wrong.message) }));
  }
  if (wrong && !wrong.field) grid.append(el("div", { class: "wrong", role: "alert", text: sentence(wrong.message) }));
  return grid;
}

function input(area, s, r, f) {
  const key = keyOf(s, r);
  const at = key + "/" + f.id;
  let value = f.id in (r.values || {}) ? r.values[f.id] : f.default || "";
  if (f.kind === "secret") value = "";
  if (state.held[key] && f.id in state.held[key]) value = state.held[key][f.id];
  const set = (v) => edited(s, r, f, v);
  switch (f.kind) {
    case "try":
      return el("input", { type: "text", placeholder: f.help || "", "aria-label": f.title, "data-at": at });
    case "switch": {
      const c = el("input", { type: "checkbox", class: "switch", role: "switch", "aria-label": f.title, "data-at": at, onchange: (ev) => set(ev.target.checked ? "on" : "off") });
      c.checked = value === "on";
      return c;
    }
    case "choice": {
      const options = (f.options || []).slice();
      if (!f.required && !options.some((o) => o.value === "")) options.unshift({ value: "", title: "None" });
      return el("select", { "aria-label": f.title, "data-at": at, onchange: (ev) => set(ev.target.value) },
        options.map((o) => el("option", { value: o.value, text: o.title || o.value, selected: o.value === value })));
    }
    case "number": {
      if (f.slide && (f.max || 0) > (f.min || 0)) {
        const reading = el("output", { text: value + (f.unit ? " " + f.unit : "") });
        const range = el("input", { type: "range", min: f.min || 0, max: f.max, value, "aria-label": f.title, "data-at": at,
          oninput: (ev) => { reading.textContent = ev.target.value + (f.unit ? " " + f.unit : ""); },
          onchange: (ev) => set(ev.target.value) });
        return el("span", { class: "slide" }, range, reading);
      }
      const n = el("input", { type: "number", value, min: f.min, max: f.max || undefined, "aria-label": f.title, "data-at": at,
        onchange: (ev) => set(ev.target.value) });
      return f.unit ? el("span", { class: "beside" }, n, el("span", { class: "unit", text: f.unit })) : n;
    }
    default: {
      const t = el("input", { type: f.kind === "secret" ? "password" : "text", value, "aria-label": f.title, "data-at": at,
        placeholder: f.kind === "secret" ? "Unchanged" : "", oninput: (ev) => set(ev.target.value) });
      return t;
    }
  }
}

const typed = (f) => f.kind === "text" || f.kind === "secret";

// edited keeps what was set, unless it is what the record holds already; an instant
// section applies it at once, unless it is typed.
function edited(s, r, f, v) {
  const key = keyOf(s, r);
  const was = f.kind === "secret" ? "" : (r.values || {})[f.id];
  const held = state.held[key] || {};
  if (v === was) delete held[f.id]; else held[f.id] = v;
  if (Object.keys(held).length) state.held[key] = held; else delete state.held[key];
  delete state.wrongs[key];
  if (s.instant && Object.keys(held).length && !fieldsOf(s, r).some((x) => x.id in held && typed(x))) {
    applyHeld(null, key);
    return;
  }
  marks();
}

function defaults(s, r) {
  const key = keyOf(s, r);
  const held = {};
  for (const [id, v] of Object.entries(r.defaults || {})) if (has(r, id) && r.values[id] !== v) held[id] = v;
  delete state.held[key];
  if (Object.keys(held).length) state.held[key] = held;
  if (s.instant) return applyHeld(null, key);
  draw(state.shown);
}

function changed() { return Object.keys(state.held).length > 0; }
function forget() { state.held = {}; state.wrongs = {}; marks(); }

// marks shows Apply and Reset where the page has something to set.
function marks() {
  const area = state.shown;
  const some = area && (area.sections || []).some((s) => (s.fields || []).some(holds) && (!s.instant || s.fields.some((f) => holds(f) && typed(f))));
  $("bar").hidden = !some;
  $("apply").disabled = !changed() || state.working > 0;
  $("try").disabled = $("apply").disabled || Object.keys(state.held).length !== 1; // one change is tried at a time
  $("reset").disabled = !changed() || state.working > 0;
  const admin = some && (area.sections || []).some((s) => s.admin && (s.records || []).some((r) => state.held[keyOf(s, r)]));
  $("apply-lock").hidden = !admin;
  $("apply").title = admin ? adminNote : "";
  showCommand();
}

// showCommand shows what was set and not applied as the system-config commands that do
// the same, as the service writes them.
let commandAsked = 0;
async function showCommand() {
  const line = $("command");
  if (!changed() || !state.shown) { line.hidden = true; return; }
  const n = ++commandAsked;
  const a = await getJSON("/api/command", { method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ area: state.shown.id, held: state.held }) });
  if (n !== commandAsked) return;
  line.textContent = a.text || "";
  line.hidden = !a.text;
}

// The screens' arrangement: each a box at its place, to click or drag.

function arrangement(s, chosen) {
  const box = el("div", { class: "arrange", role: "group", "aria-label": "How the screens stand together" });
  const items = (s.records || []).map((r) => {
    const held = state.held[keyOf(s, r)] || {};
    const n = (id) => Number(id in held ? held[id] : r.values[id]) || 0;
    return { r, x: n("x"), y: n("y"), w: n("width"), h: n("height") };
  }).filter((i) => i.w > 0 && i.h > 0);
  if (!items.length) return box;
  requestAnimationFrame(() => {
    const minX = Math.min(...items.map((i) => i.x)), minY = Math.min(...items.map((i) => i.y));
    const maxX = Math.max(...items.map((i) => i.x + i.w)), maxY = Math.max(...items.map((i) => i.y + i.h));
    const pad = 12, wide = (maxX - minX) * 1.5, high = (maxY - minY) * 1.5;
    const k = Math.min((box.clientWidth - 2 * pad) / Math.max(wide, 1), (box.clientHeight - 2 * pad) / Math.max(high, 1));
    const ox = (box.clientWidth - (maxX - minX) * k) / 2 - minX * k, oy = (box.clientHeight - (maxY - minY) * k) / 2 - minY * k;
    for (const i of items) {
      const b = el("div", { class: "box" + (i.r.key === chosen.key ? " chosen" : "") + (i.r.values.on === "off" ? " off" : ""), text: i.r.key, title: i.r.title });
      const place = () => { b.style.left = ox + i.x * k + 2 + "px"; b.style.top = oy + i.y * k + 2 + "px"; };
      b.style.width = i.w * k - 4 + "px";
      b.style.height = i.h * k - 4 + "px";
      place();
      let from = null;
      b.addEventListener("pointerdown", (ev) => {
        from = { px: ev.clientX, py: ev.clientY, x: i.x, y: i.y };
        b.setPointerCapture(ev.pointerId);
        b.classList.add("held");
      });
      b.addEventListener("pointermove", (ev) => {
        if (!from) return;
        i.x = from.x + (ev.clientX - from.px) / k;
        i.y = from.y + (ev.clientY - from.py) / k;
        place();
      });
      b.addEventListener("pointerup", (ev) => {
        if (!from) return;
        const moved = Math.hypot(ev.clientX - from.px, ev.clientY - from.py) >= 4;
        from = null;
        b.classList.remove("held");
        state.picked[s.id] = i.r.key;
        if (moved) {
          const key = keyOf(s, i.r);
          const held = state.held[key] || {};
          for (const [id, v] of [["x", Math.round(i.x)], ["y", Math.round(i.y)]]) {
            if (String(v) === i.r.values[id]) delete held[id]; else held[id] = String(v);
          }
          if (Object.keys(held).length) state.held[key] = held; else delete state.held[key];
          delete state.wrongs[key];
        }
        draw(state.latest || state.shown);
      });
      box.append(b);
    }
  });
  return box;
}

// Applying.

// change sends a request, and follows its answer: progress, questions for a password,
// then whether it was done. progress, if given, hears each line.
async function change(request, progress) {
  const r = await fetch("/api/apply", { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: JSON.stringify(request) });
  if (r.status === 401) return { error: { message: "Signed out: open a new link from system-config-wui link" } };
  if (!r.ok) return { error: { message: await r.text() } };
  const reader = r.body.getReader();
  const decoder = new TextDecoder();
  let rest = "", last = { error: { message: "the service stopped answering" } };
  for (;;) {
    const { value, done } = await reader.read();
    if (done) break;
    rest += decoder.decode(value, { stream: true });
    let at;
    while ((at = rest.indexOf("\n")) >= 0) {
      const line = rest.slice(0, at).trim();
      rest = rest.slice(at + 1);
      if (!line) continue;
      const m = JSON.parse(line);
      if ("progress" in m && progress) progress(m.progress);
      else if ("question" in m) password(m);
      else if (m.done) last = m;
    }
  }
  if (last.pending) keepOrUndo(last.pending);
  showApproval();
  return last;
}

function password(q) {
  const field = el("input", { type: "password", autocomplete: "current-password", "aria-label": "Password" });
  const send = (ok) => fetch("/api/answer", { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ id: q.id, answer: ok ? field.value : "", ok }) });
  dialog("Password", [el("p", { text: sentence(q.question) }), field], [["Cancel", () => send(false)], ["OK", () => send(true), true]]);
  field.focus();
}

// applyHeld applies what was set, record after record, or only one; a refusal is shown
// at its field.
async function applyHeld(then, only) {
  const trying = state.trying; state.trying = false;
  const area = state.shown;
  if (!area) return;
  const parts = [];
  for (const s of area.sections || []) for (const r of s.records || []) {
    const key = keyOf(s, r);
    if (state.held[key] && (!only || key === only)) parts.push({ s, r, key, values: state.held[key] });
  }
  state.working++;
  marks();
  $("status").textContent = "Applying…";
  let ok = true;
  for (const p of parts) {
    const answer = await change({ area: area.id, section: p.s.id, key: p.r.key, values: p.values, try: trying });
    if (answer.error) {
      ok = false;
      if (answer.error.code === "changed-by-hand") {
        byHand(answer.error, { area: area.id, section: p.s.id, key: p.r.key, values: p.values });
      }
      if (p.s.instant) delete state.held[p.key];
      state.wrongs[p.key] = { field: answer.error.field || "", message: answer.error.message };
      if (p.s.pick) state.picked[p.s.id] = p.r.key;
      break;
    }
    delete state.held[p.key];
    delete state.wrongs[p.key];
  }
  state.working--;
  $("status").textContent = "";
  draw(state.latest || area);
  if (ok && then) then();
}

function byHand(error, request) {
  ask("Changed by hand", sentence(error.message) + " Replace it?", [
    ["Cancel", () => {}],
    ["Replace", async () => {
      const a = await change(Object.assign({}, request, { replace: true }));
      if (a.error) toast(sentence(a.error.message)); else forget();
    }, true],
  ]);
}

// Actions.

function actionButton(area, s, r, a) {
  const tip = [a.help, a.admin ? adminNote : ""].filter(Boolean).join(". ");
  return el("button", { type: "button", title: tip, onclick: () => act(area, s, r, a) }, a.admin ? lock() : null, a.title);
}

function act(area, s, r, a) {
  const go = (values) => run(area, s, r, a, values);
  const fields = a.fields || [];
  if (fields.length) {
    const inputs = {};
    const rows = el("div", { class: "rows" });
    for (const f of fields) {
      let control;
      if (f.kind === "choice") control = el("select", {}, (f.options || []).map((o) => el("option", { value: o.value, text: o.title || o.value })));
      else if (f.kind === "switch") { control = el("input", { type: "checkbox", class: "switch" }); control.checked = f.default === "on"; }
      else if (f.kind === "file") control = el("input", { type: "file" }); // read here, sent as what it holds
      else control = el("input", { type: f.kind === "secret" ? "password" : f.kind === "number" ? "number" : "text", value: f.default || "" });
      inputs[f.id] = control;
      rows.append(el("label", { text: f.title }), control);
      if (f.help) rows.append(el("div", { class: "help", text: f.help }));
    }
    dialog(a.title, [a.help ? el("p", { class: "muted", text: a.help }) : null, rows], [["Cancel", () => {}], [a.title, async () => {
      const values = {};
      for (const f of fields) {
        if (f.kind === "file") {
          const file = inputs[f.id].files[0];
          if (file && file.size > 65536) { toast(file.name + " is too large for a settings file."); return; }
          values[f.id] = file ? await file.text() : "";
        } else values[f.id] = f.kind === "switch" ? (inputs[f.id].checked ? "on" : "off") : inputs[f.id].value;
      }
      go(values);
    }, true]]);
    return;
  }
  if (a.confirm) return ask(a.title, a.confirm, [["Cancel", () => {}], [a.title, () => go({}), true]]);
  go({});
}

async function run(area, s, r, a, values) {
  const request = { area: area.id, section: s.id, key: r.key || "", action: a.id, values };
  let log = null;
  if (a.long) {
    log = el("pre", {});
    dialog(a.title, [log], [["Close", () => {}, true]], true);
  }
  state.working++;
  $("status").textContent = a.title + "…";
  const answer = await change(request, (line) => { if (log) { log.textContent += line + "\n"; log.scrollTop = log.scrollHeight; } });
  state.working--;
  $("status").textContent = "";
  if (answer.error) {
    if (log) log.textContent += "\n" + sentence(answer.error.message) + "\n";
    else toast(sentence(answer.error.message));
  } else if (log) {
    log.textContent += "\nDone.\n";
  } else {
    toast(a.title + ": done");
  }
  draw(state.latest || state.shown);
}

// A change that can cut off access is kept only when the person says so in time.
let keepTimer = null;
function keepOrUndo(p) {
  clearInterval(keepTimer);
  let left = p.seconds;
  const bar = $("keep");
  if (p.trial) { // tried for now: no countdown, it waits for the end of the session
    $("keep-text").textContent = `Trying “${p.title}”. It goes back when the session ends, unless you keep it.`;
    bar.hidden = false;
    $("keep-yes").onclick = async () => { bar.hidden = true; const a = await getJSON("/api/keep", { method: "POST" }); if (a.error) toast(sentence(a.error.message)); };
    $("keep-undo").onclick = async () => { bar.hidden = true; await getJSON("/api/undo?id=" + p.id, { method: "POST" }); };
    return;
  }
  const say = () => { $("keep-text").textContent = `Keep “${p.title}”? It is reversed in ${left} s.`; };
  say();
  bar.hidden = false;
  keepTimer = setInterval(() => { left--; say(); if (left <= 0) { clearInterval(keepTimer); bar.hidden = true; toast("Reversed: " + p.title); } }, 1000);
  $("keep-yes").onclick = async () => { clearInterval(keepTimer); bar.hidden = true; const a = await getJSON("/api/keep", { method: "POST" }); if (a.error) toast(sentence(a.error.message)); };
  $("keep-undo").onclick = async () => { clearInterval(keepTimer); bar.hidden = true; await getJSON("/api/undo?id=" + p.id, { method: "POST" }); };
}

// The changes made, each to undo.
async function changes() {
  const h = await getJSON("/api/history");
  const rows = (h.entries || []).map((e) => el("tr", {}, el("td", { text: e.time }), el("td", { text: e.title }), el("td", { text: e.user }),
    el("td", {}, e.undoable ? el("button", { type: "button", text: "Undo", onclick: () => undo(e.id, false) }) : null)));
  dialog("Changes", [rows.length ? el("table", {}, el("tbody", {}, rows)) : el("p", { class: "muted", text: "Nothing was changed yet." })], [["Close", () => {}, true]]);
}

async function undo(id, replace) {
  $("dialog").close();
  const a = await getJSON(`/api/undo?id=${id}&replace=${replace}`, { method: "POST" });
  if (a.error && a.error.code === "changed-by-hand" && !replace) {
    return ask("Undo", sentence(a.error.message) + " Undo it anyway?", [["Cancel", () => {}], ["Undo", () => undo(id, true), true]]);
  }
  toast(a.error ? sentence(a.error.message) : "Undone");
}

// Dialogs.

function dialog(title, body, buttons, wide) {
  const d = $("dialog");
  const form = $("dialog-form");
  form.replaceChildren(el("h3", { text: title }), ...body.filter(Boolean),
    el("div", { class: "buttons" }, buttons.map(([text, fn, main]) => el("button", { type: "submit", class: main ? "primary" : "", text, onclick: () => setTimeout(fn) }))));
  d.style.minWidth = wide ? "560px" : "";
  if (!d.open) d.showModal();
}

function ask(title, text, buttons) { dialog(title, [el("p", { text })], buttons); }

window.addEventListener("DOMContentLoaded", () => {
  showApproval();
  $("search").addEventListener("input", drawSidebar);
  $("apply").addEventListener("click", () => applyHeld(null));
  $("try").addEventListener("click", () => { state.trying = true; applyHeld(null); });
  $("reset").addEventListener("click", () => { forget(); draw(state.latest || state.shown); });
  $("changes").addEventListener("click", () => changes().catch((e) => toast(sentence(e.message))));
  window.addEventListener("beforeunload", (ev) => { if (changed()) ev.preventDefault(); });
  loadAreas();
});
