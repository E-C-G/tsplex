//go:build !windows

package secretfile

// Encrypts reports whether files are encrypted on this platform.
const Encrypts = false

var platformCodec *codec
