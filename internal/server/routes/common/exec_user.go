package common

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/joyrex2001/kubedock/internal/backend"
)

// checkExecUser returns an error when an exec cannot run as the given user.
// Kubernetes runs an exec as the user of the container and cannot switch to
// another one, so an exec is only accepted as that user. The user is given
// as user[:group], where only root and numeric ids can be compared. The
// user the container runs as is the one the kubelet reports (running), or
// else the uid kubedock set for the pod (configured, the runas-user label).
func checkExecUser(user string, running *backend.ContainerUser, configured string) error {
	if user == "" {
		return nil
	}
	uname, gname, hasGroup := strings.Cut(user, ":")
	uid, ok := parseExecID(uname)
	if !ok {
		return fmt.Errorf("exec as user %q is not supported: kubernetes runs an exec as the user of the container, and only a numeric uid or root can be compared with it", user)
	}
	var gid int64
	if hasGroup {
		if gid, ok = parseExecID(gname); !ok {
			return fmt.Errorf("exec as user %q is not supported: kubernetes runs an exec as the user of the container, and only a numeric gid or root can be compared with it", user)
		}
	}

	if running == nil {
		cuid, ok := parseExecID(strings.Split(configured, ":")[0])
		if !ok {
			return fmt.Errorf("exec as user %q is not supported: kubernetes runs an exec as the user of the container, and the cluster does not report which user that is", user)
		}
		if hasGroup {
			return fmt.Errorf("exec as user %q is not supported: kubernetes runs an exec as the user of the container, and the cluster does not report its group", user)
		}
		if uid != cuid {
			return fmt.Errorf("exec as user %q is not supported: kubernetes runs an exec as the user of the container (uid %d)", user, cuid)
		}
		return nil
	}

	if uid != running.UID || (hasGroup && gid != running.GID) {
		return fmt.Errorf("exec as user %q is not supported: kubernetes runs an exec as the user of the container (uid %d, gid %d)", user, running.UID, running.GID)
	}
	return nil
}

// parseExecID parses a uid or gid: root or a number.
func parseExecID(s string) (int64, bool) {
	if s == "root" {
		return 0, true
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id < 0 {
		return 0, false
	}
	return id, true
}
