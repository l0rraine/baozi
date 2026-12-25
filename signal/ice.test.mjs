import { test } from "node:test";
import assert from "node:assert/strict";
import { createHmac } from "node:crypto";
import worker, { Room, turnCredential } from "./src/index.ts";

const TURN_ENV = {
  ROOM: null,
  TURN_HOST: "turn.example.test",
  TURN_SHARED_SECRET: "test-shared-secret",
};

function roomWith(env, roles) {
  const room = new Room({}, env);
  for (const role of roles) room.sockets.set(role, {});
  return room;
}

function iceRequest(role = "sender", code = "abc234") {
  return new Request(`https://signal.example/ice?code=${code}&role=${role}`);
}

test("TURN REST 凭证算法与 coturn 一致：过期时间:随机用户 + HMAC-SHA1", async () => {
  const got = await turnCredential("secret", "user-1", 1700000000);
  assert.equal(got.username, "1700000000:user-1");
  assert.equal(got.credential, createHmac("sha1", "secret").update(got.username).digest("base64"));
});

test("给房间签发自建 coturn 的 24h 临时凭证，响应不带共享密钥", async () => {
  const before = Math.floor(Date.now() / 1000);
  const resp = await roomWith(TURN_ENV, ["sender", "receiver"]).fetch(iceRequest("sender"));
  assert.equal(resp.status, 200);
  assert.equal(resp.headers.get("cache-control"), "no-store");
  const body = await resp.json();
  assert.equal(body.relay, true);
  assert.equal(JSON.stringify(body).includes(TURN_ENV.TURN_SHARED_SECRET), false);

  assert.deepEqual(body.iceServers[0].urls, [
    "stun:turn.example.test:3478",
    "stun:stun.cloudflare.com:3478",
    "stun:stun.cloudflare.com:443",
  ]);
  const turn = body.iceServers[1];
  assert.deepEqual(turn.urls, [
    "turn:turn.example.test:3478?transport=udp",
    "turn:turn.example.test:3478?transport=tcp",
    "turns:turn.example.test:5349?transport=tcp",
  ]);
  const [expiryText, user] = turn.username.split(":");
  const expiry = Number(expiryText);
  assert.ok(Number.isInteger(expiry));
  assert.ok(expiry >= before + 86400 - 5 && expiry <= before + 86400 + 5, `expiry=${expiry}`);
  assert.match(user, /^[0-9a-f-]{36}$/i);
  assert.equal(turn.credential, createHmac("sha1", TURN_ENV.TURN_SHARED_SECRET).update(turn.username).digest("base64"));

  const second = await (await roomWith(TURN_ENV, ["sender", "receiver"]).fetch(iceRequest("sender"))).json();
  assert.notEqual(second.iceServers[1].username, turn.username, "每次申请应有不同的随机用户名");
});

test("没配 TURN_HOST 或 TURN_SHARED_SECRET 时只发 STUN，不发 TURN", async () => {
  for (const env of [{ ROOM: null }, { ROOM: null, TURN_HOST: "turn.example.test" }, { ROOM: null, TURN_SHARED_SECRET: "x" }]) {
    const resp = await roomWith(env, ["sender", "receiver"]).fetch(iceRequest());
    assert.equal(resp.status, 200);
    const body = await resp.json();
    assert.equal(body.relay, false);
    assert.equal(body.iceServers.length, 1);
    assert.equal(body.iceServers[0].username, undefined);
    assert.equal(body.iceServers[0].urls.some((u) => /^turns?:/i.test(u)), false);
  }
});

test("房间没凑齐或角色不对不签凭证", async () => {
  const alone = await roomWith(TURN_ENV, ["sender"]).fetch(iceRequest("sender"));
  assert.equal(alone.status, 403);
  assert.equal((await alone.json()).error, "room_not_ready");

  const wrongRole = await roomWith(TURN_ENV, ["sender", "receiver"]).fetch(iceRequest("browser"));
  assert.equal(wrongRole.status, 400);
  assert.equal((await wrongRole.json()).error, "bad_role");

  const missingSocket = await roomWith(TURN_ENV, ["sender", "someone"]).fetch(iceRequest("receiver"));
  assert.equal(missingSocket.status, 403);
  assert.equal((await missingSocket.json()).error, "room_not_ready");
});

test("主 Worker 只把合法短码和角色的 /ice 转给对应房间", async () => {
  const seen = [];
  const env = {
    ROOM: {
      idFromName(code) { seen.push("id:" + code); return "room:" + code; },
      get(id) {
        seen.push("get:" + id);
        return { fetch(req) { seen.push("do:" + new URL(req.url).pathname); return Response.json({ ok: true }); } };
      },
    },
  };
  const ok = await worker.fetch(new Request("https://signal.example/ice?code=ABC234&role=sender"), env);
  assert.equal(ok.status, 200);
  assert.deepEqual(seen, ["id:abc234", "get:room:abc234", "do:/ice"]);

  seen.length = 0;
  assert.equal((await worker.fetch(new Request("https://signal.example/ice?code=bad&role=sender"), env)).status, 400);
  assert.equal((await worker.fetch(new Request("https://signal.example/ice?code=abc234&role=spy"), env)).status, 400);
  assert.equal((await worker.fetch(new Request("https://signal.example/ice?code=abc234&role=sender", { method: "POST" }), env)).status, 405);
  assert.deepEqual(seen, []);
});

test("接收页已经用上 /ice，旧的“中继还没做”提示没了", async () => {
  const html = await (await worker.fetch(new Request("https://signal.example/r?code=abc234"), { ROOM: null })).text();
  assert.match(html, /\/ice\?code=/);
  assert.equal(html.includes("中继（还没做）"), false);
});
