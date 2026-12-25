package p2p

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"baozi/internal/code"

	"github.com/coder/websocket"
)

// 信令服务负责把两端的"名片"（SDP + ICE 候选）互相转一次，并按房间签发
// 短期 TURN 凭证。能直连就直连，打不通时数据经 Cloudflare TURN 中转，
// 信令 Worker 自己始终看不到文件内容。
//
// 短码就是房间名：发送方生成它、连上去；接收方输同一个码连进来，
// 两边在 Worker 的同一个 Durable Object 实例里配对。

const (
	// CodeLen 是短码长度。字符集和生成规则在 internal/code 里 —— 局域网分享
	// 用的是同一个码，两边各写一份迟早会走岔。
	CodeLen = code.Len

	// dialTimeout 是"连上信令服务"这一步的死线。
	//
	// 必须写死一个数：websocket.Dial 不带超时的话，链路半死（TCP 连得上、
	// TLS 握手被丢包）能挂好几分钟，界面上就是一个永远转圈、连错都不报的
	// 圆圈。实测大陆到 Cloudflare 的握手要从 2 秒到 30 秒以上不等，所以给
	// 得比一般 HTTP 宽，但必须有个头。
	dialTimeout = 20 * time.Second

	// MsgHello 是"我到房间了"的空消息。
	//
	// 作用是给服务端一个补发 peer_joined 的时机：后进房间的一方永远不知道
	// 里面已经有人，只有等它开口说话，服务端才有机会告诉它。
	MsgHello = "hello"
)

// Msg 是两端互传的信封。服务端做纯转发，除了 peer_joined / peer_left 之外不看内容。
type Msg struct {
	Type string `json:"type"`
	// SDP 是 offer / answer 的描述。
	SDP string `json:"sdp,omitempty"`
	// Candidate 是 trickle ICE 的一条候选地址，原样透传。
	Candidate json.RawMessage `json:"candidate,omitempty"`
}

// NewCode 生一个 6 位短码（和局域网分享用的是同一套码）。
func NewCode() string { return code.New() }

// Signal 是一条到信令服务的 WebSocket。
type Signal struct {
	ws   *websocket.Conn
	code string
}

// signalClient 是专门连信令服务的 HTTP 客户端。
//
// 不用 http.DefaultClient：它继承的 DefaultTransport 把 TLSHandshakeTimeout 定在
// 10 秒，而我们实测大陆到 Cloudflare 的握手要 2–13 秒不等、偶尔更久——10 秒一到
// 就报 "TLS handshake timeout"，Dial 自己设的 20 秒死线根本轮不到生效。
// 这里的 15 秒是让"慢"和"死"分开：慢的能过去，死的按 Dial 的总超时报。
var signalClient = &http.Client{
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          4,
		IdleConnTimeout:       90 * time.Second,
		ExpectContinueTimeout: time.Second,
	},
}

// Dial 连上信令服务，进入 code 这个房间，扮演 role（"sender" 或 "receiver"）。
// base 是部署出来的 Worker 地址，https:// 或 http:// 都行。
//
// 失败会重试一次。不重试的理由是不够诚实：这条链路在大陆时通时不通，
// 实测同样一个地址三次里有两次 TLS 握手直接超时、一次两秒就成。不重试的话，
// 用户看到的是"明明地址没错却连不上"，而他要做的只是再点一次。
func Dial(ctx context.Context, base, code, role string) (*Signal, error) {
	url, err := wsURL(base, code, role)
	if err != nil {
		return nil, err
	}
	// 握手单独设死线：调用方给的 ctx 往往是"整次传输"的，拿它当握手超时
	// 等于没超时（一次传文件可以跑几十分钟）。两次尝试共用这一份预算。
	dctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-dctx.Done():
				return nil, lastErr
			case <-time.After(600 * time.Millisecond):
			}
		}
		conn, resp, err := websocket.Dial(dctx, url, &websocket.DialOptions{HTTPClient: signalClient})
		if err != nil {
			lastErr = dialErr(err, resp)
			// 409 是房间或角色被占、400 是参数不对：这类错重试一万次也一样。
			if resp != nil && resp.StatusCode >= 400 && resp.StatusCode < 500 {
				return nil, lastErr
			}
			continue
		}
		// 房间里只有几小段 JSON，放宽一点免得消息被掐。
		conn.SetReadLimit(1 << 20)
		s := &Signal{ws: conn, code: code}
		// 先自报一声。后进房间的一方（通常是发送方重连、或接收方先连）靠这一声
		// 让服务端把 "对端已经在里面了" 补发过来，否则只能干等到超时。
		if err := s.Send(ctx, Msg{Type: MsgHello}); err != nil {
			_ = conn.Close(websocket.StatusInternalError, "hello failed")
			return nil, fmt.Errorf("连上信令但无法进入房间：%w", err)
		}
		return s, nil
	}
	return nil, lastErr
}

