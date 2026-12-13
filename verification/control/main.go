// Check the restricted Go call paths that connect external library results to
// the proof contracts. Each rule covers a whole declaration, including all
// its exits. New branches and calls require a new rule. Run from shim/.
package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"strings"
)

func canonical(d ast.Node) string {
	var b bytes.Buffer
	if err := format.Node(&b, token.NewFileSet(), d); err != nil {
		panic(err)
	}
	return b.String()
}

// The declarations are parsed as Go. Keep error paths exact too, since
// even a diagnostic argument could hide a call or a mutation.
func requires(source, rules string, extra ...func(*ast.File) bool) bool {
	file, err := parser.ParseFile(token.NewFileSet(), "source", source, 0)
	if err != nil {
		return false
	}
	rule, err := parser.ParseFile(token.NewFileSet(), "rule", rules, 0)
	if err != nil {
		panic(err)
	}
	if file.Name.Name != rule.Name.Name {
		return false
	}
	// In the worker package, the only dockerro capabilities are its socket
	// constant and the single Serve call in the checked worker declaration.
	if file.Name.Name == "main" {
		if len(file.Imports) != len(rule.Imports) {
			return false
		}
		for _, decl := range file.Decls {
			f, _ := decl.(*ast.FuncDecl)
			for node := range ast.Preorder(decl) {
				if sel, ok := node.(*ast.SelectorExpr); ok && renderPackage(sel.X) == "dockerro" {
					if sel.Sel.Name == "Socket" {
						continue
					}
					if f == nil || f.Name.Name != "worker" || sel.Sel.Name != "Serve" {
						return false
					}
				}
			}
		}
	}
	for _, validate := range extra {
		if !validate(file) {
			return false
		}
	}
	counts := map[string]int{}
	for _, decl := range file.Decls {
		counts[canonical(decl)]++
	}
	for _, decl := range rule.Decls {
		if counts[canonical(decl)] != 1 {
			return false
		}
	}
	return true
}

type mutation struct{ file, from, to string }

func check(paths []string, rules []string, mutations []mutation, extra ...func(*ast.File) bool) {
	src := map[string]string{}
	for i, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			panic(err)
		}
		src[path] = string(raw)
		if !requires(src[path], rules[i], extra...) {
			panic("unverified control flow in " + path)
		}
	}
	for _, m := range mutations {
		text := src[m.file]
		if strings.Count(text, m.from) != 1 {
			panic("stale mutation: " + m.from)
		}
		changed := strings.Replace(text, m.from, m.to, 1)
		if _, err := parser.ParseFile(token.NewFileSet(), "mutant", changed, 0); err != nil {
			panic(err)
		}
		for i, path := range paths {
			if path == m.file && requires(changed, rules[i], extra...) {
				panic("accepted mutation: " + m.from)
			}
		}
	}
	fmt.Printf("%s call paths checked, %d mutations rejected\n", os.Args[1], len(mutations))
}

func renderPackage(x ast.Expr) string {
	for {
		switch n := x.(type) {
		case *ast.ParenExpr:
			x = n.X
		case *ast.Ident:
			return n.Name
		default:
			return ""
		}
	}
}

func main() {
	switch os.Args[1] {
	case "T-AZ-1":
		authz()
	case "T-DRO-3":
		capacity()
	case "T-DRO-1":
		forward()
	case "T-DRO-5":
		worker()
	case "T-MEM-4":
		sizing()
	case "SYS-02":
		sys02()
	case "T-PRT-2":
		prt2()
	case "T-PRT-3":
		prt3()
	case "T-AZ-2":
		az2()
	case "T-AZ-3":
		az3()
	case "T-UNFS-1":
		unfs1()
	case "T-UNFS-3":
		unfs3()
	case "T-VOL-2":
		vol2()
	case "T-VOL-3":
		vol3()
	case "T-VOL-4":
		vol4()
	case "T-SHM-4":
		shm4()
	case "T-MEM-2":
		mem2()
	case "T-MEM-3":
		mem3()
	case "T-SHM-2":
		shm2()
	case "T-SHM-3":
		shm3()
	case "T-SHM-5":
		shm5()
	case "T-DRO-4":
		dro4()
	default:
		panic("unknown proof")
	}
}
