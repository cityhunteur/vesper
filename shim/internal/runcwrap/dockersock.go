package runcwrap

import (
	"encoding/json"

	"github.com/cityhunteur/vesper/shim/internal/dockersock"
)

// SwapDockerSocket changes every mount of dockerd's socket in a runc config to the read-only view of Docker's API
// (D-127): a container that binds /var/run/docker.sock gets a socket that answers a short list of GET requests, in
// place of one that a remapped container cannot open at all. It returns the config unchanged and 0 when there is no
// such mount. Every other byte of meaning in the config is kept: only the source strings are replaced.
func SwapDockerSocket(config []byte) ([]byte, int, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(config, &doc); err != nil {
		return nil, 0, err
	}
	raw, ok := doc["mounts"]
	if !ok {
		return config, 0, nil
	}
	var mounts []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &mounts); err != nil {
		return nil, 0, err
	}
	to, err := json.Marshal(dockersock.ROSocket)
	if err != nil {
		return nil, 0, err
	}
	n := 0
	for _, m := range mounts {
		var src string
		if json.Unmarshal(m["source"], &src) == nil && dockersock.IsDockerd(src) {
			m["source"] = to
			n++
		}
	}
	if n == 0 {
		return config, 0, nil
	}
	if doc["mounts"], err = json.Marshal(mounts); err != nil {
		return nil, 0, err
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return nil, 0, err
	}
	return out, n, nil
}
