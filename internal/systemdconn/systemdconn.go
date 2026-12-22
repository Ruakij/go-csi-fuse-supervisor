// Package systemdconn holds how the module connects to host systemd.
package systemdconn

import systemd "github.com/coreos/go-systemd/v22/dbus"

// Connect connects to host systemd. The connection closes with the context. A
// variable, so that tests can point it at a fake systemd.
var Connect = systemd.NewSystemdConnectionContext
