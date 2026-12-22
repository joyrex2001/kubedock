package backend

import "github.com/joyrex2001/kubedock/internal/model/types"

// execCommand returns the command to run for the given exec. Kubernetes
// runs an exec in the working directory of the container and has no way to
// set another one, so an exec with a WorkingDir runs its command through
// sh, which changes to that directory first. The command replaces the
// shell, so its exit code, signals and stdio are its own. When the
// directory does not exist, the exec exits with 127, as it does in docker.
func execCommand(ex *types.Exec) []string {
	if ex.WorkingDir == "" {
		return ex.Cmd
	}
	return append([]string{"sh", "-c", `cd "$1" || exit 127; shift; exec "$@"`, "sh", ex.WorkingDir}, ex.Cmd...)
}
