// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package native

import (
	"context"
	"github.com/emicklei/go-restful/v3"
	"github.com/gorilla/websocket"
	"io"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/klog/v2"
	"kubesphere.io/kubesphere/pkg/models/terminal"
	"strconv"
	"strings"
)

func (s *server) podSession(ctx context.Context, r *restful.Request, w *restful.Response, c cluster, raw []byte, action string) (interface{}, *problem) {
	ns, name, container, id := r.QueryParameter("namespace"), r.QueryParameter("name"), r.QueryParameter("container"), r.QueryParameter("uid")
	if !valid(ns) || len(validation.IsDNS1123Subdomain(name)) != 0 || !valid(container) || id == "" {
		return nil, fail(400, "请选择命名空间、Pod 和容器")
	}
	verb, res := "get", "pods/log"
	if action == "terminal" {
		verb, res = "create", "pods/exec"
		if strings.HasPrefix(ns, "kube-") || ns == space {
			return nil, fail(403, "禁止进入系统命名空间终端")
		}
		if !websocket.IsWebSocketUpgrade(r.Request) || r.Request.Header.Get("Origin") == "" {
			return nil, fail(400, "请从平台打开终端")
		}
	}
	scope := c.UID + "." + ns
	if !s.allowed(ctx, verb, res, scope) || !s.allowed(ctx, "list", "pods", scope) {
		return nil, fail(403, "未授权访问该容器")
	}
	k, _, _, err := s.dial(raw)
	if err != nil {
		return nil, fail(422, err.Error())
	}
	uid, err := identity(ctx, k)
	if err != nil || uid != c.UID {
		return nil, fail(409, "无法确认目标集群身份")
	}
	pods := k.CoreV1().Pods(ns)
	pod, err := pods.Get(ctx, name, meta.GetOptions{})
	if err != nil {
		return nil, remoteError(err)
	}
	if string(pod.UID) != id {
		return nil, fail(409, "Pod 已重建，请刷新列表")
	}
	found := false
	for _, ct := range pod.Spec.Containers {
		if ct.Name == container {
			found = true
		}
	}
	if !found {
		return nil, fail(400, "容器不存在")
	}
	if action == "logs" {
		lines, err := strconv.ParseInt(r.QueryParameter("lines"), 10, 64)
		if err != nil || lines < 1 || lines > 1000 {
			return nil, fail(400, "日志范围为 1 至 1000 行")
		}
		if r.QueryParameter("follow") == "true" {
			if r.QueryParameter("previous") == "true" {
				return nil, fail(400, "上次运行不支持跟随")
			}
			stream, e := pods.GetLogs(name, &core.PodLogOptions{Container: container, TailLines: &lines, Follow: true, Timestamps: true}).Stream(ctx)
			if e != nil {
				return nil, remoteError(e)
			}
			defer stream.Close()
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Accel-Buffering", "no")
			w.WriteHeader(200)
			w.Flush()
			buf := make([]byte, 16384)
			for {
				n, err := stream.Read(buf)
				if n > 0 {
					if _, writeErr := w.Write(buf[:n]); writeErr != nil {
						break
					}
					w.Flush()
				}
				if err != nil {
					break
				}
			}
			return nil, nil
		}
		limit := int64(256 << 10)
		stream, e := pods.GetLogs(name, &core.PodLogOptions{Container: container, TailLines: &lines, LimitBytes: &limit, Timestamps: true, Previous: r.QueryParameter("previous") == "true"}).Stream(ctx)
		if e != nil {
			if strings.Contains(e.Error(), "BadRequest") || strings.Contains(e.Error(), "previous terminated") {
				return nil, fail(400, "该容器无对应日志")
			}
			return nil, remoteError(e)
		}
		defer stream.Close()
		data, e := io.ReadAll(io.LimitReader(stream, limit))
		if e != nil {
			return nil, fail(502, "读取日志中断")
		}
		return map[string]interface{}{"text": string(data), "limited": int64(len(data)) >= limit}, nil
	}
	if pod.Status.Phase != core.PodRunning || pod.DeletionTimestamp != nil {
		return nil, fail(409, "仅允许进入运行中的 Pod")
	}
	shell := r.QueryParameter("shell")
	if shell != "sh" && shell != "bash" {
		return nil, fail(400, "不支持此 shell")
	}
	cfg, _, err := parse(raw)
	if err != nil {
		return nil, fail(422, err.Error())
	}
	target := k.CoreV1().RESTClient().Post().Namespace(ns).Resource("pods").Name(name).SubResource("exec").VersionedParams(&core.PodExecOptions{Container: container, Command: []string{shell}, Stdin: true, Stdout: true, TTY: true}, scheme.ParameterCodec).URL()
	upgrader := websocket.Upgrader{}
	conn, err := upgrader.Upgrade(w.ResponseWriter, r.Request, nil)
	if err != nil {
		return nil, nil
	}
	ok := terminal.StreamNative(r.Request.Context(), cfg, target, conn)
	klog.InfoS("Native terminal closed", "cluster", c.UID, "podUID", id, "container", container, "success", ok)
	return nil, nil
}
