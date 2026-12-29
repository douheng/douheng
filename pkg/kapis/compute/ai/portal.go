// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package ai

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emicklei/go-restful/v3"
	v1 "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	auth "kubesphere.io/kubesphere/pkg/apiserver/authorization/authorizer"
	req "kubesphere.io/kubesphere/pkg/apiserver/request"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func nonce() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
func signature(key []byte, host, payload string) string {
	m := hmac.New(sha256.New, key)
	fmt.Fprintf(m, "studio-launch-v1|%s|%s", host, payload)
	return hex.EncodeToString(m.Sum(nil))
}
func registerPortal(ws *restful.WebService, api client.Client, a auth.Authorizer) {
	ws.Route(ws.POST("/namespaces/{namespace}/sessions/{name}").To(func(r *restful.Request, w *restful.Response) {
		ctx := r.Request.Context()
		user, ok := req.UserFrom(ctx)
		ns, name := r.PathParameter("namespace"), r.PathParameter("name")
		if !ok || a == nil || !enabled(r, api, ns) {
			w.WriteErrorString(403, "项目不可用")
			return
		}
		// Opening a shell requires write-level instance permission, not merely visibility.
		d, _, err := a.Authorize(auth.AttributesRecord{User: user, Verb: "update", Resource: "developmentinstances", Name: name, APIGroup: group, APIVersion: "v1alpha1", ResourceScope: req.NamespaceScope, ResourceRequest: true, Namespace: ns})
		if err != nil || d != auth.DecisionAllow {
			w.WriteErrorString(403, "需要此实例的管理权限")
			return
		}
		o := obj(studio, ns, name)
		cfg, err := loadSettings(ctx, api)
		if err != nil || !cfg.Proxy || api.Get(ctx, client.ObjectKeyFromObject(o), o) != nil || o.GetDeletionTimestamp() != nil || !current(o) || status(o, "phase") != "Ready" || status(o, "access") != "portal" || string(o.GetUID()) != r.QueryParameter("uid") {
			w.WriteErrorString(409, "实例未就绪或访问配置已变更")
			return
		}
		host := "dev-" + string(o.GetUID()) + "." + cfg.Domain
		secret := &v1.Secret{}
		if status(o, "endpoint") != "https://"+host || api.Get(ctx, client.ObjectKey{Namespace: ns, Name: "dev-" + name}, secret) != nil || !meta.IsControlledBy(secret, o) || len(secret.Data["password"]) < 32 {
			w.WriteErrorString(409, "请等待实例同步")
			return
		}
		payload := strconv.FormatInt(time.Now().Add(45*time.Second).Unix(), 10) + "." + nonce()
		w.Header().Set("Cache-Control", "no-store")
		w.WriteEntity(map[string]string{"endpoint": "https://" + host, "ticket": payload + "." + signature(secret.Data["password"], host, payload)})
	}))
}

// Each instance has a distinct HTTPS origin. No platform cookie or token is sent to the IDE.
func portal(host string, key []byte, target *url.URL) http.Handler {
	proxy := httputil.NewSingleHostReverseProxy(target)
	var mu sync.Mutex
	sessions := map[string]int64{}
	const cookie = "__Host-dh-studio"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if host == "" || r.Host != host || len(key) < 32 {
			http.Error(w, "Invalid host", 403)
			return
		}
		now := time.Now().Unix()
		opening := r.URL.Path == "/_ps/open" && r.Method == "POST"
		var token string
		if opening {
			r.Body = http.MaxBytesReader(w, r.Body, 2048)
			token = r.PostFormValue("ticket")
		}
		mu.Lock()
		for id, t := range sessions {
			if t <= now {
				delete(sessions, id)
			}
		}
		if opening {
			defer mu.Unlock()
			parts := strings.Split(token, ".")
			exp, _ := strconv.ParseInt(parts[0], 10, 64)
			if len(parts) != 3 || exp <= now || exp > now+60 || sessions[token] != 0 || !hmac.Equal([]byte(parts[2]), []byte(signature(key, host, parts[0]+"."+parts[1]))) {
				http.Error(w, "连接已过期，请从算力中心重新打开", 403)
				return
			}
			sessions[token] = exp
			id := nonce()
			sessions[id] = now + 3600
			http.SetCookie(w, &http.Cookie{Name: cookie, Value: id, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 3600})
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		c, err := r.Cookie(cookie)
		valid := err == nil && len(c.Value) == 64 && sessions[c.Value] > now
		mu.Unlock()
		origin := r.Header.Get("Origin")
		if !valid || origin != "" && origin != "https://"+host || origin == "" && (r.Method != "GET" && r.Method != "HEAD" || r.Header.Get("Upgrade") != "") {
			http.Error(w, "请从算力中心打开实例", 403)
			return
		}
		cookies := r.Cookies()
		r.Header.Del("Cookie")
		r.Header.Del("Authorization")
		for _, c := range cookies {
			if c.Name != cookie {
				r.AddCookie(c)
			}
		}
		proxy.ServeHTTP(w, r)
	})
}
func ServePortal() error {
	target, _ := url.Parse("http://127.0.0.1:8888")
	return (&http.Server{Addr: ":8889", ReadTimeout: 30 * time.Second, ReadHeaderTimeout: 10 * time.Second, Handler: portal(os.Getenv("STUDIO_HOST"), []byte(os.Getenv("STUDIO_KEY")), target)}).ListenAndServe()
}
