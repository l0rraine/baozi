# Baozi 跨网互传的信令服务

一个 Cloudflare Worker + Durable Object。它做两件事：把两端的连接信息
（`sdp` + `ice candidates`）互相转发一次；以及在两端配对成功后，用自建
coturn 的共享密钥签发短期 TURN 凭证。WebRTC 会优先直连，直连打不通时自动
改走中继（DTLS 端到端加密），**Worker 始终看不到文件内容**。

## 为什么需要它

两台机器都躲在 NAT 后面，彼此不知道对方在公网的地址，也没法主动敲门。
所以需要一个双方都够得着的公共点，交换一次"名片"。这就是信令。

遇到对称 NAT 或公司/校园网防火墙时，打洞本身就不成立，需要中继兜底。
此时 `/ice` 给房间里的两端发 coturn 的 TURN REST 临时凭证，数据经自建
coturn 转发，但不经过这个 Worker、也不落盘。TURN 不依赖 Cloudflare
Realtime，不需要为它买套餐或绑卡；只需要一台有公网 IP 的服务器。

## 免费额度够不够

- Durable Objects：免费计划可用（仅 SQLite 后端），每天 10 万请求、13,000 GB-s
- 一次传文件：`/health` 1 次 + 两条 WebSocket（存活几秒）+ 中转几条 JSON
- 结论：日常使用连 1% 都用不到

STUN 还保留 Cloudflare 的 `stun.cloudflare.com:3478` 作为兜底，免费且不限量；
TURN 用自建 coturn，没有按 GB 计的第三方 TURN 费用，只有服务器本身的费用。

## 部署

### 1. 自建 coturn

`turnserver.conf` 的关键配置（共享密钥要和后面的 `TURN_SHARED_SECRET` 一致）：

```ini
listening-ip=<服务器私网 IP>
relay-ip=<服务器私网 IP>
external-ip=<服务器公网 IP>/<服务器私网 IP>
listening-port=3478
tls-listening-port=5349
min-port=49160
max-port=49260
use-auth-secret
static-auth-secret=<共享密钥>
realm=baozi-turn
server-name=baozi-turn
cert=/etc/coturn/tls/fullchain.pem
pkey=/etc/coturn/tls/privkey.pem
fingerprint
no-cli
no-multicast-peers
no-loopback-peers
no-tcp-relay
stale-nonce=600
total-quota=100
user-quota=12
```

- **云安全组要放行**：TCP/UDP `3478`、TCP `5349`、UDP `49160-49260`。
  `external-ip=公网/私网` 对这种「公网 IP 是 NAT 映射到私网」的云主机是必须的；
  漏了它，中继地址会下发私网 IP，客户端能拿到凭证却连不上。
- 自建时用 `use-auth-secret` / `static-auth-secret`，**不要同时加 `lt-cred-mech`**；
  前者就是 TURN REST 短期凭证模式。
- 5349 需要可信证书：可以用域名证书，也可以给公网 IP 申请 Let's Encrypt 的
  短期 IP 证书（`shortlived` profile，约 6.7 天有效，必须自动续期并 reload coturn）。
  acme.sh 可用 `--cert-profile shortlived --days 5 -d <公网IP>` 签发，然后用
  `--install-cert ... --reloadcmd 'systemctl restart coturn'` 注册续期后的重载。
- 可把 `denied-peer-ip` 配成私网和回环段，避免中继被用来访问服务器内网。

### 2. 信令 Worker

```powershell
cd D:\work\baozi\signal
npm install
npx wrangler login      # 打开浏览器，用你的 Cloudflare 账号授权
npx wrangler secret put TURN_SHARED_SECRET   # 填 coturn 的 static-auth-secret
npx wrangler deploy
```

`TURN_HOST` 写在 `wrangler.toml` 的 `[vars]` 里（公网 IP 或域名，不带 scheme
和端口）。不配 `TURN_HOST` / `TURN_SHARED_SECRET` 也能部署：`/ice` 只返回
STUN，客户端照常尝试直连，只是对称 NAT 下会明确提示没有可用的中继。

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
| GET | `/ice?code=<6位>&role=sender\|receiver` | 取 ICE 配置；配了 TURN 时含本次连接的短期 TURN 凭证 |

## `/ice` 与 TURN 兜底

- 只有同一个短码房间里 `sender` 和 `receiver` **都在线**、且请求的 `role`
  当前确实有一条 WebSocket 时才签发。没凑齐返回 `403 {"error":"room_not_ready"}`，
  短码或角色非法返回 400。这能挡住不带房间的随手调用；但短码本身是能力凭证，
  公开部署仍建议给 coturn 设配额，留意服务器流量。
- 配了 `TURN_HOST` / `TURN_SHARED_SECRET` 时，Worker 自己按 coturn 的 TURN REST
  算法生成凭证（不再调用任何外部 TURN 服务商）：
  `username = <过期 Unix 秒>:<随机 UUID>`，
  `credential = base64(HMAC-SHA1(sharedSecret, username))`。
  TTL 86400 秒；每次申请的 UUID 不同。
- 返回的 ICE 配置同时带 STUN 和 TURN：UDP 3478、TCP 3478、TLS 5349。
  `relay: true` 只表示有 TURN 配置；客户端仍按 ICE 规则**直连优先**。
- 没配时返回 `200 {"iceServers":[STUN],"relay":false}`，不返回 TURN。
- 所有 `/ice` 响应都带 `Cache-Control: no-store`。共享密钥只在 Worker 和 coturn
  配置里，不会出现在响应里。短期凭证过期后无法再申请新的分配。

`iceServers` 形状与浏览器的 `RTCPeerConnection({ iceServers })` 一致：

```json
{
  "iceServers": [
    { "urls": ["stun:turn.example.com:3478", "stun:stun.cloudflare.com:3478"] },
    {
      "urls": [
        "turn:turn.example.com:3478?transport=udp",
        "turn:turn.example.com:3478?transport=tcp",
        "turns:turn.example.com:5349?transport=tcp"
      ],
      "username": "1790000000:xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx",
      "credential": "base64-hmac-sha1"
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
