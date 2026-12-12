package main

import (
	"go/ast"
	"go/token"
	"os"
	"strings"
)

// Cross-check the exact text used by the spec reader against the parsed
// declaration. A matching initializer in a comment is insufficient.
func routeDeclaration(path string) string {
	source, err := os.ReadFile(path)
	if err != nil {
		panic(err)
	}
	const prefix = "var routes = []route{"
	_, body, ok := strings.Cut(string(source), prefix)
	table, _, end := strings.Cut(body, "\n}")
	if !ok || !end {
		panic("missing route initializer")
	}
	return prefix + table + "\n}"
}

// The proof has two rules. The first routes a decoded absolute, clean
// path to exactly the first matching callback. The second emits its
// result only on the success edge of both reads and the decoder.
// Go's zero value for Decision.Allow and answer.Allow is false.
func authz() {
	const policy = "internal/authz/policy.go"
	const server = "internal/authz/server.go"
	const dispatch = `package authz
	type Request struct { Method string; URI string; Body []byte }
	type Decision struct { Allow bool; Reason string }
	func deny(format string,a ...any) Decision {
		return Decision{Reason:"vesper: "+fmt.Sprintf(format,a...)+" (ADR 0010)"}
	}
	var allow=Decision{Allow:true}
	func Decide(req Request) Decision {
		u,err:=url.ParseRequestURI(req.URI)
		if err!=nil || u.Host!="" || u.Scheme!="" || !strings.HasPrefix(u.Path,"/"){return deny("the request URI is not a plain path")}
		p:=u.Path
		if path.Clean(p)!=p{return deny("the request path is not in its canonical form")}
		if m:=versionPrefix.FindString(p);m!=""{
			p="/"+strings.TrimPrefix(p,m)
			if p=="/"{return deny("%s %s is not on the list of allowed Docker API routes",req.Method,u.Path)}
		}
		for _,rt:=range routes{
			if !slices.Contains(rt.methods, req.Method)||!rt.path.MatchString(p){continue}
			if rt.check==nil{return allow}
			return rt.check(u,req.Body)
		}
		return deny("%s %s is not on the list of allowed Docker API routes",req.Method,p)
	}
	` + "const seg = `[^/]+`\nvar versionPrefix=regexp.MustCompile(`^/v[0-9]+(\\.[0-9]+)*(/|$)`)\n" +
		"func r(methods,pattern string,c check)route{return route{methods:strings.Fields(methods),path:regexp.MustCompile(`^`+pattern+`$`),check:c}}"
	const request = `package authz
	const maxMessage=4<<20
	type message struct{RequestMethod string;RequestUri string;RequestBody []byte;ResponseStatusCode int}
	type answer struct { Allow bool; Msg string ` + "`json:\",omitempty\"`" + `; Err string ` + "`json:\",omitempty\"`" + ` }
	func Handler(logf func(format string,a ...any)) http.Handler{
		mux:=http.NewServeMux()
		reply:=func(w http.ResponseWriter,v any){
			w.Header().Set("Content-Type","application/vnd.docker.plugins.v1+json")
			_=json.NewEncoder(w).Encode(v)
		}
		mux.HandleFunc("/Plugin.Activate",func(w http.ResponseWriter,_ *http.Request){reply(w,map[string][]string{"Implements":{"authz"}})})
		mux.HandleFunc("/AuthZPlugin.AuthZReq",func(w http.ResponseWriter,r *http.Request){
			var m message
			raw,err:=io.ReadAll(io.LimitReader(r.Body,maxMessage+1))
			if err==nil && len(raw)>maxMessage{err=fmt.Errorf("message over %d bytes",maxMessage)}
			if err==nil{err=json.Unmarshal(raw,&m)}
			if err!=nil{
				logf("DENY unreadable message from dockerd: %v",err)
				reply(w,answer{Msg:"vesper: the authorisation plugin could not read the request (ADR 0010)"})
				return
			}
			d:=Decide(Request{Method:m.RequestMethod,URI:m.RequestUri,Body:m.RequestBody})
			if !d.Allow{logf("DENY %s %s: %s",clean(m.RequestMethod,16),clean(pathOnly(m.RequestUri),200),d.Reason)}
			reply(w,answer{Allow:d.Allow,Msg:d.Reason})
		})
		mux.HandleFunc("/AuthZPlugin.AuthZRes",func(w http.ResponseWriter,r *http.Request){})
		return mux
	}`
	const pkg = "package authz"
	check([]string{policy, server, "internal/authz/defaultruntime.go", "internal/authz/honesty.go", "internal/authz/store.go"},
		[]string{dispatch + "\n" + routeDeclaration(policy), request, pkg, pkg, pkg}, []mutation{
			{server, "maxMessage+1", "maxMessage"},
			{server, "len(raw) > maxMessage", "len(raw) >= maxMessage"},
			{server, "err = json.Unmarshal(raw, &m)", "_ = json.Unmarshal(raw, &m)"},
			{server, "answer{Msg:", "answer{Allow:true,Msg:"},
			{server, "Allow: d.Allow", "Allow: true"},
			{policy, "u.Scheme != \"\"", "false"},
			{policy, "path.Clean(p) != p", "false"},
			{policy, "!slices.Contains(rt.methods, req.Method)", "false"},
			{policy, "return rt.check(u, req.Body)", "continue"},
			{policy, `" (ADR 0010)"}`, `" (ADR 0010)",Allow:true}`},
			{policy, "func Decide(req Request) Decision {", "func Decide(req Request) Decision { routes = nil;"},
			{policy, "pattern + `$`", "pattern + ``"},
		}, authzScope)
}

