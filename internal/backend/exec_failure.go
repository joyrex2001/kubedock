package backend

import (
	"io"
	"strings"
)

// execStartFailure tells whether the given exec error is the container
// runtime failing to start the command, for example because it does not
// exist in the container. It returns the exit code docker reports for it,
// 127 when the command or a directory was not found and 126 otherwise, and
// the message of the runtime, which docker shows the client.
func execStartFailure(err error) (int, string, bool) {
	if err == nil {
		return 0, "", false
	}
	msg := err.Error()
	const failed = "error executing command in container: "
	i := strings.Index(msg, failed)
	if i < 0 {
		return 0, "", false
	}
	msg = msg[i+len(failed):]
	if j := strings.Index(msg, "OCI runtime exec failed"); j >= 0 {
		msg = msg[j:]
	}
	if strings.Contains(msg, "executable file not found") || strings.Contains(msg, "no such file or directory") {
		return 127, msg, true
	}
	return 126, msg, true
}

// execResult returns the exit code of an exec from the error RemoteCmd
// returned. When the command could not start, the message of the runtime
// is written to the client, as docker does, on stderr, or on the terminal
// when the exec has a tty; w is nil when the client did not attach it.
func (in *instance) execResult(err error, w io.Writer, tty bool) (int, error) {
	code, msg, ok := execStartFailure(err)
	if !ok {
		return in.parseExecResponse(err)
	}
	if w != nil {
		nl := "\n"
		if tty {
			nl = "\r\n"
		}
		_, _ = io.WriteString(w, msg+nl)
	}
	return code, nil
}
