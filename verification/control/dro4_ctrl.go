package main

import (
	"go/ast"
	"strings"
)

// T-DRO-4 non-starvation of finite slots by gone stream clients: verify
// dockerro.ServeHTTP cancels upstream within DefaultGrace (30s) after client
// disconnect and releases h.streams via defer, and relay.serve tears down a
// stuck client within upstreamCloseGrace (1s) after upstream EOF before freeing
// its slot.
func dro4() {
	const (
		dro   = "internal/dockerro/dockerro.go"
		relay = "internal/dockersock/relay/relay.go"
	)

	check(
		[]string{dro, relay},
		[]string{"package dockerro", "package relay"},
		[]mutation{
			{dro, `DefaultGrace = 30 * time.Second`, `DefaultGrace = 0`},
			{dro, "case <-time.After(h.grace()):\n\t\t\tcancel()", "case <-time.After(h.grace()):"},
			{dro, `defer func() { <-h.streams }()`, `_ = h.streams`},
			{relay, `var upstreamCloseGrace = time.Second`, `var upstreamCloseGrace = time.Hour`},
			{relay, "case <-t.C:\n\t\t\t\t\t_ = c.Close()\n\t\t\t\t\t_ = u.Close()\n\t\t\t\t\t<-clientDone", "case <-t.C:\n\t\t\t\t\t<-clientDone"},
			{relay, `defer func() { <-r.slots }()`, `_ = r.slots`},
		},
		func(f *ast.File) bool {
			switch f.Name.Name {
			case "dockerro":
				var sawConst, sawServe bool
				for _, d := range f.Decls {
					if gd, ok := d.(*ast.GenDecl); ok && strings.Contains(canonical(gd), "DefaultGrace = 30 * time.Second") {
						sawConst = true
					}
					fn, ok := d.(*ast.FuncDecl)
					if !ok || fn.Name.Name != "ServeHTTP" {
						continue
					}
					body := canonical(fn)
					sawServe = strings.Contains(body, "case h.streams <- struct{}{}:") &&
						strings.Contains(body, "<-h.streams") &&
						strings.Contains(body, "ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))") &&
						strings.Contains(body, "case <-r.Context().Done():") &&
						strings.Contains(body, "case <-time.After(h.grace()):\n\t\t\tcancel()") &&
						strings.Contains(body, "SetWriteDeadline(time.Now().Add(60 * time.Second))")
				}
				return sawConst && sawServe
			case "relay":
				var sawGrace, sawServe bool
				for _, d := range f.Decls {
					if gd, ok := d.(*ast.GenDecl); ok && strings.Contains(canonical(gd), "var upstreamCloseGrace = time.Second") {
						sawGrace = true
					}
					fn, ok := d.(*ast.FuncDecl)
					if !ok || fn.Name.Name != "serve" {
						continue
					}
					body := canonical(fn)
					sawServe = strings.Contains(body, "<-r.slots") &&
						strings.Contains(body, "t := time.NewTimer(upstreamCloseGrace)") &&
						strings.Contains(body, "case <-t.C:\n\t\t\t\t\t_ = c.Close()\n\t\t\t\t\t_ = u.Close()\n\t\t\t\t\t<-clientDone")
				}
				return sawGrace && sawServe
			}
			return true
		},
	)
}
