# Baozi 跨网互传的信令服务

一个 Cloudflare Worker + Durable Object。它做两件事：把两端的连接信息
（`sdp` + `ice candidates`）互相转发一次；以及在两端配对成功后，为它们
签发短期 TURN 凭证。WebRTC 会优先直连，直连打不通时自动改走中继（DTLS
端到端加密），**Worker 始终看不到文件内容**。

## 为什么需要它

两台机器都躲在 NAT 后面，彼此不知道对方在公网的地址，也没法主动敲门。
所以需要一个双方都够得着的公共点，交换一次"名片"。这就是信令。

遇到对称 NAT 或公司/校园网防火墙时，打洞本身就不成立，需要中继兜底。
此时 `/ice` 给房间里的两端发 Cloudflare Realtime TURN 的短期凭证，数据经
Cloudflare 的 TURN 服务器转发，但不经过这个 Worker、也不落盘。

## 免费额度够不够

- Durable Objects：免费计划可用（仅 SQLite 后端），每天 10 万请求、13,000 GB-s
- 一次传文件：`/health` 1 次 + 两条 WebSocket（存活几秒）+ 中转几条 JSON
- 结论：日常使用连 1% 都用不到

STUN 用的是 Cloudflare 的 `stun.cloudflare.com:3478`，免费且不限量；
打不通时的 TURN 兜底走 Cloudflare Realtime TURN（免费额度以 Cloudflare
官网为准），需要在账号里创建 TURN key 并配到 Worker 后才启用。

## 部署

```powershell
cd D:\work\baozi\signal
npm install
npx wrangler login      # 打开浏览器，用你的 Cloudflare 账号授权
# 在 Cloudflare Dashboard → Realtime → TURN Server 创建一个 TURN key，
# 或跑 `npx cf realtime turn keys create --name baozi-signal`，记下 uid 和 secret。
npx wrangler secret put TURN_KEY_ID
npx wrangler secret put TURN_KEY_API_TOKEN   # 填 TURN key 的 secret（k1...），不是 Cloudflare API token
npx wrangler deploy
```

不配这两个 secret 也能部署：`/ice` 只返回 STUN，客户端仍照常尝试直连，
只是对称 NAT 的情况下会明确提示没有可用的中继。配好之后无需改客户端。

部署成功后会打印一个地址，形如：

```
https://baozi-signal.<你的子域>.workers.dev
```

把这个地址填进 Baozi 的互传设置（跨网那一栏），或者写进 `config.json`：

```json
{ "share": { "signal": "https://baozi-signal.xxx.workers.dev" } }
```

## 接口

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/health` | 连通性探测，返回 `{"ok":true}` |
| WS | `/ws?code=<6位>&role=sender\|receiver` | 进房间；同码的 sender 与 receiver 配成一对 |
| GET | `/ice?code=<6位>&role=sender\|receiver` | 取 ICE 配置；有 TURN key 时含本次连接的短期 TURN 凭证 |

## `/ice` 与 TURN 兜底

- 只有同一个短码房间里 `sender` 和 `receiver` **都在线**、且请求的 `role`
  当前确实有一条 WebSocket 时才签发。没凑齐返回 `403 {"error":"room_not_ready"}`，
  短码或角色非法返回 400。这能挡住不带房间的随手调用；但短码本身是能力凭证，
  公开部署仍应设置 Cloudflare 用量告警，留意 TURN 额度。
- 配了 `TURN_KEY_ID` / `TURN_KEY_API_TOKEN` 时，Worker 调 Cloudflare 的
  `generate-ice-servers`（TTL 86400 秒），只把清理过的 `iceServers` 和
  `relay: true` 交给客户端；两组 URL 同时含 STUN 和 TURN（UDP、TCP、TLS 443 等）。
- 没配时返回 `200 {"iceServers":[STUN],"relay":false}`，不调用 Cloudflare。
- Cloudflare 凭证接口失败或返回缺字段时返回
  `502 {"error":"turn_credentials_unavailable"}`；客户端会退回仅直连，不拦着
  原本能打洞成功的连接。
- 所有 `/ice` 响应都带 `Cache-Control: no-store`。TURN key ID 与 secret 只在
  Worker 里，不会出现在响应里。短期凭证过期后自动失效。

`iceServers` 形状与浏览器的 `RTCPeerConnection({ iceServers })` 一致：

```json
{
  "iceServers": [
    { "urls": ["stun:stun.cloudflare.com:3478", "stun:stun.cloudflare.com:443"] },
    {
      "urls": ["turn:turn.cloudflare.com:3478?transport=udp", "turns:turn.cloudflare.com:5349?transport=tcp"],
      "username": "short-lived-user",
      "credential": "short-lived-password"
    }
  ],
  "relay": true
}
```

消息是纯转发：Baozi 发了什么，对端就收到什么。服务自己只发两种控制消息：

```json
{"type":"peer_joined"}
{"type":"peer_left"}
```

`peer_joined` 有个方向性陷阱，客户端和服务端各担一半：

- 有人进房间 → 服务端通知**已经在房间里**的连接（它才知道对端来了）；
- 后进的那一方永远"看不见"屋里的人，所以客户端连上后立刻发一条
  `{"type":"hello"}`，服务端收到后若房间里有对端、且它还没被告知，就补一条
  `peer_joined` 回去。少了这一声，`接收方先连、发送方后连` 时两边会一起干等。

同一个 `role` 再连一次会**顶掉**旧连接（旧连接以 4000 关闭）。重试必须能进来，
否则一条死在半路的连接会把这个角色永久占住。

## 安全边界

- 短码是 6 位 `0-9a-z`（约 22 亿种），房间 10 分钟内没人来就作废
- 服务不存储任何内容，也不看 SDP 里写了什么
- 真正的身份校验在 WebRTC 的 DTLS 指纹里：SDP 里带的证书指纹对不上，握手就失败
- `/ice` 只在两端都在房间里时签发短期 TURN 凭证；持有短码仍可进房间，因此短码本身是能力凭证

## 测试

```powershell
cd D:\work\baozi\signal
npm test
```
