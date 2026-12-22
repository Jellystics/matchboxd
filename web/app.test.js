// Tests of the frontend on a minimal DOM stub. Run with: node --test web/app.test.js
"use strict";

const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const SOURCE = fs.readFileSync(path.join(__dirname, "app.js"), "utf8");

function element() {
  const classes = new Set();
  const handlers = {};
  return {
    value: "", textContent: "", className: "", disabled: false, children: [], dataset: {}, handlers,
    classList: {
      add: (c) => classes.add(c), remove: (c) => classes.delete(c),
      contains: (c) => classes.has(c), toggle() {},
    },
    addEventListener(name, fn) { handlers[name] = fn; },
    replaceChildren(...nodes) { this.children = nodes; },
    append(...nodes) { this.children.push(...nodes); },
    setAttribute() {}, querySelector: () => null,
  };
}

function person(side) {
  const panel = element();
  panel.dataset.side = side;
  panel.input = element();
  panel.select = element();
  panel.msg = element();
  panel.querySelector = (q) => ({ input: panel.input, select: panel.select, ".field-msg": panel.msg })[q];
  return panel;
}

// Loads app.js on the stub and returns the panels and the pending requests.
function boot() {
  const a = person("a");
  const b = person("b");
  const form = element();
  form.querySelectorAll = () => [a, b];
  const byId = { "#form": form, "#pick": element(), "#result": element(), "#backdrop": element() };
  const requests = [];
  const context = {
    document: {
      documentElement: {}, querySelector: (q) => byId[q],
      querySelectorAll: () => [], createElement: element,
    },
    navigator: { language: "en" },
    localStorage: { getItem: () => null, setItem() {} },
    Option: function Option(text, value) { this.text = text; this.value = value; },
    AbortController, setTimeout, clearTimeout, Intl, encodeURIComponent,
    fetch: (url, { signal }) => new Promise((resolve, reject) => {
      const abort = () => reject(Object.assign(new Error("aborted"), { name: "AbortError" }));
      signal.addEventListener("abort", abort);
      requests.push({ url, signal, resolve, abort });
    }),
  };
  vm.createContext(context);
  vm.runInContext(SOURCE, context);
  return { a, requests };
}

const settle = () => new Promise((resolve) => setImmediate(resolve));

async function type(panel, user) {
  panel.input.value = user;
  panel.input.handlers.change();
  await settle();
}

test("a superseded request leaves the loading state of the new one", async () => {
  const { a, requests } = boot();
  await type(a, "david");
  await type(a, "davidehrlich");
  assert.equal(requests.length, 2);
  assert.ok(a.classList.contains("loading"), "spinner removed while the new request runs");

  await type(a, "davidehrlich");
  assert.equal(requests.length, 2, "confirming the same name restarted the request");
});

test("clearing the name stops the spinner", async () => {
  const { a } = boot();
  await type(a, "david");
  await type(a, "");
  assert.ok(!a.classList.contains("loading"));
});

test("a 200 answer without JSON shows a translated message", async () => {
  const { a, requests } = boot();
  await type(a, "david");
  requests[0].resolve({ ok: true, status: 200, json: () => Promise.reject(new SyntaxError("empty")) });
  await settle();
  assert.equal(a.msg.textContent, "Unexpected error (HTTP 200).");
  assert.ok(!a.classList.contains("loading"));
});

test("a request aborted while its body is read shows no error", async () => {
  const { a, requests } = boot();
  await type(a, "david");
  let failBody;
  requests[0].resolve({ ok: true, status: 200, json: () => new Promise((_, reject) => { failBody = reject; }) });
  await settle();
  await type(a, "");
  failBody(Object.assign(new Error("aborted"), { name: "AbortError" }));
  await settle();
  assert.equal(a.msg.textContent, "");
});
