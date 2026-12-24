//go:build !windows

package profilesocket

const defaultDir = "/var/run/tsplex"

func socketDir(dir string) string { return dir }
