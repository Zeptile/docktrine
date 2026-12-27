// The page of api.example.com: what it sends trips the rule set in the ways
// real apps do. It has no idea there's a firewall.
const api = "http://api.example.com";
const said = document.querySelector("#said");
let booking = "3f2a9c1e-77b0";

async function call(method, path, body, type = "application/json") {
  said.textContent = "";
  let answer = "failed";
  try {
    const r = await fetch(api + path, {
      method,
      credentials: "include",
      headers: body === undefined ? {} : { "Content-Type": type },
      body: body === undefined || typeof body === "string" ? body : JSON.stringify(body),
    });
    answer = r.ok ? "done" : "failed";
    if (r.ok) return await r.json();
  } catch {
    // A refused request has no CORS headers: the page only sees it fail
  } finally {
    said.textContent = answer;
  }
}

const on = (id, event, f) =>
  document.querySelector(id).addEventListener(event, (e) => (e.preventDefault(), f(e.target)));

on("#search", "submit", (f) => call("GET", "/api/search?q=" + encodeURIComponent(f.q.value)));
on("#profile", "submit", (f) => call("PUT", "/api/profile", { name: f.name.value }));
on("#review", "submit", () => call("POST", "/api/reviews", { html: document.querySelector("#editor").innerHTML }));
on("#support", "submit", (f) =>
  call("POST", "/api/support", new URLSearchParams(new FormData(f)).toString(), "application/x-www-form-urlencoded"));
on("#file", "change", async (f) => call("POST", "/api/import", await f.files[0].text(), "application/x-ndjson"));
on("#book", "click", async () => {
  const b = await call("POST", "/api/bookings", { sessionId: "c1a9", seat: 4 });
  if (b) booking = b.id;
});
on("#move", "click", () => call("PATCH", "/api/bookings/" + booking, { seat: 5 }));
on("#cancel", "click", () => call("DELETE", "/api/bookings/" + booking));

// Counts visits, as analytics do: a beacon's text needs no CORS preflight
navigator.sendBeacon(api + "/api/track", JSON.stringify({ event: "view", page: "classes" }));

for (const path of ["/api/classes", "/api/classes/c1a9", "/api/search?q=yoga"]) {
  call("GET", path).then((c) => {
    if (Array.isArray(c)) document.querySelector("#classes").textContent = c.map((x) => x.name).join();
  });
}
