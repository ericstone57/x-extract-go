//go:build !unix

package source

import "os/exec"

// killTree leaves the default: cancelling kills the tool itself.
func killTree(*exec.Cmd) {}
