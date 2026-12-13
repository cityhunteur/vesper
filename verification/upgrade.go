// Check T-DRO-2 on the parsed Go handler. The only client connection
// capabilities supplied by net/http are w and r. Follow their uses,
// including closures. Unknown uses, aliases and control flow fail closed.
package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"strings"
)

func render(n ast.Node) string {
	var b bytes.Buffer
	if err := format.Node(&b, token.NewFileSet(), n); err != nil {
		panic(err)
	}
	return b.String()
}

// The argument and response objects cannot be aliased to arbitrary
// functions. An allowed expression returns only ordinary data or is
// consumed by the corresponding trusted standard library operation.
const (
	newRequest = "out, err := http.NewRequestWithContext(ctx, r.Method, u, nil)"
	roundTrip  = "resp, err := h.client.Do(out)"
	switching  = "resp.StatusCode == http.StatusSwitchingProtocols"
	sendStatus = "w.WriteHeader(resp.StatusCode)"
	controller = "rc := http.NewResponseController(w)"
)

func check(src []byte) error {
	f, err := parser.ParseFile(token.NewFileSet(), "dockerro.go", src, 0)
	if err != nil {
		return err
	}
	// Only the standard library implementations may consume these values.
	imports := map[string]bool{}
	for _, spec := range f.Imports {
		if spec.Name != nil || spec.Path.Value == `"unsafe"` || spec.Path.Value == `"reflect"` {
			return fmt.Errorf("review import")
		}
		imports[spec.Path.Value] = true
	}
	if !imports[`"net/http"`] || !imports[`"encoding/json"`] {
		return fmt.Errorf("unexpected imports")
	}
	var serve, deny *ast.FuncDecl
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok {
			switch fn.Name.Name {
			case "ServeHTTP":
				if serve != nil || fn.Recv == nil || render(fn.Recv.List[0].Type) != "*Handler" {
					return fmt.Errorf("unexpected handler")
				}
				serve = fn
			case "refuse":
				if deny != nil || fn.Recv != nil {
					return fmt.Errorf("unexpected denial function")
				}
				deny = fn
			}
		}
	}
	if serve == nil || deny == nil || serve.Body == nil || deny.Body == nil ||
		render(serve.Type) != "func(w http.ResponseWriter, r *http.Request)" ||
		render(deny.Type) != "func(w http.ResponseWriter, code int, msg string)" {
		return fmt.Errorf("review handler signatures")
	}
	// The denial sink only emits a fixed status, headers and JSON. No
	// access to a hijacker, response controller or upstream connection.
	if render(deny.Body) != `{
	w.Header().Set("Connection", "close")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": msg})
}` {
		return fmt.Errorf("review refusal sink")
	}
	// Straight line dominance: the guard is a top-level statement after
	// the sole round trip and before the sole dynamic status write.
	phase := 0
	for _, st := range serve.Body.List {
		switch render(st) {
		case newRequest:
			if phase != 0 {
				return fmt.Errorf("unexpected request creation")
			}
			phase = 1
		case roundTrip:
			if phase != 1 {
				return fmt.Errorf("unexpected round trip")
			}
			phase = 2
		case sendStatus:
			if phase != 3 {
				return fmt.Errorf("unguarded status")
			}
			phase = 4
		}
		if branch, ok := st.(*ast.IfStmt); ok && render(branch.Cond) == switching {
			if phase != 2 || branch.Init != nil || branch.Else != nil || len(branch.Body.List) != 2 || render(branch.Body.List[1]) != "return" ||
				!strings.HasPrefix(render(branch.Body.List[0]), "refuse(w, http.StatusForbidden, ") {
				return fmt.Errorf("invalid 101 guard")
			}
			phase = 3
		}
	}
	if phase != 4 {
		return fmt.Errorf("missing request, guard or status")
	}
	// Every occurrence of a capability must be consumed by a listed
	// operation. Compare complete Go expressions, never source substrings.
	allowed := map[string][]string{
		"r": {
			"r.Method", "r.ContentLength", "len(r.TransferEncoding)", "r.URL.EscapedPath()",
			"r.URL.RawQuery", `r.Header.Get("Accept")`, `r.Header.Get("Upgrade")`, "r.Context()",
		},
		"w": {
			"w.Header().Set(k, v)", sendStatus, "w.Write(buf[:n])", controller,
			"http.NewResponseController(w).SetWriteDeadline(time.Now().Add(60 * time.Second))",
		},
		"rc":   {controller, "rc.Flush()"},
		"resp": {roundTrip, "resp.Body.Close()", "resp.Body.Read(buf)", "resp.Header.Get(k)", switching, sendStatus},
		"out":  {newRequest, `out.Header.Set("Accept", a)`, `out.Header.Set("User-Agent", "vesper-docker-ro")`, roundTrip},
	}
	var bad error
	counts := map[string]int{}
	ast.PreorderStack(serve.Body, nil, func(n ast.Node, stack []ast.Node) bool {
		if bad != nil {
			return false
		}
		if _, ok := n.(*ast.BranchStmt); ok {
			bad = fmt.Errorf("unexpected control transfer")
			return false
		}
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		if (id.Name == "http" || id.Name == "refuse") && id.Obj != nil && (id.Name != "refuse" || id.Obj.Decl != deny) {
			bad = fmt.Errorf("shadowed name %s", id.Name)
			return false
		}
		uses, tracked := allowed[id.Name]
		if !tracked {
			return true
		}
		parent := stack[len(stack)-1]
		if call, ok := parent.(*ast.CallExpr); ok && id.Name == "w" && render(call.Fun) == "refuse" &&
			len(call.Args) == 3 && call.Args[0] == id && !call.Ellipsis.IsValid() {
			switch render(call.Args[1]) {
			case "http.StatusBadGateway", "http.StatusBadRequest", "http.StatusServiceUnavailable", "http.StatusForbidden":
				return true
			}
		}
		// The widest approved operation is four levels above its receiver.
		for i := len(stack) - 1; i >= 0 && i >= len(stack)-4; i-- {
			if _, ok := stack[i].(*ast.BlockStmt); ok {
				break
			}
			expr := render(stack[i])
			for _, use := range uses {
				if expr == use {
					counts[id.Name+" "+use]++
					return true
				}
			}
		}
		bad = fmt.Errorf("unapproved use of %s in %s", id.Name, render(parent))
		return false
	})
	if bad != nil {
		return bad
	}
	for _, use := range []string{"w " + sendStatus, "resp " + switching, "out " + roundTrip, "out " + newRequest} {
		if counts[use] != 1 {
			return fmt.Errorf("unexpected multiplicity for %s", use)
		}
	}
	return nil
}

func main() {
	src, err := os.ReadFile("internal/dockerro/dockerro.go")
	if err != nil {
		panic(err)
	}
	if err := check(src); err != nil {
		panic(err)
	}

	for _, m := range [][2]string{
		{switching, "resp.StatusCode != http.StatusSwitchingProtocols"},
		{"_ = rc.Flush()", "_, _, _ = rc.Hijack()"},
		{`out.Header.Set("Accept", a)`, `out.Header.Set("Upgrade", a)`},
		{"resp.Body.Read(buf)", "r.Body.Read(buf)"},
		{"defer resp.Body.Close()", "alias := resp.Body; defer alias.Close()"},
	} {
		mutated := bytes.ReplaceAll(src, []byte(m[0]), []byte(m[1]))
		if bytes.Equal(src, mutated) {
			panic("missing mutation site " + m[0])
		}
		if _, err := parser.ParseFile(token.NewFileSet(), "mutant.go", mutated, 0); err != nil {
			panic(err)
		}
		if check(mutated) == nil {
			panic("missed mutation of " + m[0])
		}
	}
	fmt.Printf("T-DRO-2 handler %x, rejected five protocol mutations\n", sha256.Sum256(src))
}
