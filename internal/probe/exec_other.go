//go:build !unix

package probe

import "os/exec"

func prepare(*exec.Cmd) {}

func lowerPriority(int) {}
