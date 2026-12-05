package machines

import "regexp"

// DefaultID addresses the configured Agents upstream, including legacy chats.
const DefaultID = "default"

var workerID = regexp.MustCompile("^[0-9a-f]{32}$")

// ValidID reports whether an address names the configured upstream or a worker.
func ValidID(id string) bool {
	return id == DefaultID || workerID.MatchString(id)
}