// dialErr 把 WebSocket 握手失败翻成用户能照着做的话。
func dialErr(err error, resp *http.Response) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("信令服务 %d 秒没握手成功：网络到它不通或太慢，先在「高级」里点「测试」", int(dialTimeout.Seconds()))
	}
	if resp != nil {
		switch resp.StatusCode {
		case 409:
			return errors.New("这个短码的房间已经被占了（同一端连着进了两次），等几秒再试")
		case 400:
			return errors.New("信令服务不认这个短码或角色，检查地址是否指对了服务")
		}
		return fmt.Errorf("连信令服务失败（HTTP %d）：%w", resp.StatusCode, err)
	}
	return fmt.Errorf("连信令服务失败：%w", err)
}

// wsURL 把用户填的地址变成 WebSocket 端点。用户可能填 https://、http://，
// 也可能把结尾的斜杠一起复制进来，这里统一收。
func wsURL(base, code, role string) (string, error) {
	b := strings.TrimRight(strings.TrimSpace(base), "/")
	if b == "" {
		return "", errors.New("还没填信令服务地址")
	}
	switch {
	case strings.HasPrefix(b, "https://"):
		b = "wss://" + strings.TrimPrefix(b, "https://")
	case strings.HasPrefix(b, "http://"):
		b = "ws://" + strings.TrimPrefix(b, "http://")
	case strings.HasPrefix(b, "wss://"), strings.HasPrefix(b, "ws://"):
		// 已经是 WebSocket 地址，原样用。
	default:
		return "", fmt.Errorf("信令地址要以 https:// 开头：%s", base)
	}
	if !validCode(code) {
		return "", fmt.Errorf("短码不合法（要 %d 位 0-9a-z）：%s", CodeLen, code)
	}
	if role != "sender" && role != "receiver" {
		return "", fmt.Errorf("角色只能是 sender 或 receiver：%s", role)
	}
	return b + "/ws?code=" + code + "&role=" + role, nil
}

func validCode(c string) bool { return code.Valid(c) }

// Health 探一下服务在不在，给设置页的"测试"按钮用。
func Health(ctx context.Context, base string) error {
	b, err := httpBase(base)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b+"/health", nil)
	if err != nil {
		return err
	}
	resp, err := signalClient.Do(req)
	if err != nil {
		return fmt.Errorf("连不上信令服务：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("信令服务返回 HTTP %d（地址对吗）", resp.StatusCode)
	}
	return nil
}

// httpBase 把用户填的信令地址规整成 http(s) 底址。
func httpBase(base string) (string, error) {
	b := strings.TrimRight(strings.TrimSpace(base), "/")
	if b == "" {
		return "", errors.New("还没填信令服务地址")
	}
	switch {
	case strings.HasPrefix(b, "wss://"):
		return "https://" + strings.TrimPrefix(b, "wss://"), nil
	case strings.HasPrefix(b, "ws://"):
		return "http://" + strings.TrimPrefix(b, "ws://"), nil
	case strings.HasPrefix(b, "https://"), strings.HasPrefix(b, "http://"):
		return b, nil
	default:
		return "", fmt.Errorf("信令地址要以 https:// 开头：%s", base)
	}
}

// Send 发一条消息给对端（服务端会转发）。
func (s *Signal) Send(ctx context.Context, m Msg) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return s.ws.Write(ctx, websocket.MessageText, data)
}

// Recv 收一条消息。对端进来/离开是服务端发的控制消息，也一样从这个口出来。
func (s *Signal) Recv(ctx context.Context) (Msg, error) {
	_, data, err := s.ws.Read(ctx)
	if err != nil {
		return Msg{}, err
	}
	var m Msg
	if err := json.Unmarshal(data, &m); err != nil {
		return Msg{}, fmt.Errorf("信令消息格式不对：%w", err)
	}
	return m, nil
}

// Close 关掉这条 WebSocket。对端会收到 peer_left。
func (s *Signal) Close() error {
	if s == nil || s.ws == nil {
		return nil
	}
	return s.ws.Close(websocket.StatusNormalClosure, "bye")
}
