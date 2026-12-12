// Bind the warm-guest transition proof to the control handler. This checker
// accepts a restricted Go control flow. It trusts the standard library, the
// private tmpfs operations and the noninterference of guest setup (TCB-7).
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

func render(n ast.Node) string {
	var buf bytes.Buffer
	if err := format.Node(&buf, token.NewFileSet(), n); err != nil {
		panic(err)
	}
	return buf.String()
}

// Match complete adjacent statements, ignoring comments and formatting.
func matches(stmts []ast.Stmt, pattern string, exact bool) bool {
	f, err := parser.ParseFile(token.NewFileSet(), "", "package main; func f(){"+pattern+"}", 0)
	if err != nil {
		panic(err)
	}
	want := f.Decls[0].(*ast.FuncDecl).Body
	if len(stmts) < len(want.List) || exact && len(stmts) != len(want.List) {
		return false
	}
	return render(&ast.BlockStmt{List: stmts[:len(want.List)]}) == render(want)
}

func check(src map[string]string) error {
	fn := map[string][]ast.Stmt{}
	uses := map[string]int{}
	for name, text := range src {
		f, err := parser.ParseFile(token.NewFileSet(), name, text, 0)
		if err != nil {
			return err
		}
		for _, decl := range f.Decls {
			d, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			if _, exists := fn[d.Name.Name]; exists {
				return fmt.Errorf("ambiguous function %s", d.Name)
			}
			fn[d.Name.Name] = d.Body.List
			for node := range ast.Preorder(d.Body) {
				switch n := node.(type) {
				case *ast.SelectorExpr:
					uses[n.Sel.Name]++
				case *ast.BranchStmt:
					if n.Tok == token.GOTO || n.Tok == token.FALLTHROUGH {
						return fmt.Errorf("unexpected control transfer")
					}
				}
			}
		}
	}
	for field, n := range map[string]int{"pending": 4, "markers": 3, "warmStandby": 3, "arm": 1, "configure": 1, "attempt": 1, "handleRun": 1} {
		if uses[field] != n {
			return fmt.Errorf("review uses of %s (%d)", field, uses[field])
		}
	}
	// The modeled operations are exclusive create, close and atomic link.
	for name, body := range map[string]string{
		"claim": `f,err:=os.OpenFile(c.lock,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0o600)
			if err!=nil{return fmt.Errorf("configure already claimed: %w",err)}
			return f.Close()`,
		"publish": `if err:=os.Link(c.lock,c.ready);err!=nil{return fmt.Errorf("publish configured marker: %w",err)}
			return nil`,
		"guestConfiguration": `return configuration{lock: configureLockPath, ready: configuredPath}`,
		"arm": `if _,err:=os.Stat(c.ready); !os.IsNotExist(err){return fmt.Errorf("cannot establish an unconfigured guest")}
			if err:=c.claim();err!=nil{return err}
			s.markers=c
			s.pending=true
			return nil`,
		"configure": `s.cfgMu.Lock()
			defer s.cfgMu.Unlock()
			if !s.warmStandby{return fmt.Errorf("not-a-warm-guest")}
			c:=s.markers
			c.personalize=func() error{return readConfiguration(fields,br)}
			granted,err:=c.attempt(&s.pending)
			if !granted{return fmt.Errorf("configure already claimed")}
			return err`,
		"fileExists": `_, err := os.Stat(path); return err==nil`,
	} {
		if !matches(fn[name], body, true) {
			return fmt.Errorf("unconfirmed operation %s", name)
		}
	}
	boot := fn["serveControl"]
	if len(boot) < 5 || !matches(boot[2:], `srv:=&sessionServer{warmStandby:warmStandby,sessions:make(map[uint32]chan struct{})}
		if warmStandby {
			if _,err:=os.Stat(warmStandbyMarker);err!=nil{return fmt.Errorf("missing warm standby marker: %w",err)}
			if err:=srv.arm(guestConfiguration());err!=nil{return err}
		}
		lfd,err:=listenVsock(vsockControlPort,64,false)`, false) {
		return fmt.Errorf("claim must precede listener")
	}
	control := fn["handleControl"]
	if !matches(control, `defer conn.Close()
		br:=bufio.NewReader(conn)
		line,err:=br.ReadString('\n')
		fields:=strings.Fields(line)
		if len(fields)>0 && fields[0]=="CONFIGURE" {
			if err!=nil{fields=fields[:1]}
			if cerr:=s.configure(fields,br);cerr!=nil{
				s.logTTY("VESPER-CONFIGURE-ERROR %v",cerr)
				writeFail(conn,"configure",cerr.Error())
				return
			}
			_,_=fmt.Fprintln(conn,"OK")
			return
		}`, false) {
		return fmt.Errorf("unexpected configuration dispatch")
	}
	for _, st := range control {
		sw, ok := st.(*ast.SwitchStmt)
		if !ok || render(sw.Tag) != "op" {
			continue
		}
		for _, node := range sw.Body.List {
			cl := node.(*ast.CaseClause)
			if len(cl.List) != 2 || render(cl.List[0]) != `"RUN"` || render(cl.List[1]) != `"EXEC"` {
				continue
			}
			if matches(cl.Body, `ready:=configuredPath
				if s.warmStandby { ready=s.markers.ready }
				if !mayStart(s.warmStandby||fileExists(warmStandbyMarker),fileExists(ready)){
					writeFail(conn,"start","guest-not-configured")
					return
				}`, false) && render(cl.Body[len(cl.Body)-1]) == "s.handleRun(conn, br, op, port, dir, int(arg3), arg4 == 1)" {
				return nil
			}
		}
	}
	return fmt.Errorf("unguarded RUN or EXEC")
}

func main() {
	src := map[string]string{}
	for _, name := range []string{"configure_linux.go", "serve_linux.go", "markers.go"} {
		b, err := os.ReadFile("cmd/vesper-console/" + name)
		if err != nil {
			panic(err)
		}
		src[name] = string(b)
	}
	if err := check(src); err != nil {
		panic(err)
	}
	for _, change := range [][2]string{
		{"if warmStandby {", "if false {"},
		{"defer s.cfgMu.Unlock()", "s.cfgMu.Unlock()"},
		{"s.pending = true", "s.pending = false"},
		{"if !mayStart(", "if mayStart("},
	} {
		const name = "serve_linux.go"
		before := src[name]
		src[name] = strings.Replace(before, change[0], change[1], 1)
		if check(src) == nil {
			panic("missed mutation " + change[0])
		}
		src[name] = before
	}
	fmt.Println("T-SHM-1 dispatch checked, four mutations rejected")
}
