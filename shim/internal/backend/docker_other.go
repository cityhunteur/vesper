//go:build !linux

package backend

import (
	"context"
	"errors"
	"io"

	specs "github.com/opencontainers/runtime-spec/specs-go"

	"github.com/cityhunteur/vesper/shim/internal/bundle"
)

var errLinuxOnly = errors.New("the vesper runtime needs Linux")

func DataDiskInUse() bool { return false }

func ReadDockerFiles([]bundle.DockerFile) (map[string][]byte, error) { return nil, errLinuxOnly }

func (m *MicroVM) PrepareDocker(context.Context, string, string, []specs.LinuxIDMapping, []specs.LinuxIDMapping) (string, bool, error) {
	return "", false, errLinuxOnly
}

func (m *MicroVM) PrepareVolume(context.Context, string, string, []specs.LinuxIDMapping, []specs.LinuxIDMapping) (string, error) {
	return "", errLinuxOnly
}

func (m *MicroVM) RelayDockerAPI(string) (io.Closer, error) {
	return nil, errors.New("the Docker API relay needs Linux")
}

func (m *MicroVM) tryWarmLaunch(context.Context, string, string, []string) (int, bool, error) {
	return 0, false, nil
}
