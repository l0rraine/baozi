import { test } from "node:test";
import assert from "node:assert/strict";
import worker, { Room } from "./src/index.ts";

const TURN_ENV = {
  ROOM: null,
  TURN_KEY_ID: "test-key",
  TURN_KEY_API_TOKEN: "test-secret",
};

async function withUpstream(handler, run) {
  const original = globalThis.fetch;
  const calls = [];
  globalThis.fetch = async (url, init) => {
    calls.push({ url: String(url), init });
    return handler(String(url), init, calls);
  };
  try {
    return await run(calls);
  } finally {
    globalThis.fetch = original;
  }
}

function roomWith(env, roles) {
  const room = new Room({}, env);
  for (const role of roles) room.sockets.set(role, {});
  return room;
}

function iceRequest(role = "sender", code = "abc123") {
  return new Request(`https://signal.example/ice?code=${code}&role=${role}`);
}

test("给房间里的两端签发短期 TURN 凭证，并裁掉 Cloudflare 的多余字段", async () => {
  const upstream = {
    iceServers: [
      { urls: ["stun:stun.cloudflare.com:3478", "stun:stun.cloudflare.com:443"] },
      {
        urls: [
          "turn:turn.cloudflare.com:3478?transport=udp",
          "turn:turn.cloudflare.com:3478?transport=tcp",
          "turns:turn.cloudflare.com:5349?transport=tcp",
        ],
        username: "temp-user",
        credential: "temp-pass",
        ignored: "must not leak",
      },
    ],
    secret: "must not leak",
  };
  await withUpstream(async () => new Response(JSON.stringify(upstream), {
    status: 201,
    headers: { "content-type": "application/json" },
  }), async (calls) => {
    const room = roomWith(TURN_ENV, ["sender", "receiver"]);
    const resp = await room.fetch(iceRequest("sender"));
    assert.equal(resp.status, 200);
    assert.equal(resp.headers.get("cache-control"), "no-store");
    const body = await resp.json();
    assert.equal(body.relay, true);
    assert.deepEqual(body.iceServers, upstream.iceServers.map((s) => ({
      urls: s.urls,
      ...(s.username ? { username: s.username, credential: s.credential } : {}),
    })));
    assert.equal("ignored" in body.iceServers[1], false);
    assert.equal("secret" in body, false);

    assert.equal(calls.length, 1);
    assert.equal(calls[0].url,
      "https://rtc.live.cloudflare.com/v1/turn/keys/test-key/credentials/generate-ice-servers");
    assert.equal(calls[0].init.method, "POST");
    assert.equal(calls[0].init.headers.Authorization, "Bearer test-secret");
    assert.deepEqual(JSON.parse(calls[0].init.body), { ttl: 86400 });
  });
});

test("没配 TURN 密钥时只发 STUN，不调用 Cloudflare；房间没凑齐不签凭证", async () => {
  let called = 0;
  await withUpstream(async () => {
    called++;
    return new Response("should not be called", { status: 500 });
  }, async () => {
    const noTurn = await roomWith({ ROOM: null }, ["sender", "receiver"]).fetch(iceRequest());
    assert.equal(noTurn.status, 200);
    const body = await noTurn.json();
    assert.equal(body.relay, false);
    assert.equal(body.iceServers[0].urls[0], "stun:stun.cloudflare.com:3478");
    assert.equal(called, 0);

    const alone = await roomWith(TURN_ENV, ["sender"]).fetch(iceRequest("sender"));
    assert.equal(alone.status, 403);
    assert.equal((await alone.json()).error, "room_not_ready");
    const wrongRole = await roomWith(TURN_ENV, ["sender", "receiver"]).fetch(iceRequest("browser"));
    assert.equal(wrongRole.status, 400);
    assert.equal(called, 0);
  });
});

test("Cloudflare 凭证接口失败或响应缺字段时返回 502，不泄漏上游内容", async () => {
  await withUpstream(async () => new Response("internal secret detail", { status: 500 }), async () => {
    const resp = await roomWith(TURN_ENV, ["sender", "receiver"]).fetch(iceRequest());
    assert.equal(resp.status, 502);
    const text = await resp.text();
    assert.equal(text.includes("internal secret"), false);
    assert.equal(text.includes("test-secret"), false);
    assert.deepEqual(JSON.parse(text), { error: "turn_credentials_unavailable" });
  });
  await withUpstream(async () => new Response(JSON.stringify({
    iceServers: [{ urls: ["turn:turn.cloudflare.com:3478"], username: "u" }],
  }), { status: 201 }), async () => {
    const resp = await roomWith(TURN_ENV, ["sender", "receiver"]).fetch(iceRequest());
    assert.equal(resp.status, 502);
    assert.equal((await resp.json()).error, "turn_credentials_unavailable");
  });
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
  const ok = await worker.fetch(new Request("https://signal.example/ice?code=ABC123&role=sender"), env);
  assert.equal(ok.status, 200);
  assert.deepEqual(seen, ["id:abc123", "get:room:abc123", "do:/ice"]);

  seen.length = 0;
  assert.equal((await worker.fetch(new Request("https://signal.example/ice?code=bad&role=sender"), env)).status, 400);
  assert.equal((await worker.fetch(new Request("https://signal.example/ice?code=abc123&role=spy"), env)).status, 400);
  assert.deepEqual(seen, []);
});

test("接收页已经用上 /ice，旧的“中继还没做”提示没了", async () => {
  const html = await (await worker.fetch(new Request("https://signal.example/r?code=abc123"), { ROOM: null })).text();
  assert.match(html, /\/ice\?code=/);
  assert.equal(html.includes("中继（还没做）"), false);
});
