// SPDX-License-Identifier: Apache-2.0

package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/gorilla/websocket"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
)

const (
	execProtocol       = "v5.channel.k8s.io"
	stdinChannel  byte = 0
	stdoutChannel byte = 1
	stderrChannel byte = 2
	statusChannel byte = 3
	resizeChannel byte = 4
	closeChannel  byte = 255
)

var errUpgradeUnsupported = errors.New("websocket upgrade unsupported")

type upgradeTransport struct {
	dialer websocket.Dialer
	conn   *websocket.Conn
}

func (u *upgradeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	target := *r.URL
	switch target.Scheme {
	case "https":
		target.Scheme = "wss"
	case "http":
		target.Scheme = "ws"
	default:
		return nil, fmt.Errorf("invalid exec scheme %q", target.Scheme)
	}
	conn, resp, err := u.dialer.DialContext(r.Context(), target.String(), r.Header)
	if err != nil {
		if resp != nil {
			defer resp.Body.Close()
			switch resp.StatusCode {
			case http.StatusBadRequest, http.StatusMethodNotAllowed, http.StatusUpgradeRequired:
				return nil, errUpgradeUnsupported
			}
			return nil, fmt.Errorf("exec handshake: %s", resp.Status)
		}
		return nil, err
	}
	u.conn = conn
	return resp, nil
}

// Keep authentication, impersonation, proxy and TLS settings from client-go.
// Only fall back before the API server accepts a stream.
func dialExec(ctx context.Context, cfg *rest.Config, target *url.URL) (*websocket.Conn, error) {
	tlsConfig, err := rest.TLSConfigFor(cfg)
	if err != nil {
		return nil, err
	}
	if tlsConfig != nil {
		tlsConfig = tlsConfig.Clone()
		tlsConfig.NextProtos = []string{"http/1.1"}
	}
	proxy := cfg.Proxy
	if proxy == nil {
		proxy = http.ProxyFromEnvironment
	}
	u := &upgradeTransport{dialer: websocket.Dialer{
		Subprotocols: []string{execProtocol}, HandshakeTimeout: 15 * time.Second,
		TLSClientConfig: tlsConfig, Proxy: proxy, NetDialContext: cfg.Dial,
	}}
	rt, err := rest.HTTPWrappersForConfig(cfg, u)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := rt.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if u.conn == nil {
		return nil, errors.New("missing exec connection")
	}
	if u.conn.Subprotocol() != execProtocol {
		u.conn.Close()
		return nil, fmt.Errorf("unexpected exec protocol %q", u.conn.Subprotocol())
	}
	return u.conn, nil
}

func (t *TerminalSession) streamWebSocket(ctx context.Context, conn *websocket.Conn) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer conn.Close()
	go func() {
		defer conn.Close()
		ping := time.NewTicker(20 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ping.C:
				if conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeWait)) != nil {
					return
				}
			case msg := <-t.input:
				data := []byte(msg.Data)
				channel := stdinChannel
				if msg.Op == "resize" {
					channel = resizeChannel
					data, _ = json.Marshal(remotecommand.TerminalSize{Width: msg.Cols, Height: msg.Rows})
				}
				for len(data) > 0 {
					n := len(data)
					if n > 32*1024 {
						n = 32 * 1024
					}
					conn.SetWriteDeadline(time.Now().Add(writeWait))
					if conn.WriteMessage(websocket.BinaryMessage, append([]byte{channel}, data[:n]...)) != nil {
						return
					}
					data = data[n:]
				}
			}
		}
	}()
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(time.Minute)) })
	for {
		conn.SetReadDeadline(time.Now().Add(time.Minute))
		kind, p, err := conn.ReadMessage()
		if err != nil {
			if websocket.IsCloseError(err, websocket.CloseNormalClosure) {
				return nil
			}
			return err
		}
		if kind != websocket.BinaryMessage || len(p) == 0 {
			return errors.New("invalid exec frame")
		}
		switch p[0] {
		case stdoutChannel, stderrChannel:
			if _, err := t.Write(p[1:]); err != nil {
				return err
			}
		case statusChannel:
			var status metav1.Status
			if err := json.Unmarshal(p[1:], &status); err != nil {
				return err
			}
			if status.Status == metav1.StatusSuccess {
				return nil
			}
			return fmt.Errorf("exec failed: %s", status.Message)
		case closeChannel:
			// Closing a single stream does not close the session.
			continue
		}
	}
}
