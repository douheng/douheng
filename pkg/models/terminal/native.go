package terminal

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/gorilla/websocket"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	"k8s.io/client-go/transport/spdy"
)

// StreamNative uses a fixed pod exec request, without forwarding redirects or
// raw remote errors to the browser. No command is replayed after a disconnect.
func StreamNative(parent context.Context, cfg *rest.Config, target *url.URL, conn *websocket.Conn) bool {
	defer conn.Close()
	ctx, cancel := context.WithTimeout(parent, 15*time.Minute)
	defer cancel()
	session := &TerminalSession{conn: conn, ctx: ctx, input: make(chan TerminalMessage, 2)}
	conn.SetReadLimit(64 << 10)
	go session.readBrowser(cancel)
	rt, up, err := spdy.RoundTripperFor(cfg)
	if err == nil {
		var executor remotecommand.Executor
		executor, err = remotecommand.NewSPDYExecutorRejectRedirects(rt, up, http.MethodPost, target)
		if err == nil {
			in := &spdyInput{ctx: ctx, input: session.input, sizes: make(chan remotecommand.TerminalSize, 1)}
			err = executor.StreamWithContext(ctx, remotecommand.StreamOptions{Stdin: in, Stdout: session, TerminalSizeQueue: in, Tty: true})
		}
	}
	if err != nil && ctx.Err() == nil {
		_, _ = session.Write([]byte("\r\n无法连接容器，请核对 pods/exec 权限、容器状态及 shell。\r\n"))
	}
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(writeWait))
	return err == nil
}
