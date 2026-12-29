package terminal

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/remotecommand"
)

func TestUpgradePolicy(t *testing.T) {
	for _, code := range []int{400, 401, 403, 404, 405, 426, 500} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer example" || r.Method != "GET" {
				t.Error("client-go authentication missing")
			}
			w.WriteHeader(code)
		}))
		u, _ := url.Parse(s.URL)
		_, err := dialExec(context.Background(), &rest.Config{BearerToken: "example"}, u)
		s.Close()
		if err == nil || (err == errUpgradeUnsupported) != (code == 400 || code == 405 || code == 426) {
			t.Fatalf("%d: %v", code, err)
		}
	}
}

func TestSPDYPasteAndResize(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := make(chan TerminalMessage, 2)
	in := &spdyInput{ctx: ctx, input: ch, sizes: make(chan remotecommand.TerminalSize, 1)}
	data := strings.Repeat("abc", 50000)
	ch <- TerminalMessage{Op: "resize", Cols: 132, Rows: 42}
	ch <- TerminalMessage{Op: "stdin", Data: data}
	got := make([]byte, len(data))
	if _, err := io.ReadFull(io.LimitReader(in, int64(len(data))), got); err != nil || string(got) != data {
		t.Fatal("paste truncated")
	}
	if size := in.Next(); size.Width != 132 || size.Height != 42 {
		t.Fatalf("%v", size)
	}
	cancel()
	if in.Next() != nil {
		t.Fatal("resize queue not stopped")
	}
}

type execRoundTrip func(*http.Request) (*http.Response, error)

func (f execRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// Optional live test. Run against disposable pods with a shell and stty.
func TestLiveExec(t *testing.T) {
	if os.Getenv("DOUHENG_TERMINAL_TEST") != "1" {
		t.Skip("requires disposable pods")
	}
	cfg, err := clientcmd.BuildConfigFromFlags("", os.Getenv("KUBECONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	client := kubernetes.NewForConfigOrDie(cfg)
	for _, node := range []string{"master", "node1", "node2"} {
		t.Run(node, func(t *testing.T) {
			live := rest.CopyConfig(cfg)
			negotiated := make(chan string, 1)
			live.Wrap(func(next http.RoundTripper) http.RoundTripper {
				return execRoundTrip(func(r *http.Request) (*http.Response, error) {
					response, err := next.RoundTrip(r)
					if err == nil && strings.HasSuffix(r.URL.Path, "/exec") && response.StatusCode == 101 {
						negotiated <- response.Header.Get("Sec-WebSocket-Protocol")
					}
					return response, err
				})
			})
			terminal := NewTerminaler(client, live, nil)
			done := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(done)
				up := websocket.Upgrader{}
				c, e := up.Upgrade(w, r, nil)
				if e != nil {
					t.Error(e)
					return
				}
				terminal.HandleSession("sh", "dh-p1-terminal", "probe-"+node, "probe", c)
			}))
			defer srv.Close()
			c, _, e := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			c.SetReadDeadline(time.Now().Add(18 * time.Second))
			c.WriteJSON(TerminalMessage{Op: "resize", Cols: 117, Rows: 39})
			c.WriteJSON(TerminalMessage{Op: "stdin", Data: "sleep 1; printf 'P1-%s ' OK; stty size; exit\n"})
			var out strings.Builder
			for {
				var msg TerminalMessage
				if e := c.ReadJSON(&msg); e != nil {
					break
				}
				out.WriteString(msg.Data)
			}
			if !strings.Contains(out.String(), "P1-OK 39 117") {
				t.Fatalf("output: %q", out.String())
			}
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("shell did not terminate")
			}
			select {
			case proto := <-negotiated:
				if proto != execProtocol {
					t.Fatalf("unexpected protocol %q", proto)
				}
				fmt.Println(node, proto, "stdin stdout resize exit OK")
			default:
				t.Fatal("no successful exec upgrade")
			}
		})
	}
}
