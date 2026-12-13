package main

import "go/ast"

// The listener rule assigns the pending token to exactly one of three
// exits. The reject back edge retains it. mu covers the entire check and
// update of the distinguished key. Close publishes the slot only after
// releasing the key and Once prevents duplicate release.
func capacity() {
	const src = "internal/dockerro/dockerro.go"
	const rule = `package dockerro
	const MaxConnections=64
	const MaxStreams=48
	const MaxPerClient=16
	func isStream(p string)bool{
		if m:=version.FindStringSubmatch(p);m!=nil{p=m[1]}
		return p=="/events"
	}
	func Serve(l net.Listener,upstream string)error{return ServeHandler(l,&Handler{Upstream:upstream})}
	func ServeHandler(l net.Listener,h *Handler)error{return serveWith(l,h,peerOf)}
	func serveWith(l net.Listener,h *Handler,peer func(net.Conn)string)error{
		s:=&http.Server{Handler:h,ReadHeaderTimeout:10*time.Second,IdleTimeout:60*time.Second,MaxHeaderBytes:16<<10}
		return s.Serve(&limited{Listener:l,slots:make(chan struct{},MaxConnections),peer:peer,held:map[string]int{},rejecting:make(chan struct{},MaxPerClient)})
	}
	type limited struct{ net.Listener; slots chan struct{}; peer func(net.Conn)string; mu sync.Mutex; held map[string]int; rejecting chan struct{} }
	func(l *limited) Accept()(net.Conn,error){
		l.slots<-struct{}{}
		for{
			c,err:=l.Listener.Accept()
			if err!=nil{<-l.slots;return nil,err}
			key:=""
			if l.peer!=nil{key=l.peer(c)}
			if key==""{return &slotConn{Conn:c,free:func(){<-l.slots}},nil}
			l.mu.Lock()
			over:=key==gone || l.held[key]>=MaxPerClient
			if !over{l.held[key]++}
			l.mu.Unlock()
			if over{l.reject(c);continue}
			return &slotConn{Conn:c,free:func(){
				l.mu.Lock()
				if l.held[key]--;l.held[key]<=0{delete(l.held,key)}
				l.mu.Unlock()
				<-l.slots
			}},nil
		}
	}
	type slotConn struct{net.Conn;once sync.Once;free func()}
	func(c *slotConn)Close()error{err:=c.Conn.Close();c.once.Do(c.free);return err}
	func(l *limited) reject(c net.Conn){
		select{case l.rejecting<-struct{}{}: default:_=c.Close();return}
		go func(){defer func(){<-l.rejecting}();defer c.Close()}()
	}
	`
	check([]string{src, "internal/dockerro/peer_linux.go", "internal/dockerro/admission.go"}, []string{rule, "package dockerro", "package dockerro"}, []mutation{
		{src, "MaxConnections = 64", "MaxConnections = 63"},
		{src, "MaxStreams = 48", "MaxStreams = 49"},
		{src, "MaxPerClient = 16", "MaxPerClient = 17"},
		{src, "l.held[key] >= MaxPerClient", "l.held[key] > MaxPerClient"},
		{src, "l.held[key]++", "l.held[key] += 2"},
		{src, "l.held[key]--", "l.held[key]++"},
		{src, "c.once.Do(c.free)", "c.free()"},
		{src, "defer func() { <-l.rejecting }()", "defer func() { <-l.slots }()"},
		{src, "defer func() { <-h.streams }()", "<-h.streams"},
		{src, "l.reject(c)", "<-l.slots; l.reject(c)"},
		{src, "l.mu.Lock()\n\t\tover", "l.mu.Lock(); l.mu.Unlock()\n\t\tover"},
	}, capacityEffects)
}

// T-DRO-1 checks init and the handler's control flow. Require the
// successful select to install a deferred receive, and all other
// paths to leave without starting a stream. Ignore rejection I/O
// only after the deferred release and only if it cannot refer to l.
func capacityEffects(file *ast.File) bool {

	for _, decl := range file.Decls {
		f, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		switch f.Name.Name {
		case "reject":
			if len(f.Body.List) != 2 {
				return false
			}
			g, ok := f.Body.List[1].(*ast.GoStmt)
			if !ok {
				return false
			}
			fn, ok := g.Call.Fun.(*ast.FuncLit)
			if !ok || len(fn.Body.List) < 2 {
				return false
			}
			for _, st := range fn.Body.List[2:] {
				for n := range ast.Preorder(st) {
					if id, ok := n.(*ast.Ident); ok && id.Name == "l" {
						return false
					}
				}
			}
			fn.Body.List = fn.Body.List[:2]
		case "ServeHTTP":
			if len(f.Body.List) < 4 {
				return false
			}
			cond, ok := f.Body.List[3].(*ast.IfStmt)
			if !ok || cond.Init != nil || cond.Else != nil || canonical(cond.Cond) != "isStream(p)" || len(cond.Body.List) != 1 {
				return false
			}
			sel, ok := cond.Body.List[0].(*ast.SelectStmt)
			if !ok || len(sel.Body.List) != 2 {
				return false
			}
			send, other := sel.Body.List[0].(*ast.CommClause), sel.Body.List[1].(*ast.CommClause)
			if send.Comm == nil || canonical(send.Comm) != "h.streams <- struct{}{}" || len(send.Body) != 1 ||
				canonical(send.Body[0]) != "defer func() {\n\t<-h.streams\n}()" || other.Comm != nil || len(other.Body) != 2 || canonical(other.Body[1]) != "return" {
				return false
			}

		case "Accept", "init", "Close":
			continue
		}
		effects := 0
		for n := range ast.Preorder(f.Body) {
			if x, ok := n.(*ast.SelectorExpr); ok {
				switch x.Sel.Name {
				case "held", "slots", "free", "rejecting", "streams":
					effects++
					if (f.Name.Name != "reject" || x.Sel.Name != "rejecting") && (f.Name.Name != "ServeHTTP" || x.Sel.Name != "streams") {
						return false
					}
				}
			}
		}
		if (f.Name.Name == "reject" || f.Name.Name == "ServeHTTP") && effects != 2 {
			return false
		}
	}
	return true // T-DRO-1 requires the handler itself.
}
