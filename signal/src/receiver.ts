// 浏览器接收页：对方不用装 Baozi，打开这个地址就能收文件。
//
// 为什么放在这儿：WebRTC 的 DataChannel 浏览器原生支持，Baozi 是发送方（它有文件、
// 也只有它能读磁盘），浏览器当接收方即可。于是"跨网传文件"对接收方是**零安装**的，
// 手机上也不用装 App——这正是局域网那条路一直在用的形态。
//
// 传输协议跟 internal/p2p/transfer.go 一模一样，改两边必须一起改：
//   1. 文本 {"type":"manifest","items":[{"path":"相对路径","size":字节}]}
//   2. 二进制 [4 字节小端文件序号][≤32KB 数据]
//   3. 文本 {"type":"done","total":字节,"ack":true}
//   4. 浏览器核对收齐后回复 received，用户仍需允许下载。
//
// 信令也是同一套：连 /ws?code=<6 位>&role=receiver，等 sender 的 offer，回 answer。
// 两边都不做 trickle——把候选收全了再塞进 SDP 一次性发过去。建连前向信令
// 服务要一份带短期 TURN 凭证的 ICE 配置，直连打不通时浏览器会自动改走中继。

export const RECEIVER_HTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Baozi 跨网接收</title>
<style>
  :root { --fg:#1a1a1a; --muted:#666; --line:#e3e6ec; --bg:#f5f6f8; --accent:#2563eb; --ok:#16a34a; --bad:#dc2626; }
  * { box-sizing:border-box; }
  body { margin:0; padding:20px; background:var(--bg); color:var(--fg);
         font:14px/1.5 "Microsoft YaHei UI","Microsoft YaHei",system-ui,-apple-system,sans-serif; }
  .wrap { max-width:640px; margin:0 auto; }
  .card { background:#fff; border:1px solid var(--line); border-radius:14px; padding:20px; }
  h1 { font-size:18px; margin:0 0 4px; }
  .sub { color:var(--muted); font-size:12px; margin-bottom:18px; }
  .code { font:600 34px/1 ui-monospace,Consolas,monospace; letter-spacing:6px; color:var(--accent); }
  .state { display:flex; align-items:center; gap:8px; margin:16px 0; font-size:13px; }
  .dot { width:8px; height:8px; border-radius:50%; background:var(--muted); flex:none; }
  .dot.ok { background:var(--ok); } .dot.bad { background:var(--bad); } .dot.wait { background:var(--accent); }
  .bar { height:8px; background:#e8ebf0; border-radius:6px; overflow:hidden; margin:8px 0; }
  .fill { height:100%; width:0; background:var(--accent); transition:width .15s linear; }
  .list { margin-top:6px; }
  .row { display:flex; justify-content:space-between; gap:12px; padding:8px 0; border-top:1px solid var(--line); font-size:13px; }
  .row span:first-child { overflow:hidden; text-overflow:ellipsis; white-space:nowrap; }
  .row span:last-child { color:var(--muted); flex:none; }
  .bytes { color:var(--muted); font-size:12px; }
  .hint { color:var(--muted); font-size:12px; margin-top:14px; }
  .err { color:var(--bad); font-size:13px; margin-top:10px; white-space:pre-wrap; }
  .savebox { margin-top:16px; }
  .savebox button { width:100%; padding:12px; font-size:15px; }
  /* 文本块：对方发来的一段话，不落盘，直接摊开给你复制 */
  .textbox { margin-top:14px; border:1px solid var(--line); border-radius:10px; overflow:hidden; }
  .texthead { display:flex; align-items:center; justify-content:space-between; gap:10px;
              padding:8px 12px; background:#f5f7fa; color:var(--muted); font-size:12px; }
  .texthead button { padding:6px 14px; font-size:12px; }
  .textbody { margin:0; padding:12px; font:13px/1.6 ui-monospace,Consolas,monospace;
              white-space:pre-wrap; word-break:break-word; max-height:260px; overflow:auto; }
  .codebox { display:flex; gap:8px; margin-top:12px; }
  input.codein { flex:1; min-width:0; padding:10px 12px; border:1px solid var(--line); border-radius:10px;
                 font:16px/1 ui-monospace,Consolas,monospace; letter-spacing:3px; text-transform:lowercase; }
  button { border:0; border-radius:10px; padding:10px 16px; background:var(--accent); color:#fff;
           font-size:14px; cursor:pointer; }
  button[disabled] { opacity:.5; cursor:default; }
</style>
</head>
<body>
<div class="wrap">
  <div class="card">
    <h1>Baozi 跨网接收</h1>
    <div class="sub">浏览器直接收，不装任何东西。文件优先直连，打不通时自动经中继，本站不接触文件内容。</div>

    <div id="codeArea">
      <div class="code" id="codeText">------</div>
      <div class="codebox" id="codeForm" hidden>
        <input class="codein" id="codeInput" placeholder="对方给的 6 位码" maxlength="6" autocomplete="off">
        <button id="codeGo">开始接收</button>
      </div>
    </div>

    <div class="state"><span class="dot" id="dot"></span><span id="stateText">等待连接…</span></div>

    <div class="bar" id="barBox" hidden><div class="fill" id="fill"></div></div>
    <div class="bytes" id="bytes"></div>

    <div class="list" id="list"></div>

    <div class="textbox" id="textbox" hidden>
      <div class="texthead"><span>对方发来的文本</span><button id="copyBtn">复制</button></div>
      <pre class="textbody" id="textbody"></pre>
    </div>

    <div class="savebox" id="savebox" hidden>
      <button id="saveBtn">保存文件</button>
    </div>

    <div class="hint" id="hint">
      保持这个页面开着，关掉就断了。收完会自动存到浏览器的下载目录；
      要是没看到文件，点上面的按钮再存一次。
    </div>
    <div class="err" id="err" hidden></div>
  </div>
</div>
<script>
(function () {
  "use strict";
  var CHUNK_LIMIT = 512 * 1024 * 1024; // 单文件超过这个量就别攒内存了
  var ICE_TIMEOUT_MS = 12000;          // 与 Go 端的 gatherBudget 一致，TURN 分配地址也要等
  var OPEN_TIMEOUT_MS = 60000;
  var DEFAULT_ICE = [{ urls: "stun:stun.cloudflare.com:3478" }];

  var el = function (id) { return document.getElementById(id); };
  var dot = el("dot"), stateText = el("stateText");
  var barBox = el("barBox"), fill = el("fill"), bytes = el("bytes");
  var list = el("list"), err = el("err"), hint = el("hint");
  var savebox = el("savebox"), saveBtn = el("saveBtn");
  var textbox = el("textbox"), textbody = el("textbody"), copyBtn = el("copyBtn");

  // gotText 是对方发来的一段文本。它不落盘——文本存在的意义就是被复制走，
  // 摊在页面上点一下"复制"比下载一个 txt 再找开快得多。
  var gotText = "";

  var code = (new URL(location.href)).searchParams.get("code") || "";
  code = code.toLowerCase().replace(/[^0-9a-z]/g, "").slice(0, 6);

  function setState(text, kind) {
    stateText.textContent = text;
    dot.className = "dot" + (kind ? " " + kind : "");
  }
  function fail(text) {
    if (settled) return;
    settled = true;
    setState("连接失败", "bad");
    err.hidden = false;
    err.textContent = text;
  }
  function fmt(n) {
    if (n < 1024) return n + " B";
    if (n < 1024 * 1024) return (n / 1024).toFixed(1) + " KB";
    if (n < 1024 * 1024 * 1024) return (n / 1048576).toFixed(1) + " MB";
    return (n / 1073741824).toFixed(2) + " GB";
  }

  // 没带短码就让人手输，省得非要抄一条长地址。
  if (!code || code.length !== 6) {
    el("codeText").textContent = "------";
    el("codeForm").hidden = false;
    setState("输入对方给你的 6 位码", "wait");
    el("codeGo").onclick = function () {
      var v = (el("codeInput").value || "").toLowerCase().replace(/[^0-9a-z]/g, "");
      if (v.length !== 6) { fail("短码是 6 位（数字和小写字母）"); return; }
      location.href = "/r?code=" + v;
    };
    el("codeInput").focus();
    return;
  }

  el("codeText").textContent = code;
  // 带了短码就直接干活，那个手输框不必留在 DOM 里。
  el("codeForm").remove();
  setState("正在连信令服务器…", "wait");

  var ws = new WebSocket(location.origin.replace(/^http/, "ws") + "/ws?code=" + code + "&role=receiver");
  var pc = null, dc = null, manifest = null, parts = [], sizes = [], received = 0, total = 0;
  var opened = false;
  var hasRelay = false;               // 这次拿到的 ICE 配置里有没有可用的 TURN
  var settled = false;                // 已成功收完或已报失败，后面的超时/断开不再覆盖结论
  // finished 是"已经收到 done"的标志。此后连接断掉是正常的（对方发完就退出了），
  // 不能再把 connectionState 的 failed 当成错误盖到"已完成"上面。
  var finished = false;

  ws.onopen = function () { setState("已连上信令，等对方进入房间…", "wait"); };
  ws.onerror = function () { fail("连不上信令服务器（" + location.host + "）"); };
  ws.onclose = function (ev) {
    if (!opened && !dc) { setState("信令连接已断开", "bad"); }
  };
  ws.onmessage = function (ev) {
    var m;
    try { m = JSON.parse(ev.data); } catch (_) { return; }
    if (m.type === "peer_joined") {
      setState("对方已进入房间，正在打洞…", "wait");
      return;
    }
    if (m.type === "peer_left") {
      if (!opened) setState("对方离开了房间", "bad");
      return;
    }
    if (m.type === "offer") { answer(m.sdp); return; }
  };

  function answer(sdp) {
    setState("收到对方的连接请求，正在准备回应…", "wait");
    loadIce().then(function (iceServers) {
      startAnswer(sdp, iceServers);
    }).catch(function (e) {
      fail("协商失败：" + (e && e.message ? e.message : e));
    });
  }

  function isTurnURL(u) { return /^turns?:/i.test(String(u || "")); }

  // 取服务端签发的 ICE 配置（含短期 TURN 凭证）。取不到不拦直连，退回公共 STUN。
  function loadIce() {
    if (typeof fetch !== "function") {
      hasRelay = false;
      return Promise.resolve(DEFAULT_ICE);
    }
    return fetch("/ice?code=" + encodeURIComponent(code) + "&role=receiver", { cache: "no-store" })
      .then(function (r) {
        if (!r.ok) throw new Error("HTTP " + r.status);
        return r.json();
      })
      .then(function (j) {
        var list = (j && Array.isArray(j.iceServers)) ? j.iceServers.filter(function (s) {
          if (!s || !Array.isArray(s.urls) || !s.urls.length) return false;
          var turn = s.urls.some(isTurnURL);
          if (turn && (!s.username || !s.credential)) return false;
          return s.urls.every(function (u) { return /^(stuns?|turns?):/i.test(String(u || "")); });
        }) : [];
        if (!list.length) throw new Error("empty iceServers");
        hasRelay = list.some(function (s) { return s.urls.some(isTurnURL); });
        return list;
      })
      .catch(function () {
        hasRelay = false;
        return DEFAULT_ICE;
      });
  }

  function noLinkText() {
    return hasRelay
      ? "直连和中继都没走通（网络或防火墙拦了），稍后再试"
      : "直连没建立起来（对称 NAT 或防火墙），当前信令服务没有可用的中继";
  }

  function startAnswer(sdp, iceServers) {
    pc = new RTCPeerConnection({ iceServers: iceServers });

    pc.ondatachannel = function (e) {
      dc = e.channel;
      dc.binaryType = "arraybuffer";
      dc.onopen = function () {
        opened = true;
        setState("已连接，开始接收", "ok");
        showLinkKind();
      };
      dc.onmessage = onData;
      dc.onclose = function () {
        if (!finished) rejectTransfer("连接中断，未收齐数据");
      };
    };
    pc.onconnectionstatechange = function () {
      if (finished) return; // 传完了断开是正常的，别再报错
      if (pc.connectionState === "failed") fail(noLinkText());
      if (pc.connectionState === "connected" && !opened) setState("已连上，等数据通道打开…", "ok");
    };

    pc.setRemoteDescription({ type: "offer", sdp: sdp })
      .then(function () { return pc.createAnswer(); })
      .then(function (a) { return pc.setLocalDescription(a); })
      .then(function () { return waitIce(pc); })
      .then(function () {
        // 候选收全了再发：Go 端不做 trickle，它等的是一条完整的 answer。
        ws.send(JSON.stringify({ type: "answer", sdp: pc.localDescription.sdp }));
        setState("已回复，等待建立连接…", "wait");
        setTimeout(function () {
          if (!opened) fail("60 秒没连上：" + noLinkText());
        }, OPEN_TIMEOUT_MS);
      })
      .catch(function (e) { fail("协商失败：" + (e && e.message ? e.message : e)); });
  }

  // 看被选中的候选对是不是 TURN：失败过的直连候选、已成功但没被选中的对都不算。
  function showLinkKind() {
    if (!pc || typeof pc.getStats !== "function") return;
    pc.getStats().then(function (stats) {
      var cands = {}, pairs = [];
      stats.forEach(function (s) {
        if (!s) return;
        if (s.type === "candidate-pair") pairs.push(s);
        if (s.type === "local-candidate" || s.type === "remote-candidate") cands[s.id] = s;
      });
      var direct = false, relay = false;
      pairs.forEach(function (pair) {
        if (!pair.nominated || pair.state !== "succeeded") return;
        var l = cands[pair.localCandidateId], r = cands[pair.remoteCandidateId];
        if (!l || !r) return;
        if (l.candidateType === "relay" || r.candidateType === "relay") relay = true;
        else direct = true;
      });
      // 别把已经开始的接收进度盖回"开始接收"。
      if (!opened || finished || stateText.textContent !== "已连接，开始接收") return;
      if (relay && !direct) setState("已经中继，开始接收", "ok");
      else if (direct) setState("已直连，开始接收", "ok");
    }).catch(function () {});
  }

  function waitIce(pc) {
    return new Promise(function (resolve) {
      if (pc.iceGatheringState === "complete") return resolve();
      var finished = false;
      var done = function () { if (!finished) { finished = true; resolve(); } };
      pc.addEventListener("icegatheringstatechange", function () {
        if (pc.iceGatheringState === "complete") done();
      });
      setTimeout(done, ICE_TIMEOUT_MS);
    });
  }

  function rejectTransfer(message) {
    fail(message);
    finished = true;
    parts = [];
    dc.close();
  }

  function onData(ev) {
    if (finished) return;
    var d = ev.data;
    if (typeof d === "string") {
      var m;
      try { m = JSON.parse(d); } catch (_) { return rejectTransfer("无法读取传输信息"); }
      if (!m) return rejectTransfer("传输信息为空");
      if (m.type === "manifest") {
        if (manifest || !Array.isArray(m.items) ||
            m.items.some(function (it) { return !it || !Number.isSafeInteger(it.size) || it.size < 0; })) {
          return rejectTransfer("文件清单无效");
        }
        manifest = m.items;
        sizes = manifest.map(function () { return 0; });
        parts = manifest.map(function () { return []; });
        total = manifest.reduce(function (a, it) { return a + (it.size || 0); }, 0);
        // 清单可能是空的——那说明对方只发了文本，别画一条永远不动的进度条。
        if (manifest.length) {
          barBox.hidden = false;
          renderList();
          setState("接收中…", "ok");
        }
      } else if (m.type === "text") {
        // 文本先到（Go 端把它排在文件前面），当场就摆出来，不必等整个传完。
        gotText = m.text || "";
        renderText();
        setState("收到一段文本", "ok");
      } else if (m.type === "done") {
        if (!manifest || (!manifest.length && !gotText) || !Number.isSafeInteger(total) || m.total !== total || received !== total) {
          return rejectTransfer("文件大小与清单不一致，请重新发送");
        }
        finished = true;
        finish();
        if (m.ack) dc.send(JSON.stringify({ type: "received", total: received }));
      } else {
        rejectTransfer("未知的传输信息");
      }
      return;
    }
    // 二进制块：[4 字节小端序号][数据]
    var view = new DataView(d);
    if (d.byteLength < 5) return rejectTransfer("数据块不完整");
    var idx = view.getUint32(0, true);
    var chunk = d.slice(4);
    if (!parts[idx] || sizes[idx] + chunk.byteLength > manifest[idx].size) {
      return rejectTransfer("文件内容与清单不一致");
    }
    sizes[idx] += chunk.byteLength;
    parts[idx].push(chunk);
    received += chunk.byteLength;
    if (total > 0) {
      fill.style.width = Math.min(100, (received / total) * 100) + "%";
      bytes.textContent = fmt(received) + " / " + fmt(total);
    }
  }

  function renderList() {
    list.innerHTML = "";
    manifest.forEach(function (it) {
      var row = document.createElement("div");
      row.className = "row";
      var name = document.createElement("span");
      name.textContent = it.path;
      var size = document.createElement("span");
      size.textContent = fmt(it.size || 0);
      row.appendChild(name); row.appendChild(size);
      list.appendChild(row);
    });
  }

  // 把收到的文本摆出来。不转义就塞 innerHTML，空格和换行原样留着。
  function renderText() {
    if (!gotText) return;
    textbox.hidden = false;
    textbody.textContent = gotText;
  }

  copyBtn.onclick = function () {
    var done = function () {
      copyBtn.textContent = "已复制";
      setTimeout(function () { copyBtn.textContent = "复制"; }, 1600);
    };
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(gotText).then(done, function () { fallbackCopy(done); });
    } else {
      fallbackCopy(done);
    }
  };

  // 有些环境（http 页面、旧内核）没有 clipboard API，退回选区复制。
  function fallbackCopy(after) {
    try {
      var ta = document.createElement("textarea");
      ta.value = gotText;
      ta.style.position = "fixed";
      ta.style.opacity = "0";
      document.body.appendChild(ta);
      ta.select();
      document.execCommand("copy");
      ta.remove();
      after();
    } catch (e) {
      hint.textContent = "自动复制被浏览器拦了，手动全选上面那段文本复制即可。";
    }
  }

  function finish() {
    if (!manifest || !manifest.length) {
      // 只发了一段文本：这已经是一次完整的传输，不是"什么也没收到"。
      if (gotText) {
        renderText();
        settled = true;
        setState("收到一段文本", "ok");
        hint.textContent = "文本就在上面，点「复制」粘到别处就行；这个页面可以关掉了。";
        return;
      }
      fail("对方什么也没发过来");
      return;
    }
    settled = true;
    setState("接收完成，等保存", "ok");
    fill.style.width = "100%";
    bytes.textContent = fmt(received) + "（" + manifest.length + " 个文件）";
    var big = manifest.some(function (it) { return (it.size || 0) > CHUNK_LIMIT; });
    if (big) {
      hint.textContent = "文件较大，浏览器是先把它攒在内存里再存盘的。这个页面适合中小文件，" +
        "大文件建议用装了 Baozi 的那台机器接收（那边是边收边写，不吃内存）。";
    }
    saveBtn.textContent = manifest.length > 1 ? "保存 " + manifest.length + " 个文件" : "保存文件";
    savebox.hidden = false;
    // 先自动存一次：桌面浏览器都接（实测 Chrome 会自动落到下载目录）。
    // 有些环境（手机浏览器、公司策略）会拦掉无手势的下载，那就由用户点按钮，
    // 所以按钮一直留着，点了再存一遍。
    doSave();
  }

  // 逐个触发下载。多文件时 Chrome 会问一次"是否允许下载多个文件"，允许后全部落盘。
  function doSave() {
    if (!manifest) return;
    manifest.forEach(function (it, i) {
      var blob = new Blob(parts[i] || [], { type: "application/octet-stream" });
      var a = document.createElement("a");
      a.href = URL.createObjectURL(blob);
      a.download = baseName(it.path);
      document.body.appendChild(a);
      a.click();
      setTimeout(function () { URL.revokeObjectURL(a.href); a.remove(); }, 1000);
    });
    setState("已请求下载，请在浏览器中确认保存结果", "ok");
  }

  saveBtn.onclick = function () {
    saveBtn.textContent = "再存一次 · 共 " + fmt(received);
    doSave();
  };

  // 传输用的 path 可能带一层文件夹，下载时只取最后一段文件名。
  function baseName(p) {
    var s = String(p || "file").replace(/\\\\/g, "/");
    var seg = s.split("/");
    var last = seg[seg.length - 1] || "file";
    return last.replace(/[:*?"<>|]/g, "_");
  }
})();
</script>
</body>
</html>`;
