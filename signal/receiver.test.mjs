import { test } from "node:test";
import assert from "node:assert/strict";
import { runInNewContext } from "node:vm";
import { RECEIVER_HTML } from "./src/receiver.ts";

// 运行实际的内嵌脚本，用内存通道代替 WebRTC，用点击次数记录下载请求。
function receiver() {
  const receipts = [];
  let downloads = 0, ws, pc;
  const element = () => ({
    style: {}, remove() {}, appendChild() {}, click() { downloads++; },
  });
  const dc = {
    send(data) { receipts.push(JSON.parse(data)); },
    close() { this.onclose(); },
  };
  const script = RECEIVER_HTML.split("<script>")[1].split("</script>")[0];
  runInNewContext(script, {
    URL, Blob, setTimeout() {},
    document: { body: element(), createElement: element, getElementById: element },
    location: new URL("https://example.test/r?code=abc123"),
    WebSocket: class { constructor() { ws = this; } },
    RTCPeerConnection: class {
      constructor() { pc = this; }
      setRemoteDescription() { return new Promise(() => {}); }
    },
  });
  ws.onmessage({ data: '{"type":"offer"}' });
  pc.ondatachannel({ channel: dc });
  dc.onopen();
  return {
    send(frame) {
      dc.onmessage({ data: typeof frame === "number" ? new ArrayBuffer(4 + frame) : JSON.stringify(frame) });
    },
    receipts, downloads: () => downloads,
  };
}

const manifest = { type: "manifest", items: [{ path: "a.txt", size: 2 }] };
const done = { type: "done", total: 2, ack: true };

test("下载并确认完整文件", () => {
  const r = receiver();
  [manifest, 2, done].forEach(r.send);
  assert.equal(r.downloads(), 1);
  assert.deepEqual(r.receipts, [{ type: "received", total: 2 }]);
});

test("缺块、超长、清单重复或总数不符时不触发下载和确认", () => {
  for (const frames of [[manifest, 1, done], [manifest, 3, done], [manifest, manifest, 2, done],
    [manifest, 2, { ...done, total: 3 }], [done]]) {
    const r = receiver();
    frames.forEach(r.send);
    assert.equal(r.downloads(), 0);
    assert.deepEqual(r.receipts, []);
  }
});

test("纯文本回执和旧版发送端兼容", () => {
  const r = receiver();
  [{ type: "text", text: "hello" }, { type: "manifest", items: [] }, { ...done, total: 0 }].forEach(r.send);
  assert.equal(r.downloads(), 0);
  assert.deepEqual(r.receipts, [{ type: "received", total: 0 }]);
  const legacy = receiver();
  [manifest, 2, { type: "done", total: 2 }].forEach(legacy.send);
  assert.equal(legacy.downloads(), 1);
  assert.deepEqual(legacy.receipts, []);
});
