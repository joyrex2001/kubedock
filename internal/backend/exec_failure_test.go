package backend

import (
	"bytes"
	"errors"
	"testing"
)

func TestExecResult(t *testing.T) {
	const notFound = `Internal error occurred: error executing command in container: failed to exec in container: failed to start exec "eee6646c": OCI runtime exec failed: exec failed: unable to start container process: exec: "/nonexistent": stat /nonexistent: no such file or directory`
	const noShell = `Internal error occurred: error executing command in container: failed to exec in container: failed to start exec "9c836267": OCI runtime exec failed: exec failed: unable to start container process: exec: "sh": executable file not found in $PATH`
	const isDir = `Internal error occurred: error executing command in container: failed to exec in container: failed to start exec "4f1d": OCI runtime exec failed: exec failed: unable to start container process: exec: "/etc": is a directory: permission denied`
	const other = `Internal error occurred: error executing command in container: container is not running`
	tests := []struct {
		err  error
		tty  bool
		code int
		out  string
		fail bool
	}{
		{err: nil, code: 0},
		{err: errors.New("command terminated with exit code 2"), code: 2},
		{err: errors.New("some generic error"), code: 0, fail: true},
		{err: errors.New(notFound), code: 127, out: `OCI runtime exec failed: exec failed: unable to start container process: exec: "/nonexistent": stat /nonexistent: no such file or directory` + "\n"},
		{err: errors.New(noShell), code: 127, out: `OCI runtime exec failed: exec failed: unable to start container process: exec: "sh": executable file not found in $PATH` + "\n"},
		{err: errors.New(isDir), tty: true, code: 126, out: `OCI runtime exec failed: exec failed: unable to start container process: exec: "/etc": is a directory: permission denied` + "\r\n"},
		{err: errors.New(other), code: 126, out: "container is not running\n"},
	}
	for i, tst := range tests {
		kub := &instance{}
		buf := &bytes.Buffer{}
		code, err := kub.execResult(tst.err, buf, tst.tty)
		if code != tst.code {
			t.Errorf("failed test %d - expected exit code %d, but got %d", i, tst.code, code)
		}
		if (err != nil) != tst.fail {
			t.Errorf("failed test %d - unexpected error result: %v", i, err)
		}
		if buf.String() != tst.out {
			t.Errorf("failed test %d - expected output %q, but got %q", i, tst.out, buf.String())
		}
	}

	// a client that did not attach the stream gets only the exit code
	kub := &instance{}
	if code, err := kub.execResult(errors.New(notFound), nil, false); code != 127 || err != nil {
		t.Errorf("expected 127 without an error, but got %d %v", code, err)
	}
}