// Reject aliases or modifications of the ordered table anywhere in
// the Linux package. Only the literal registration of AuthZRes may be
// abstracted, and that closure cannot capture the reply or mux for reuse
// on AuthZReq except for its own response.
func authzScope(file *ast.File) bool {
	for _, imp := range file.Imports {
		if imp.Name != nil {
			return false
		}
		switch imp.Path.Value {
		case `"encoding/json"`, `"errors"`, `"fmt"`, `"io"`, `"net/http"`, `"net/url"`, `"os"`, `"path"`, `"path/filepath"`, `"regexp"`, `"slices"`, `"strings"`,
			`"github.com/cityhunteur/vesper/shim/internal/dockersock"`, `"github.com/cityhunteur/vesper/shim/internal/volumes"`:
		default:
			return false
		}
	}
	for _, decl := range file.Decls {
		f, _ := decl.(*ast.FuncDecl)
		for node := range ast.Preorder(decl) {
			id, ok := node.(*ast.Ident)
			if !ok || id.Name != "routes" {
				continue
			}
			if f != nil && f.Name.Name == "Decide" {
				continue
			}
			g, ok := decl.(*ast.GenDecl)
			if !ok || g.Tok != token.VAR || !strings.HasPrefix(canonical(g), "var routes = []route{") || strings.Count(canonical(g), "routes") != 1 {
				return false
			}
		}
		if f == nil || f.Name.Name != "Handler" {
			continue
		}
		if len(f.Body.List) != 6 {
			return false
		}
		s, ok := f.Body.List[4].(*ast.ExprStmt)
		if !ok {
			return false
		}
		c, ok := s.X.(*ast.CallExpr)
		if !ok || len(c.Args) != 2 {
			return false
		}
		lit, ok := c.Args[1].(*ast.FuncLit)
		if !ok {
			return false
		}
		replies := 0
		for node := range ast.Preorder(lit.Body) {
			if id, ok := node.(*ast.Ident); ok && id.Name == "mux" {
				return false
			}
			if id, ok := node.(*ast.Ident); ok && id.Name == "reply" {
				replies++
			}
		}
		if replies != 1 || len(lit.Body.List) == 0 || canonical(lit.Body.List[len(lit.Body.List)-1]) != "reply(w, answer{Allow: true})" {
			return false
		}
		lit.Body.List = nil
	}
	return true
}
