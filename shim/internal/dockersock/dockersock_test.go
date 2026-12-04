package dockersock

import "testing"

func TestIsDockerd(t *testing.T) {
	for src, want := range map[string]bool{
		"/var/run/docker.sock":            true,
		"/run/docker.sock":                true,
		"/var/run/../run/docker.sock":     true,
		"/run//docker.sock":               true,
		"":                                false,
		"docker.sock":                     false,
		"/run/docker.sock.d":              false,
		"/run/vesper/docker-ro.sock":      false,
		"/run/containerd/containerd.sock": false,
		"/Users/me/run/docker.sock":       false,
	} {
		if got := IsDockerd(src); got != want {
			t.Errorf("IsDockerd(%q) = %v, want %v", src, got, want)
		}
	}
}
