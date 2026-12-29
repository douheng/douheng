// Modified by PanShu contributors in 2026.
/*
Copyright 2018 The KubeSphere Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// the code is mainly from:
// 	   https://github.com/kubernetes/dashboard/blob/master/src/app/backend/handler/terminal.go
// thanks to the related developer

package terminal

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/gorilla/websocket"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	"k8s.io/klog/v2"
)

const (
	// Time allowed to write a message to the peer.
	writeWait = 10 * time.Second
)

// One browser reader per session. A transport may stop while the browser is
// still sending input, so cancellation must not race with closing a channel.
type TerminalSession struct {
	conn  *websocket.Conn
	ctx   context.Context
	input chan TerminalMessage
}

var (
	NodeSessionCounter sync.Map
)

// TerminalMessage is the messaging protocol between ShellController and TerminalSession.
//
// OP      DIRECTION  FIELD(S) USED  DESCRIPTION
// ---------------------------------------------------------------------
// stdin   fe->be     Data           Keystrokes/paste buffer
// resize  fe->be     Rows, Cols     New terminal size
// stdout  be->fe     Data           Output from the process
// toast   be->fe     Data           OOB message to be shown to the user
type TerminalMessage struct {
	Op, Data   string
	Rows, Cols uint16
}

func (t *TerminalSession) readBrowser(cancel context.CancelFunc) {
	defer cancel()
	for {
		var msg TerminalMessage
		if err := t.conn.ReadJSON(&msg); err != nil {
			return
		}
		if msg.Op != "stdin" && msg.Op != "resize" {
			continue
		}
		select {
		case t.input <- msg:
		case <-t.ctx.Done():
			return
		}
	}
}

// spdyInput splits large clipboard events across reads and forwards resize
// events to client-go. Each shell attempt has its own size queue.
type spdyInput struct {
	ctx     context.Context
	input   <-chan TerminalMessage
	sizes   chan remotecommand.TerminalSize
	pending string
}

func (s *spdyInput) Next() *remotecommand.TerminalSize {
	select {
	case size := <-s.sizes:
		return &size
	case <-s.ctx.Done():
		return nil
	}
}

func (s *spdyInput) Read(p []byte) (int, error) {
	for s.pending == "" {
		select {
		case <-s.ctx.Done():
			return 0, io.EOF
		case msg := <-s.input:
			if msg.Op == "resize" {
				select {
				case s.sizes <- remotecommand.TerminalSize{Width: msg.Cols, Height: msg.Rows}:
				case <-s.ctx.Done():
					return 0, io.EOF
				}
			} else {
				s.pending = msg.Data
			}
		}
	}
	n := copy(p, s.pending)
	s.pending = s.pending[n:]
	return n, nil
}

// Write handles process->pty stdout
// Called from remotecommand whenever there is any output
func (t *TerminalSession) Write(p []byte) (int, error) {
	msg, err := json.Marshal(TerminalMessage{
		Op:   "stdout",
		Data: string(p),
	})
	if err != nil {
		return 0, err
	}
	t.conn.SetWriteDeadline(time.Now().Add(writeWait))
	if err = t.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
		return 0, err
	}
	return len(p), nil
}

type Interface interface {
	HandleSession(shell, namespace, podName, containerName string, conn *websocket.Conn)
	HandleShellAccessToNode(nodename string, conn *websocket.Conn)
}

type terminaler struct {
	versionOnce sync.Once
	legacy      bool
	client      kubernetes.Interface
	config      *rest.Config
	options     *Options
}

type NodeTerminaler struct {
	Nodename      string
	Namespace     string
	PodName       string
	ContainerName string
	Shell         string
	Privileged    bool
	Config        *Options
	client        kubernetes.Interface
}

func NewTerminaler(client kubernetes.Interface, config *rest.Config, options *Options) Interface {
	return &terminaler{client: client, config: config, options: options}
}

func NewNodeTerminaler(nodename string, options *Options, client kubernetes.Interface) (*NodeTerminaler, error) {

	n := &NodeTerminaler{
		Namespace:     "kubesphere-controls-system",
		ContainerName: "nsenter",
		Nodename:      nodename,
		PodName:       nodename + "-shell-access",
		Shell:         "sh",
		Privileged:    true,
		Config:        options,
		client:        client,
	}

	node, err := n.client.CoreV1().Nodes().Get(context.Background(), n.Nodename, metav1.GetOptions{})

	if err != nil {
		return n, fmt.Errorf("getting node error. nodename:%s, err: %v", n.Nodename, err)
	}

	flag := false
	for _, condition := range node.Status.Conditions {
		if condition.Type == v1.NodeReady && condition.Status == v1.ConditionTrue {
			flag = true
			break
		}
	}
	if !flag {
		return n, fmt.Errorf("node status error. node: %s", n.Nodename)
	}

	return n, nil
}

func (n *NodeTerminaler) getNSEnterPod() (*v1.Pod, error) {
	pod, err := n.client.CoreV1().Pods(n.Namespace).Get(context.Background(), n.PodName, metav1.GetOptions{})

	if err != nil || (pod.Status.Phase != v1.PodRunning && pod.Status.Phase != v1.PodPending) {
		// pod has timed out, but has not been cleaned up
		if pod.Status.Phase == v1.PodSucceeded || pod.Status.Phase == v1.PodFailed {
			err := n.client.CoreV1().Pods(n.Namespace).Delete(context.Background(), n.PodName, metav1.DeleteOptions{})
			if err != nil {
				return pod, err
			}
		}

		var p = &v1.Pod{
			TypeMeta: metav1.TypeMeta{
				Kind:       "pod",
				APIVersion: "v1",
			},
			ObjectMeta: metav1.ObjectMeta{
				Name: n.PodName,
			},
			Spec: v1.PodSpec{
				NodeName:      n.Nodename,
				HostPID:       true,
				HostNetwork:   true,
				RestartPolicy: v1.RestartPolicyNever,
				Containers: []v1.Container{
					{
						Name:  n.ContainerName,
						Image: n.Config.Image,
						Command: []string{
							"nsenter", "-m", "-u", "-i", "-n", "-p", "-t", "1",
						},
						Stdin: true,
						TTY:   true,
						SecurityContext: &v1.SecurityContext{
							Privileged: &n.Privileged,
						},
					},
				},
			},
		}

		if n.Config.Timeout == 0 {
			p.Spec.Containers[0].Args = []string{"tail", "-f", "/dev/null"}
		} else {
			p.Spec.Containers[0].Args = []string{"sleep", strconv.Itoa(n.Config.Timeout)}
		}

		pod, err = n.client.CoreV1().Pods(n.Namespace).Create(context.Background(), p, metav1.CreateOptions{})
		if err != nil {
			return nil, fmt.Errorf("create pod failed on %s node: %v", n.Nodename, err)
		}
	}

	return pod, nil
}

func (n NodeTerminaler) CleanUpNSEnterPod() {
	idx, _ := NodeSessionCounter.Load(n.Nodename)
	atomic.AddInt64(idx.(*int64), -1)

	if *(idx.(*int64)) == 0 {
		err := n.client.CoreV1().Pods(n.Namespace).Delete(context.Background(), n.PodName, metav1.DeleteOptions{})
		if err != nil {
			klog.Warning(err)
		}
	}
}

// startProcess connects an interactive shell to the browser session.
func (t *terminaler) startProcess(namespace, podName, containerName string, cmd []string, session *TerminalSession) error {
	req := t.client.CoreV1().RESTClient().Post().
		Resource("pods").
		Name(podName).
		Namespace(namespace).
		SubResource("exec")
	req.VersionedParams(&v1.PodExecOptions{
		Container: containerName,
		Command:   cmd,
		Stdin:     true,
		Stdout:    true,
		Stderr:    false,
		TTY:       true,
	}, scheme.ParameterCodec)

	ctx, cancel := context.WithCancel(session.ctx)
	defer cancel()
	// Before 1.30 the apiserver could pass WebSocket handshakes to a
	// runtime that accepts a connection without negotiating v5.
	t.versionOnce.Do(func() {
		if info, e := t.client.Discovery().ServerVersion(); e == nil {
			if v, e := semver.NewVersion(info.GitVersion); e == nil {
				t.legacy = v.Major() == 1 && v.Minor() < 30
			}
		}
	})
	var conn *websocket.Conn
	err := errUpgradeUnsupported
	if !t.legacy {
		conn, err = dialExec(ctx, t.config, req.URL())
	}
	if err == nil {
		return session.streamWebSocket(ctx, conn)
	}
	if err != errUpgradeUnsupported {
		return err
	}
	klog.V(3).Info("Pod exec WebSocket upgrade unavailable, using SPDY")
	exec, err := remotecommand.NewSPDYExecutor(t.config, http.MethodPost, req.URL())
	if err != nil {
		return err
	}
	input := &spdyInput{ctx: ctx, input: session.input, sizes: make(chan remotecommand.TerminalSize, 1)}
	return exec.StreamWithContext(ctx, remotecommand.StreamOptions{
		Stdin: input, Stdout: session, TerminalSizeQueue: input, Tty: true,
	})
}

// isValidShell checks if the shell is an allowed one
func isValidShell(validShells []string, shell string) bool {
	for _, validShell := range validShells {
		if validShell == shell {
			return true
		}
	}
	return false
}

func (t *terminaler) HandleSession(shell, namespace, podName, containerName string, conn *websocket.Conn) {
	ctx, cancel := context.WithCancel(context.Background())
	defer conn.Close()
	defer cancel()
	session := &TerminalSession{conn: conn, ctx: ctx, input: make(chan TerminalMessage, 2)}
	conn.SetReadLimit(2 << 20)
	go session.readBrowser(cancel)
	if !isValidShell([]string{"bash", "sh"}, shell) {
		shell = "bash"
	}
	err := t.startProcess(namespace, podName, containerName, []string{shell}, session)
	// A failed shell lookup is safe to retry. Never rerun a process on exit,
	// authorization failure, or an interrupted stream.
	if err != nil && shell == "bash" && ctx.Err() == nil && missingBash(err) {
		err = t.startProcess(namespace, podName, containerName, []string{"sh"}, session)
	}
	if err != nil && ctx.Err() == nil {
		klog.Warningf("Terminal %s/%s: %v", namespace, podName, err)
		_, _ = session.Write([]byte("\r\n" + err.Error() + "\r\n"))
	}
	if err == nil && ctx.Err() == nil {
		// A clean shell exit must reach the browser before we close the socket.
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(writeWait))
	}
}

func missingBash(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "bash") && (strings.Contains(msg, "executable file not found") || strings.Contains(msg, "no such file or directory"))
}

func (t *terminaler) HandleShellAccessToNode(nodename string, conn *websocket.Conn) {

	nodeTerminaler, err := NewNodeTerminaler(nodename, t.options, t.client)
	if err != nil {
		klog.Warning("node terminaler init error: ", err)
		return
	}

	pod, err := nodeTerminaler.getNSEnterPod()
	if err != nil {
		klog.Warning("get nsenter pod error: ", err)
		return
	}

	if err := nodeTerminaler.WatchPodStatusBeRunning(pod); err != nil {
		klog.Warning("watching pod status error: ", err)
		return
	} else {
		t.HandleSession(nodeTerminaler.Shell, nodeTerminaler.Namespace, nodeTerminaler.PodName, nodeTerminaler.ContainerName, conn)
		defer nodeTerminaler.CleanUpNSEnterPod()
	}
}

func (n *NodeTerminaler) WatchPodStatusBeRunning(pod *v1.Pod) error {
	if pod.Status.Phase == v1.PodRunning {
		idx, ok := NodeSessionCounter.Load(n.Nodename)
		if ok {
			atomic.AddInt64(idx.(*int64), 1)
		} else {
			i := int64(1)
			NodeSessionCounter.LoadOrStore(n.Nodename, &i)
		}

		return nil
	}

	return wait.Poll(time.Millisecond*500, time.Second*5, func() (done bool, err error) {
		pod, err = n.client.CoreV1().Pods(pod.ObjectMeta.Namespace).Get(context.Background(), pod.ObjectMeta.Name, metav1.GetOptions{})
		if err != nil {
			klog.Warning(err)
			return false, err
		}

		if pod.Status.Phase == v1.PodRunning {
			idx, ok := NodeSessionCounter.Load(n.Nodename)
			if ok {
				atomic.AddInt64(idx.(*int64), 1)
			} else {
				i := int64(1)
				NodeSessionCounter.LoadOrStore(n.Nodename, &i)
			}
			return true, nil
		}
		return false, nil
	})
}
