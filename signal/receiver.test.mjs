import { test } from "node:test";
import assert from "node:assert/strict";
import { runInNewContext } from "node:vm";
import { RECEIVER_HTML } from "./src/receiver.ts";

const tick = () => new Promise((resolve) => setImmediate(resolve));

// 运行实际的内嵌脚本，用内存通道代替 WebRTC，用点击次数记录下载请求。
// 页面现在先向 /ice 取 ICE 配置（含短期 TURN 凭证），所以 helper 是异步的。
async function receiver({ iceServers, fetchError, stats, open = true } = {}) {
  const receipts = [];
  const fetches = [];
  const pcs = [];
  const elements = {};
  let downloads = 0, ws, pc;
  const element = (id) => (elements[id] ||= {
    style: {}, textContent: "", hidden: false, value: "",
    remove() {}, appendChild() {}, click() { downloads++; },
  });
  const dc = {
    send(data) { receipts.push(JSON.parse(data)); },
    close() { this.onclose(); },
  };
  const script = RECEIVER_HTML.split("<script>")[1].split("</script>")[0];
  runInNewContext(script, {
    URL, Blob, setTimeout() {},
    document: { body: element("body"), createElement: element, getElementById: element },
    location: new URL("https://example.test/r?code=abc123"),
    fetch(url) {
      fetches.push(String(url));
      if (fetchError) return Promise.reject(new Error(fetchError));
      return Promise.resolve({
        ok: true, status: 200,
        json: () => Promise.resolve(iceServers || { iceServers: [{ urls: ["stun:stun.cloudflare.com:3478"] }] }),
      });
    },
    WebSocket: class { constructor() { ws = this; } send() {} },
    RTCPeerConnection: class {
      constructor(config) {
        pc = this; this.config = config; pcs.push(this);
        this.iceGatheringState = "complete";
      }
      setRemoteDescription() { return new Promise(() => {}); }
      getStats() { return Promise.resolve(stats || new Map()); }
    },
  });

  ws.onmessage({ data: '{"type":"offer","sdp":"v=0"}' });
  await tick();
  if (pc) pc.ondatachannel({ channel: dc });
  if (open && dc.onopen) dc.onopen();
  await tick();
  return {
    send(frame) {
      dc.onmessage({ data: typeof frame === "number" ? new ArrayBuffer(4 + frame) : JSON.stringify(frame) });
    },
    close() { if (dc.onclose) dc.onclose(); },
    receipts, downloads: () => downloads, fetches, pcs, elements,
  };
}

const manifest = { type: "manifest", items: [{ path: "a.txt", size: 2 }] };
const done = { type: "done", total: 2, ack: true };

test("下载并确认完整文件", async () => {
  const r = await receiver();
  [manifest, 2, done].forEach(r.send);
  assert.equal(r.downloads(), 1);
  assert.deepEqual(r.receipts, [{ type: "received", total: 2 }]);
});

test("缺块、超长、清单重复或总数不符时不触发下载和确认", async () => {
  for (const frames of [[manifest, 1, done], [manifest, 3, done], [manifest, manifest, 2, done],
    [manifest, 2, { ...done, total: 3 }], [done]]) {
    const r = await receiver();
    frames.forEach(r.send);
    assert.equal(r.downloads(), 0);
    assert.deepEqual(r.receipts, []);
  }
});

test("纯文本回执和旧版发送端兼容", async () => {
  const r = await receiver();
  [{ type: "text", text: "hello" }, { type: "manifest", items: [] }, { ...done, total: 0 }].forEach(r.send);
  assert.equal(r.downloads(), 0);
  assert.deepEqual(r.receipts, [{ type: "received", total: 0 }]);
  const legacy = await receiver();
  [manifest, 2, { type: "done", total: 2 }].forEach(legacy.send);
  assert.equal(legacy.downloads(), 1);
  assert.deepEqual(legacy.receipts, []);
});

test("建连前用房间和角色取 ICE 配置，TURN 凭证原样交给 RTCPeerConnection", async () => {
  const iceServers = [
    { urls: ["stun:stun.cloudflare.com:3478"] },
    { urls: ["turn:turn.cloudflare.com:3478?transport=udp"], username: "u", credential: "p" },
  ];
  const r = await receiver({ iceServers: { iceServers } });
  assert.deepEqual(r.fetches, ["/ice?code=abc123&role=receiver"]);
  assert.equal(r.pcs.length, 1);
  assert.deepEqual(JSON.parse(JSON.stringify(r.pcs[0].config.iceServers)), iceServers);
});

test("/ice 取不到时退回公共 STUN 试直连；失败提示说明没有可用的中继", async () => {
  const r = await receiver({ fetchError: "offline", open: false });
  assert.equal(r.pcs.length, 1);
  assert.deepEqual(JSON.parse(JSON.stringify(r.pcs[0].config.iceServers)), [{ urls: "stun:stun.cloudflare.com:3478" }]);
  r.pcs[0].connectionState = "failed";
  r.pcs[0].onconnectionstatechange();
  assert.equal(r.elements.stateText.textContent, "连接失败");
  assert.match(r.elements.err.textContent, /没有可用的中继/);
});

test("配了 TURN 仍失败时，提示直连和中继都没走通", async () => {
  const r = await receiver({
    iceServers: { iceServers: [{ urls: ["turn:turn.cloudflare.com:443?transport=tcp"], username: "u", credential: "p" }] },
    fetchError: "",
    open: false,
  });
  r.pcs[0].connectionState = "failed";
  r.pcs[0].onconnectionstatechange();
  assert.match(r.elements.err.textContent, /直连和中继都没走通/);
});

function stats(pairs) {
  const rows = [];
  for (const p of pairs) {
    rows.push({ type: "candidate-pair", nominated: true, state: "succeeded", localCandidateId: "l", remoteCandidateId: "r" });
    rows.push({ type: "local-candidate", id: "l", candidateType: p[0] });
    rows.push({ type: "remote-candidate", id: "r", candidateType: p[1] });
  }
  return { forEach: (fn) => rows.forEach(fn) };
}

test("按被选中的候选对识别直连与中继，不把失败候选算进去", async () => {
  const direct = await receiver({ stats: stats([["host", "host"]]) });
  assert.equal(direct.elements.stateText.textContent, "已直连，开始接收");
  const relay = await receiver({ stats: stats([["relay", "host"]]) });
  assert.equal(relay.elements.stateText.textContent, "已经中继，开始接收");
});
