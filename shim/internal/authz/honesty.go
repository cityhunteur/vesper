package authz

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// DriveExists reports whether a vesper container already has a built root drive on disk (COR-03). Tests may override.
var DriveExists = func(id string) bool {
	if id == "" || strings.Contains(id, "/") {
		return false
	}
	_, err := os.Lstat(filepath.Join("/var/lib/vesper/state/microvm/drives", id+".ext4"))
	return err == nil
}

// ADR 0011 slice 5: routes whose answer would be silently wrong for a vesper container are refused for one. dockerd
// keeps its own copy of the container's root filesystem, which never sees the guest's writes, so `docker cp`,
// `export`, `diff` and `commit` would read or change a stale tree; `network connect` and `disconnect` would change
// a namespace the running microVM cannot follow. The container is resolved as dockerd resolves it; any other
// container is left to dockerd.

// vesperContainer names why ref is refused for operation op, or "" when it is not a vesper container. With
// filesOnly, a vesper container that has never started is allowed: its drive is built from dockerd's tree at its
// first start, so `docker create` then `docker cp` then `docker start` is honest (review of D-090).
func vesperContainer(op, ref string, filesOnly bool) string {
	if ref == "" {
		return ""
	}
	all, err := readStore()
	if errors.Is(err, errNoStore) {
		return "" // no store yet, so no vesper container either
	}
	if err != nil {
		return fmt.Sprintf("%s is refused: dockerd's container store could not be read (%v)", op, err)
	}
	c, found := resolveContainer(ref, all)
	if !found || c.runtime != VesperRuntime {
		return ""
	}
	if filesOnly && !c.started {
		// Before its first start the tree is the container's own, unless a named volume is attached (D-120) or a
		// root drive already exists from a prior Create attempt (COR-03).
		if len(c.volumes) > 0 {
			return fmt.Sprintf("%s is refused for a vesper container with a named volume: dockerd's copy of the volume is not the volume", op)
		}
		if DriveExists(c.id) {
			return fmt.Sprintf("%s is refused for a vesper container whose root drive already exists: dockerd's tree would not reach the microVM", op)
		}
		return ""
	}
	return fmt.Sprintf("%s is refused for a vesper container: dockerd's copy of its files does not see the microVM's writes", op)
}

// containerRef is the container segment of /containers/<ref>/... on a path with or without the API version.
func containerRef(u *url.URL) string {
	p := versionPrefix.ReplaceAllString(u.Path, "/")
	rest, ok := strings.CutPrefix(p, "/containers/")
	if !ok {
		return ""
	}
	ref, _, _ := strings.Cut(rest, "/")
	return ref
}

func checkContainerFiles(op string) check {
	return func(u *url.URL, _ []byte) Decision {
		if why := vesperContainer(op, containerRef(u), true); why != "" {
			return denyVesper("%s", why)
		}
		return allow
	}
}

func checkCommit(u *url.URL, _ []byte) Decision {
	if why := vesperContainer("docker commit", u.Query().Get("container"), true); why != "" {
		return denyVesper("%s", why)
	}
	return allow
}

func checkNetworkMember(u *url.URL, body []byte) Decision {
	op := "docker network connect"
	if strings.HasSuffix(u.Path, "/disconnect") {
		op = "docker network disconnect"
	}
	// dockerd passes the body only when it is JSON with a length under 1 MiB, yet decodes it in full itself: an
	// empty body here may name any container, so it is refused, as for create (review of D-090).
	if len(strings.TrimSpace(string(body))) == 0 {
		return deny("%s: the request body did not reach the authorization plugin; send it as JSON with a Content-Length under 1 MiB", op)
	}
	// Decoded as dockerd decodes it, into a struct: keys match without case and the last one wins.
	var b struct{ Container string }
	if err := json.Unmarshal(body, &b); err != nil {
		return denyVesper("%s: the request body is not readable", op)
	}
	if why := vesperContainer(op, b.Container, false); why != "" {
		return denyVesper("%s; a microVM keeps the networks it started with", strings.Replace(why, "dockerd's copy of its files does not see the microVM's writes", "its network namespace is fixed while it runs", 1))
	}
	return allow
}
