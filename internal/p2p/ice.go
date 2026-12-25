package p2p

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/pion/stun/v4"
)

const iceFetchTimeout = 20 * time.Second

// ICEServer 是信令服务发来的一个 ICE 配置组。STUN 组只有 URLs；
// TURN 组还带本次连接专用的短期 username / credential。
type ICEServer struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

// ICEConfig 是 /ice 返回的完整配置。Relay 由客户端按实际可用的 TURN 组
// 重新算过，不直接相信服务端的同名字段。
type ICEConfig struct {
	Servers []ICEServer
	Relay   bool
}

type iceReply struct {
	ICEServers []ICEServer `json:"iceServers"`
	Relay      bool        `json:"relay"`
}

// FetchICE 取本次连接的 ICE 配置。这个请求本身也走信令服务，只是普通的
// HTTPS GET（不是 WebSocket）。调用时本端的信令连接必须已经在房间里，
// 服务端还会确认两端都在，否则返回 403。
//
// TURN 不可用不应该拦住直连：调用方拿不到配置时可以退回 Options{}
// （默认 STUN），只有成功才把 Servers 塞进 Options.ICEServers。
func FetchICE(ctx context.Context, base, code, role string) (ICEConfig, error) {
	endpoint, err := iceURL(base, code, role)
	if err != nil {
		return ICEConfig{}, err
	}

	cctx, cancel := context.WithTimeout(ctx, iceFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ICEConfig{}, err
	}
	resp, err := signalClient.Do(req)
	if err != nil {
		return ICEConfig{}, fmt.Errorf("取中继配置失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ICEConfig{}, fmt.Errorf("信令服务没给可用的 ICE 配置（HTTP %d）", resp.StatusCode)
	}

	var reply iceReply
	dec := json.NewDecoder(io.LimitReader(resp.Body, 256<<10))
	if err := dec.Decode(&reply); err != nil {
		return ICEConfig{}, fmt.Errorf("中继配置格式不对：%w", err)
	}

	servers, relay := cleanICEServers(reply.ICEServers)
	if len(servers) == 0 {
		return ICEConfig{}, fmt.Errorf("信令服务没有返回可用的 ICE 服务器")
	}
	return ICEConfig{Servers: servers, Relay: relay}, nil
}

// cleanICEServers 剔掉不认识的 scheme、Pion 解析不了的 URL，以及缺凭证的
// TURN 组。一条坏 URL 不应该让整次直连的 PeerConnection 创建失败。
func cleanICEServers(in []ICEServer) ([]ICEServer, bool) {
	out := make([]ICEServer, 0, len(in))
	relay := false
	for _, s := range in {
		var urls []string
		hasTurn := false
		for _, raw := range s.URLs {
			low := strings.ToLower(raw)
			turn := false
			switch {
			case strings.HasPrefix(low, "stun:"), strings.HasPrefix(low, "stuns:"):
			case strings.HasPrefix(low, "turn:"), strings.HasPrefix(low, "turns:"):
				turn = true
			default:
				continue
			}
			if _, err := stun.ParseURI(raw); err != nil {
				continue
			}
			urls = append(urls, raw)
			if turn {
				hasTurn = true
			}
		}
		if len(urls) == 0 {
			continue
		}
		if hasTurn && (s.Username == "" || s.Credential == "") {
			continue
		}
		s.URLs = urls
		if !hasTurn {
			s.Username, s.Credential = "", ""
		}
		out = append(out, s)
		if hasTurn {
			relay = true
		}
	}
	return out, relay
}

func iceURL(base, code, role string) (string, error) {
	b, err := httpBase(base)
	if err != nil {
		return "", err
	}
	if !validCode(code) {
		return "", fmt.Errorf("短码不合法（要 %d 位 0-9a-z）：%s", CodeLen, code)
	}
	if role != "sender" && role != "receiver" {
		return "", fmt.Errorf("角色只能是 sender 或 receiver：%s", role)
	}
	q := url.Values{}
	q.Set("code", code)
	q.Set("role", role)
	return b + "/ice?" + q.Encode(), nil
}

func usableRelay(servers []ICEServer) bool {
	_, relay := cleanICEServers(servers)
	return relay
}
