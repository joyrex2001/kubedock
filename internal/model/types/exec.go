package types

import (
	"time"
)

// Exec describes the details of an execute command.
type Exec struct {
	ID          string
	ContainerID string
	Cmd         []string
	Env         []string
	TTY         bool
	Stdin       bool
	Stdout      bool
	Stderr      bool
	ExitCode    int
	Created     time.Time

	// WorkingDir is the directory Cmd runs in; empty is the working
	// directory of the container
	WorkingDir string
	// User is the user the exec was asked to run as; kubernetes runs an exec
	// as the user of the container, so it is only accepted as that user
	User string
}
