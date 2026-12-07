// Generates a Chrome-written localStorage LevelDB in the shape long-used
// profiles reach: across several Chrome runs, bulk writes to many origins
// force memtable flushes and table compactions while later writes are still
// only in the log, and Chrome reuses that log after each restart.
//
// local-storage-reused-log.tgz was made with Chrome 158 on macOS:
//   mkdir -p /tmp/site && echo '<!doctype html><meta charset="utf-8">' > /tmp/site/index.html
//   python3 -m http.server 8765 --bind 127.0.0.1 --directory /tmp/site &
//   node gen-local-storage.mjs "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" /tmp/prof 3
//   tar -C "/tmp/prof/Default/Local Storage/leveldb" -czf local-storage-reused-log.tgz \
//     --exclude LOCK --exclude 'LOG*' .
// It holds only the test origins written here. Check that the old reader fails
// on a new fixture before replacing this one: Chrome only reuses its log with
// lower sequence numbers after a compaction, so a smaller run may not reach it.
import { spawn } from "node:child_process";
const [chrome, profile, runs] = process.argv.slice(2);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
function cdp(url) {
  const ws = new WebSocket(url);
  let id = 0;
  const pending = new Map();
  ws.onmessage = (m) => {
    const d = JSON.parse(m.data);
    if (pending.has(d.id)) { pending.get(d.id)(d); pending.delete(d.id); }
  };
  const ready = new Promise((r) => (ws.onopen = r));
  return async (method, params = {}) => {
    await ready;
    const n = ++id;
    ws.send(JSON.stringify({ id: n, method, params }));
    const reply = await new Promise((r) => pending.set(n, r));
    if (reply.error || reply.result?.exceptionDetails) throw new Error(JSON.stringify(reply).slice(0, 300));
    return reply;
  };
}
async function run(i) {
  const proc = spawn(chrome, ["--headless=new", `--user-data-dir=${profile}`, "--no-first-run", "--disable-sync",
    "--host-resolver-rules=MAP *.test 127.0.0.1:8765", "--remote-debugging-port=9333", "about:blank"], { stdio: "ignore" });
  let targets;
  for (let t = 0; t < 50 && !targets; t++) {
    try { targets = await (await fetch("http://127.0.0.1:9333/json")).json(); } catch { await sleep(200); }
  }
  const version = await (await fetch("http://127.0.0.1:9333/json/version")).json();
  const page = cdp(targets.find((t) => t.type === "page").webSocketDebuggerUrl);
  const write = async (origin, expr) => {
    await page("Page.navigate", { url: `http://${origin}.test:8765/` });
    await sleep(500);
    await page("Runtime.evaluate", { expression: expr });
  };
  for (let o = 0; o < 12; o++) {
    await write(`bulk-${i}-${o}`, `(() => { for (let k = 0; k < 16; k++) localStorage.setItem("k" + k, "x".repeat(15000) + k + "-${o}"); })()`);
  }
  await write("app", `localStorage.setItem("phase", "${i}"); localStorage.setItem("written-in-run-${i}", "value-${i}"); localStorage.setItem("unicode", "café ✓ ${i}")`);
  await sleep(8000);
  await cdp(version.webSocketDebuggerUrl)("Browser.close").catch(() => {});
  await new Promise((r) => proc.on("exit", r));
}
for (let i = 1; i <= Number(runs); i++) await run(i);
process.exit(0);
