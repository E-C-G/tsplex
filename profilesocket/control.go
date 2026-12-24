package profilesocket

import "path/filepath"

const ControlSocketName = "tsplexd.sock"

func ControlPath(dir string) string {
	return filepath.Join(socketDir(dir), ControlSocketName)
}
