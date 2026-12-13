package main

import (
	"go/ast"
	"strings"
)

// T-UNFS-1 Go sandbox confinement check: verify the exact 26 unconditionally
// denied syscalls, clone3 -> ENOSYS, setns -> EPERM, CLONE_NEWUSER -> EPERM,
// wrong AUDIT_ARCH -> EPERM, and x32 bit -> EPERM in seccomp_linux.go.
func unfs1() {
	const sec = "internal/unfs/seccomp_linux.go"
	const secRule = `package unfs
	var denied = []uintptr{
		unix.SYS_KEYCTL, unix.SYS_ADD_KEY, unix.SYS_REQUEST_KEY,
		unix.SYS_IO_URING_SETUP, unix.SYS_IO_URING_ENTER, unix.SYS_IO_URING_REGISTER,
		unix.SYS_USERFAULTFD, unix.SYS_PERF_EVENT_OPEN, unix.SYS_BPF,
		unix.SYS_PTRACE, unix.SYS_PROCESS_VM_READV, unix.SYS_PROCESS_VM_WRITEV,
		unix.SYS_INIT_MODULE, unix.SYS_FINIT_MODULE, unix.SYS_DELETE_MODULE, unix.SYS_KEXEC_LOAD,
		unix.SYS_MOUNT, unix.SYS_UMOUNT2, unix.SYS_PIVOT_ROOT, unix.SYS_OPEN_TREE, unix.SYS_MOVE_MOUNT,
		unix.SYS_FSOPEN, unix.SYS_FSCONFIG, unix.SYS_FSMOUNT, unix.SYS_FSPICK, unix.SYS_MOUNT_SETATTR,
	}`

	check(
		[]string{sec},
		[]string{secRule},
		[]mutation{
			{sec, `unix.SYS_MOUNT,`, ``},
			{sec, `unix.SYS_BPF,`, ``},
			{sec, `unix.SYS_CLONE3`, `unix.SYS_GETPID`},
			{sec, `unix.SYS_SETNS`, `unix.SYS_GETPID`},
			{sec, `unix.CLONE_NEWUSER`, `0`},
			{sec, `jump(jeq, arch, 1, 0),`, `jump(jeq, arch, 0, 1),`},
		},
		func(f *ast.File) bool {
			var sawFilter, sawInstall bool
			for _, d := range f.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if !ok {
					continue
				}
				body := canonical(fn)
				switch fn.Name.Name {
				case "filter":
					sawFilter = strings.Contains(body, "jump(jeq, arch, 1, 0), stmt(ret, eperm), stmt(ld, offNr)") &&
						strings.Contains(body, "jump(jset, x32SyscallBit, 0, 1), stmt(ret, eperm)") &&
						strings.Contains(body, "jump(jeq, uint32(unix.SYS_CLONE3), 0, 1), stmt(ret, enosys), jump(jeq, uint32(unix.SYS_SETNS), 0, 1), stmt(ret, eperm), jump(jeq, uint32(unix.SYS_UNSHARE), 1, 0), jump(jeq, uint32(unix.SYS_CLONE), 0, 3), stmt(ld, offArg0), jump(jset, unix.CLONE_NEWUSER, 0, 1), stmt(ret, eperm), stmt(ret, seccompRetAllow)")
				case "installFilter":
					sawInstall = strings.Contains(body, "unix.Prctl(unix.PR_SET_SECCOMP, unix.SECCOMP_MODE_FILTER")
				}
			}
			return sawFilter && sawInstall
		},
	)
}

// T-UNFS-3 told-before-attached check: verify OpenList, AppendSeen/AppendAnchor,
// WriteList, and strict AppendSeen + tellLeaves ordering before swapFile (with
// w.end() on errNotTold and maxListGrowth rotation).
func unfs3() {
	const (
		prot   = "internal/unfs/protect.go"
		reatt  = "internal/unfs/reattach_linux.go"
		anchor = "internal/unfs/anchor_linux.go"
	)

	const protRule = `package unfs
	const (
		MaxProtectStarts = 150
		MaxProtectSwaps  = 50
	)
	func OpenList(file string) (*os.File, error) {
		return os.OpenFile(file, os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW, 0)
	}
	func AppendSeen(list *os.File, id ProtectID) error {
		if list == nil {
			return errors.New("no list")
		}
		_, err := list.Write([]byte(seenLine(id)))
		return err
	}
	func AppendAnchor(list *os.File, id ProtectID) error {
		if list == nil {
			return errors.New("no list")
		}
		_, err := list.Write([]byte(anchorLine(id)))
		return err
	}`

	check(
		[]string{prot, reatt, anchor},
		[]string{protRule, "package unfs", "package unfs"},
		[]mutation{
			{prot, `os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW`, `os.O_WRONLY|os.O_APPEND`},
			{prot, `MaxProtectStarts = 150`, `MaxProtectStarts = 300`},
			{reatt, `if err := AppendSeen(w.list, line); err != nil`, `if err := AppendSeen(w.list, line); false`},
			{reatt, `if err := w.tellLeaves(); err != nil`, `if err := w.tellLeaves(); false`},
			{reatt, `if tell && w.grown > maxListGrowth`, `if false`},
			{reatt, `if errors.Is(err, errNotTold)`, `if false`},
			{anchor, "if err := AppendSeen(w.list, line); err != nil {\n\t\t\tnotTold(err)", "if err := AppendSeen(w.list, line); false {\n\t\t\tnotTold(err)"},
			{anchor, `if err := AppendAnchor(w.list, line); err != nil`, `if err := AppendAnchor(w.list, line); false`},
		},
		func(f *ast.File) bool {
			var sawCheckOne, sawCheckChains, isProt bool
			for _, d := range f.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if !ok {
					continue
				}
				body := canonical(fn)
				switch fn.Name.Name {
				case "OpenList":
					isProt = true
				case "checkOne":
					growIdx := strings.Index(body, "if tell && w.grown > maxListGrowth {")
					tellIdx := strings.Index(body, "if err := AppendSeen(w.list, line); err != nil {")
					leavesIdx := strings.Index(body, "if err := w.tellLeaves(); err != nil {")
					swapIdx := strings.Index(body, "if beneath, err = swapFile(i, tree); err != nil {")
					endIdx := strings.Index(body, "if errors.Is(err, errNotTold) {")
					sawCheckOne = growIdx > 0 && tellIdx > growIdx && leavesIdx > tellIdx && swapIdx > leavesIdx && endIdx > swapIdx &&
						strings.Contains(body, "return fmt.Errorf(\"%w: %w\", errNotTold, err)") &&
						strings.Contains(body, "w.end()")
				case "checkChains":
					leafIdx := strings.Index(body, "leaves := leafList(w.srcs, chains)")
					seenIdx := strings.Index(body, "if err := AppendSeen(w.list, line); err != nil {")
					anchIdx := strings.Index(body, "if err := AppendAnchor(w.list, line); err != nil {")
					growIdx := strings.Index(body, "if w.grown > maxListGrowth {")
					sawCheckChains = leafIdx > 0 && seenIdx > leafIdx && anchIdx > seenIdx && growIdx > anchIdx &&
						strings.Contains(body, "notTold(err)") &&
						strings.Contains(body, "w.end()")
				}
			}
			return isProt || sawCheckOne || sawCheckChains
		},
	)
}
