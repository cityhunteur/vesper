package main

// A Linux worker can serve only through the checked function. Capture the
// entire path from the kernel reads through descriptor adoption. Failure
// exits the process. This does not rely on how the worker was invoked.
func worker() {
	const mainFile = "cmd/vesper-docker-ro/main.go"
	const linuxFile = "cmd/vesper-docker-ro/dump_linux.go"
	check([]string{mainFile, linuxFile, "cmd/vesper-docker-ro/identity.go"}, []string{`package main
    import (
        "fmt"
        "net"
        "os"
        "os/exec"
        "syscall"
        "time"
        "github.com/cityhunteur/vesper/shim/internal/dockerro"
    )
    func worker(upstream string) {
        if err:=prepareWorker(upstream);err!=nil{fail(err)}
        l,err:=net.FileListener(os.NewFile(3,"listener"))
        if err!=nil{fail(err)}
        fail(dockerro.Serve(l,upstream))
    }
    func fail(err error){
        fmt.Fprintf(os.Stderr,"vesper-docker-ro: %v\n",err)
        os.Exit(1)
    }`, `package main
    import ("errors";"fmt";"golang.org/x/sys/unix")
    func prepareWorker(upstream string) error {
        if err:=unix.Prctl(unix.PR_SET_DUMPABLE,0,0,0,0);err!=nil {
            return fmt.Errorf("disable worker dumps: %w",err)
        }
        var st unix.Stat_t
        if err:=unix.Stat(upstream,&st);err!=nil{return fmt.Errorf("stat Docker socket: %w",err)}
        if st.Mode&unix.S_IFMT != unix.S_IFSOCK{return errors.New("Docker upstream is not a socket")}
        groups,err:=unix.Getgroups()
        if err!=nil{return fmt.Errorf("worker groups: %w",err)}
        r,e,s:=unix.Getresuid()
        g,eg,sg:=unix.Getresgid()
        if len(groups)==0 || !workerIdentity(r,e,s,g,eg,sg,len(groups),groups[0],int(st.Gid)){
            return errors.New("unexpected Docker worker credentials")
        }
        return nil
    }`, `package main`}, []mutation{
		{mainFile, "if err := prepareWorker(upstream); err != nil", "if err := prepareWorker(upstream); false"},
		{mainFile, "os.Exit(1)", "return"},
		{mainFile, "worker(up)", "dockerro.Serve(nil, up)"},
		{linuxFile, "PR_SET_DUMPABLE, 0", "PR_SET_DUMPABLE, 1"},
		{linuxFile, "groups[0]", "int(st.Gid)"},
		{linuxFile, "r, e, s, g, eg, sg", "r, e, s, g, eg, g"},
	})
}
