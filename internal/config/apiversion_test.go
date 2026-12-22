package config

import "testing"

func TestCheckDockerAPIVersion(t *testing.T) {
	tests := []struct {
		in string
		ok bool
	}{
		{in: DockerAPIVersion, ok: true},
		{in: DockerMinAPIVersion, ok: true},
		{in: "1.35", ok: true},
		{in: "1.41", ok: true},
		{in: "1.24", ok: false},
		{in: "1.45", ok: false},
		{in: "1.100", ok: false},
		{in: "2.0", ok: false},
		{in: "1.", ok: false},
		{in: "1.4x", ok: false},
		{in: "1.-1", ok: false},
		{in: "1.+40", ok: false},
		{in: " 1.40", ok: false},
		{in: "v1.40", ok: false},
		{in: "", ok: false},
	}
	for _, tst := range tests {
		err := CheckDockerAPIVersion(tst.in)
		if tst.ok && err != nil {
			t.Errorf("%q: unexpected error: %s", tst.in, err)
		}
		if !tst.ok && err == nil {
			t.Errorf("%q: expected an error, but it was accepted", tst.in)
		}
	}
}
