package main

import (
	"go/ast"
	"go/token"
)

// The policy-table check binds the anchored route regexp to the spec.
// The Gobra theorem establishes the meaning of forward. T-DRO-2's use
// analysis independently restricts all outgoing request capabilities.
func forward() {
	const src = "internal/dockerro/dockerro.go"
	const rule = `package dockerro
    func Allowed(method,p string)bool{
        if p=="" || strings.ContainsAny(p,"%\\") || path.Clean(p)!=p{return false}
        if m:=version.FindStringSubmatch(p);m!=nil{p=m[1]}
        return allowed.MatchString(method+" "+p)
    }
    func (h *Handler) init(){
        h.streams=make(chan struct{},MaxStreams)
        h.client=&http.Client{CheckRedirect:func(*http.Request, []*http.Request)error{return http.ErrUseLastResponse},Transport:&http.Transport{
            DialContext:func(ctx context.Context,_,_ string)(net.Conn,error){
                return (&net.Dialer{Timeout:5*time.Second}).DialContext(ctx,"unix",h.Upstream)
            },
            DisableCompression:true, MaxIdleConns:8, IdleConnTimeout:30*time.Second, ResponseHeaderTimeout:60*time.Second,
        }}
    }
    ` + "var version = regexp.MustCompile(`^/v[0-9]+\\.[0-9]+(/.*)$`)\n"
	check([]string{src}, []string{rule}, []mutation{
		{src, "path.Clean(p) != p", "false"},
		{src, "Allowed(r.Method, p)", "true"},
		{src, "case forward:", "case refuseRoute:"},
		{src, `u := "http://docker" + p`, `u := "http://docker" + "/other"`},
		{src, `u += "?" + r.URL.RawQuery`, `u += r.URL.RawQuery`},
		{src, "return http.ErrUseLastResponse", "return nil"},
		{src, "defer cancel()", `defer cancel(); r.Method = "HEAD"`},
		{src, "u, nil)", "u, r.Body)"},
	}, forwarding)
}

// All exits except the unique forward case terminate the handler. No
// fallthrough or goto is possible (checked again in upgrade.go).
func admissionGuard(st ast.Stmt) bool {
	sw, ok := st.(*ast.SwitchStmt)
	if !ok || sw.Init != nil || sw.Tag == nil || canonical(sw.Tag) != `admission(r.Method, Allowed(r.Method, p), r.ContentLength, len(r.TransferEncoding), r.Header.Get("Upgrade"))` {
		return false
	}
	success, otherwise := 0, 0
	for _, item := range sw.Body.List {
		c := item.(*ast.CaseClause)
		if len(c.List) == 1 && canonical(c.List[0]) == "forward" {
			if len(c.Body) != 0 {
				return false
			}
			success++
			continue
		}
		if len(c.List) == 0 {
			otherwise++
		}
		if len(c.Body) == 0 || canonical(c.Body[len(c.Body)-1]) != "return" {
			return false
		}
	}
	return success == 1 && otherwise == 1
}

func forwarding(f *ast.File) bool {
	var stmts []ast.Stmt
	for _, decl := range f.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "ServeHTTP" {
			if stmts != nil || fn.Body == nil {
				return false
			}
			stmts = fn.Body.List
		}
	}
	if len(stmts) < 6 || canonical(stmts[0]) != "h.once.Do(h.init)" ||
		canonical(stmts[1]) != "p := r.URL.EscapedPath()" || !admissionGuard(stmts[2]) ||
		canonical(stmts[4]) != `u := "http://docker" + p` ||
		canonical(stmts[5]) != "if r.URL.RawQuery != \"\" {\n\tu += \"?\" + r.URL.RawQuery\n}" {
		return false
	}

	// Track definitions, writes, address escapes and shadowing. For each
	// assignment the entire left side is checked, including selectors.
	expected := map[string]int{"p := r.URL.EscapedPath()": 1, `u := "http://docker" + p`: 1, `u += "?" + r.URL.RawQuery`: 1}
	protected := map[string]bool{"r": true, "p": true, "u": true, "h": true, "forward": true, "Allowed": true, "admission": true, "allowed": true, "version": true}
	for _, st := range stmts {
		for node := range ast.Preorder(st) {
			switch n := node.(type) {
			case *ast.AssignStmt:
				for _, lhs := range n.Lhs {
					for part := range ast.Preorder(lhs) {
						if id, ok := part.(*ast.Ident); ok && protected[id.Name] {
							text := canonical(n)
							if expected[text] != 1 {
								return false
							}
							expected[text]--
						}
					}
				}
			case *ast.UnaryExpr:
				if n.Op == token.AND {
					return false
				}
			case *ast.IncDecStmt, *ast.BranchStmt, *ast.DeclStmt:
				return false
			case *ast.RangeStmt:
				for _, x := range []ast.Expr{n.Key, n.Value} {
					if x != nil && protected[canonical(x)] {
						return false
					}
				}
			case *ast.FuncLit:
				if len(n.Type.Params.List) > 0 || n.Type.Results != nil {
					return false
				}
			}
		}
	}
	// Exactly one read of the HTTP client outside its initialization,
	// one construction with nil body and one top-level send in order.
	created, sent := false, false
	for _, st := range stmts[6:] {
		switch canonical(st) {
		case "out, err := http.NewRequestWithContext(ctx, r.Method, u, nil)":
			if created {
				return false
			}
			created = true
		case "resp, err := h.client.Do(out)":
			if !created || sent {
				return false
			}
			sent = true
		}
	}
	counts := map[string]int{}
	for node := range ast.Preorder(f) {
		if id, ok := node.(*ast.Ident); ok {
			counts[id.Name]++
		}
	}
	return sent && counts["allowed"] == 2 && counts["version"] == 3 && counts["client"] == 3
}
