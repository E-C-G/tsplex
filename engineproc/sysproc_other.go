//go:build !windows

package engineproc

import "syscall"

func sysProcAttr() *syscall.SysProcAttr { return nil }
