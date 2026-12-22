package config

import (
	"fmt"
	"strconv"
	"strings"
)

// CheckDockerAPIVersion returns an error when v cannot be reported as the
// docker api version. It must be of the form 1.N, at least
// DockerMinAPIVersion and at most DockerAPIVersion, the highest version
// kubedock implements: clients use the lower of their own version and the
// reported one, so a higher one would make them send what kubedock does not
// handle.
func CheckDockerAPIVersion(v string) error {
	n, ok := dockerAPIMinor(v)
	if !ok {
		return fmt.Errorf("invalid docker api version %q, expected 1.N", v)
	}
	lo, _ := dockerAPIMinor(DockerMinAPIVersion)
	hi, _ := dockerAPIMinor(DockerAPIVersion)
	if n < lo || n > hi {
		return fmt.Errorf("docker api version %s is not supported, it should be between %s and %s", v, DockerMinAPIVersion, DockerAPIVersion)
	}
	return nil
}

// dockerAPIMinor returns N of a docker api version 1.N.
func dockerAPIMinor(v string) (int, bool) {
	minor, ok := strings.CutPrefix(v, "1.")
	if !ok || minor == "" || strings.TrimLeft(minor, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(minor)
	if err != nil {
		return 0, false
	}
	return n, true
}
