package reverseproxy

import (
	"bytes"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"testing"
	"unsafe"
)

const spliceStage = "KUBEDOCK_TEST_SPLICE_STAGE"

// failSplice installs a seccomp filter which makes splice(2) return EIO. The
// filter is per thread, so it re-executes the test to cover all threads.
func failSplice(t *testing.T) {
	filter := []syscall.SockFilter{
		{Code: syscall.BPF_LD | syscall.BPF_W | syscall.BPF_ABS}, // syscall number
		{Code: syscall.BPF_JMP | syscall.BPF_JEQ | syscall.BPF_K, Jf: 1, K: syscall.SYS_SPLICE},
		{Code: syscall.BPF_RET | syscall.BPF_K, K: 0x00050000 | uint32(syscall.EIO)}, // errno
		{Code: syscall.BPF_RET | syscall.BPF_K, K: 0x7fff0000},                       // allow
	}
	prog := syscall.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}

	runtime.LockOSThread()
	// PR_SET_NO_NEW_PRIVS, needed to filter without privileges
	if _, _, errno := syscall.Syscall(syscall.SYS_PRCTL, 38, 1, 0); errno != 0 {
		t.Skipf("cannot set no_new_privs: %s", errno)
	}
	// PR_SET_SECCOMP, SECCOMP_MODE_FILTER
	if _, _, errno := syscall.Syscall(syscall.SYS_PRCTL, 22, 2, uintptr(unsafe.Pointer(&prog))); errno != 0 {
		t.Skipf("cannot install a seccomp filter: %s", errno)
	}
	os.Setenv(spliceStage, "filtered")
	t.Fatalf("exec: %s", syscall.Exec(os.Args[0], os.Args, os.Environ()))
}

// TestProxyWhenSpliceFails checks that a reply gets through on a kernel where
// splice(2) fails.
func TestProxyWhenSpliceFails(t *testing.T) {
	switch os.Getenv(spliceStage) {
	case "":
		cmd := exec.Command(os.Args[0], "-test.run=^TestProxyWhenSpliceFails$", "-test.v")
		cmd.Env = append(os.Environ(), spliceStage+"=install")
		out, err := cmd.CombinedOutput()
		t.Logf("%s", out)
		if err != nil {
			t.Fatalf("proxying failed with splice returning EIO: %s", err)
		}
		if bytes.Contains(out, []byte("--- SKIP")) {
			t.Skip("cannot make splice fail here")
		}
		return
	case "install":
		failSplice(t)
	}
	if _, err := syscall.Splice(-1, nil, -1, nil, 1, 0); err != syscall.EIO {
		t.Fatalf("expected splice to fail with EIO, got %v", err)
	}

	stopS := make(chan struct{}, 1)
	defer func() { stopS <- struct{}{} }()
	go func() {
		if err := helloServer("127.0.0.1", 30991, stopS); err != nil {
			t.Errorf("unexpected error running helloServer: %s", err)
		}
	}()

	stopP := make(chan struct{}, 1)
	defer func() { stopP <- struct{}{} }()
	if err := Proxy(Request{LocalPort: 30990, RemoteIP: "127.0.0.1", RemotePort: 30991, StopCh: stopP, MaxRetry: 2}); err != nil {
		t.Fatalf("unexpected error starting proxy: %s", err)
	}

	if res, err := callServer("127.0.0.1", 30990); err != nil || res != "Hello!\n" {
		t.Errorf("expected the reply through the proxy, got %q, %v", res, err)
	}
}
