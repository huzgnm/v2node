// Package instance tells apart several v2node installations on one machine.
// The installer puts each in its own directory, /usr/local/v2node,
// /usr/local/v2node1 or /usr/local/v2node-hido, and names the service and /etc
// directory alike.
package instance

import (
	"os"
	"path/filepath"
	"regexp"
)

const Default = "v2node"

var (
	numbered = regexp.MustCompile(`^v2node[0-9]*$`)
	named    = regexp.MustCompile(`^v2node(-[a-z0-9]+)+$`)
)

// Name is the service name of this process.
var Name = fromExecutable(os.Executable())

func fromExecutable(path string, err error) string {
	if err != nil {
		return Default
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	dir := filepath.Dir(path)
	name := filepath.Base(dir)
	// A clone or a hand-made directory such as /opt/v2node-test says nothing
	// about the service, only the installer's place does.
	if numbered.MatchString(name) || named.MatchString(name) && filepath.Dir(dir) == "/usr/local" {
		return name
	}
	return Default
}

// ConfigDir holds the config file and the certificates.
func ConfigDir() string {
	return "/etc/" + Name
}
