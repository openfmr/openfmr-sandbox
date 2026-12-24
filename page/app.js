"use strict";
const $ = (id) => document.getElementById(id);
let space = null;

const examples = [
  ["All patients", "GET", "Patient"],
  ["Patient by name", "GET", "Patient?name=rai"],
  ["Low haemoglobin", "GET", "Observation?code=718-7&value-quantity=lt12"],
  ["High blood pressure", "GET", "Observation?component-code-value-quantity=8480-6$gt140"],
  ["By the patient’s name", "GET", "Observation?patient.name=thapa"],
  ["Add a patient", "POST", "Patient", { resourceType: "Patient", name: [{ family: "Example", given: ["New"] }], gender: "other" }],
  ["A mistake", "POST", "Patient", { resourceType: "Patient", birthDate: "yesterday" }],
  ["What it can do", "GET", "metadata"],
];

function show(s) {
  space = s;
  $("space").hidden = !s;
  $("create").textContent = s ? "Get another space" : "Get my space";
  if (!s) return;
  $("fhir").value = s.fhir;
  $("token").value = s.token;
  $("ends").dateTime = s.ends;
  $("ends").textContent = new Date(s.ends).toLocaleString();
}

function fill(method, path, body) {
  $("method").value = method;
  $("path").value = path;
  $("body").value = body ? JSON.stringify(body, null, 2) : "";
  needsBody();
}

function needsBody() {
  $("content").hidden = !["POST", "PUT"].includes($("method").value);
}

$("create").addEventListener("click", async () => {
  $("create").disabled = true;
  $("status").textContent = "Making your space…";
  try {
    const r = await fetch("/sandbox/spaces", { method: "POST" });
    const s = await r.json();
    if (!r.ok) throw new Error(s.error);
    try { sessionStorage.setItem("space", JSON.stringify(s)); } catch { /* only for reloading the page */ }
    show(s);
    $("status").textContent = "Your space is ready.";
  } catch (e) {
    $("status").textContent = e.message || "The sandbox can’t be reached. Please try again.";
  }
  $("create").disabled = false;
});

$("method").addEventListener("change", needsBody);

$("form").addEventListener("submit", async (event) => {
  event.preventDefault();
  const method = $("method").value;
  const options = { method, headers: { Authorization: "Bearer " + space.token } };
  if (!$("content").hidden) {
    options.headers["Content-Type"] = "application/fhir+json";
    options.body = $("body").value;
  }
  $("send").disabled = true;
  $("result").textContent = "Sending…";
  $("answer").textContent = "";
  const began = performance.now();
  try {
    const r = await fetch(space.fhir + "/" + $("path").value.replace(/^\/+/, ""), options);
    const text = await r.text();
    $("result").textContent = `${r.status} in ${Math.round(performance.now() - began)} ms`;
    try { $("answer").textContent = JSON.stringify(JSON.parse(text), null, 2); } catch { $("answer").textContent = text; }
  } catch {
    $("result").textContent = "The request did not get through. Please try again.";
  }
  $("send").disabled = false;
});

for (const button of document.querySelectorAll("[data-copy]")) {
  button.addEventListener("click", async () => {
    const field = $(button.dataset.copy);
    try {
      await navigator.clipboard.writeText(field.value);
      button.textContent = "Copied";
      setTimeout(() => { button.textContent = "Copy"; }, 1500);
    } catch { field.select(); }
  });
}
for (const [name, ...request] of examples) {
  const button = document.createElement("button");
  button.type = "button";
  button.textContent = name;
  button.addEventListener("click", () => fill(...request));
  $("examples").append(button);
}
needsBody();
try {
  const saved = JSON.parse(sessionStorage.getItem("space"));
  if (saved && new Date(saved.ends) > new Date()) show(saved);
} catch { /* no saved space */ }
