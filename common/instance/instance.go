// Package instance tells apart several v2node installations on one machine.
// The installer puts each in its own directory, /usr/local/v2node,
// /usr/local/v2node1 and so on, and names the service and /etc directory alike.
package instance

import (
	"os"
	"path/filepath"
	"regexp"
)

const Default = "v2node"

var pattern = regexp.MustCompile(`^v2node[0-9]*$`)

// Name is the service name of this process.
var Name = fromExecutable(os.Executable())

func fromExecutable(path string, err error) string {
	if err != nil {
		return Default
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	if name := filepath.Base(filepath.Dir(path)); pattern.MatchString(name) {
		return name
	}
	return Default
}

// ConfigDir holds the config file and the certificates.
func ConfigDir() string {
	return "/etc/" + Name
}
