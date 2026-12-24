package engineproc

import (
	"syscall"

	"golang.org/x/sys/windows"
)

// sysProcAttr keeps an engine process from opening a console window.
func sysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}
