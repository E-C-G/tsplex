package secretfile

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Encrypts reports whether files are encrypted on this platform.
const Encrypts = true

var platformCodec = &codec{seal: dpapiSeal, unseal: dpapiUnseal}

// dpapiSeal encrypts data for the calling account when that is LocalSystem,
// which runs the service. Anyone else, such as an administrator running
// tsplexd from a terminal, encrypts for the whole computer: the service could
// not read the file otherwise. The state directory's permissions still keep
// ordinary users away from it.
func dpapiSeal(data []byte) ([]byte, error) {
	flags := uint32(windows.CRYPTPROTECT_UI_FORBIDDEN)
	if !runningAsLocalSystem() {
		flags |= windows.CRYPTPROTECT_LOCAL_MACHINE
	}
	return dpapi(data, func(in, out *windows.DataBlob) error {
		return windows.CryptProtectData(in, nil, nil, 0, nil, flags, out)
	})
}

func dpapiUnseal(data []byte) ([]byte, error) {
	return dpapi(data, func(in, out *windows.DataBlob) error {
		return windows.CryptUnprotectData(in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, out)
	})
}

func dpapi(data []byte, call func(in, out *windows.DataBlob) error) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("no data")
	}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	if err := call(&in, &out); err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	buf := unsafe.Slice(out.Data, out.Size)
	result := append([]byte(nil), buf...)
	clear(buf)
	return result, nil
}

func runningAsLocalSystem() bool {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	return err == nil && user.User.Sid.IsWellKnown(windows.WinLocalSystemSid)
}
