// Package fakesystemd is a stand-in for host systemd in tests. It speaks as much
// D-Bus as the connection of go-systemd needs: it accepts every call, queues
// jobs, and leaves it to the test what becomes of them.
package fakesystemd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	systemd "github.com/coreos/go-systemd/v22/dbus"
	"github.com/godbus/dbus/v5"

	"github.com/Ruakij/go-csi-fuse-supervisor/internal/systemdconn"
)

const job = dbus.ObjectPath("/org/freedesktop/systemd1/job/1")

// Fake is a running fake systemd.
type Fake struct {
	mu    sync.Mutex
	conns map[net.Conn]bool
}

// Start serves a fake systemd until the test ends and connects the module to it.
// onJob runs on a goroutine of its own after a job was queued. Tests that use it
// must not run in parallel.
func Start(t *testing.T, onJob func(*Fake)) *Fake {
	t.Helper()
	l := listen(t)
	f := &Fake{conns: map[net.Conn]bool{}}
	t.Cleanup(f.Drop)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.conns[c] = true
			f.mu.Unlock()
			go f.serve(c, onJob)
		}
	}()
	return f
}

// Mute is a systemd that takes connections and never answers on them.
func Mute(t *testing.T) {
	t.Helper()
	listen(t)
}

// listen points the module at a socket of its own until the test ends.
func listen(t *testing.T) net.Listener {
	t.Helper()
	// Not t.TempDir, whose path can exceed what a unix socket allows.
	dir, err := os.MkdirTemp("", "sd")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "private")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	connect := systemdconn.Connect
	systemdconn.Connect = func(ctx context.Context) (*systemd.Conn, error) { return dial(ctx, path) }
	t.Cleanup(func() {
		systemdconn.Connect = connect
		_ = l.Close()
		_ = os.RemoveAll(dir)
	})
	return l
}

// dial is systemd.NewSystemdConnectionContext with the path of the socket.
func dial(ctx context.Context, path string) (*systemd.Conn, error) {
	return systemd.NewConnection(func() (*dbus.Conn, error) {
		conn, err := dbus.Dial("unix:path="+path, dbus.WithContext(ctx))
		if err != nil {
			return nil, err
		}
		if err := conn.Auth([]dbus.Auth{dbus.AuthExternal(strconv.Itoa(os.Getuid()))}); err != nil {
			_ = conn.Close()
			return nil, err
		}
		return conn, nil
	})
}

// Drop closes every connection, as systemd does on daemon-reexec.
func (f *Fake) Drop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for c := range f.conns {
		_ = c.Close()
	}
}

// Finish reports the queued job as done.
func (f *Fake) Finish() {
	f.mu.Lock()
	defer f.mu.Unlock()
	body := []any{uint32(1), job, "x.scope", "done"}
	for c := range f.conns {
		send(c, &dbus.Message{Type: dbus.TypeSignal, Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldPath:      dbus.MakeVariant(dbus.ObjectPath("/org/freedesktop/systemd1")),
			dbus.FieldInterface: dbus.MakeVariant("org.freedesktop.systemd1.Manager"),
			dbus.FieldMember:    dbus.MakeVariant("JobRemoved"),
			dbus.FieldSignature: dbus.MakeVariant(dbus.SignatureOf(body...)),
		}, Body: body})
	}
}

func send(c net.Conn, m *dbus.Message) {
	var b bytes.Buffer
	if err := m.EncodeTo(&b, binary.LittleEndian); err != nil {
		panic(err)
	}
	p := b.Bytes()
	binary.LittleEndian.PutUint32(p[8:], 1) // the serial, which EncodeTo leaves at zero
	_, _ = c.Write(p)
}

func (f *Fake) serve(c net.Conn, onJob func(*Fake)) {
	defer func() {
		f.mu.Lock()
		delete(f.conns, c)
		f.mu.Unlock()
		_ = c.Close()
	}()
	r := bufio.NewReader(c)
	if !authenticate(c, r) {
		return
	}
	for {
		m, err := dbus.DecodeMessage(r)
		if err != nil {
			return
		}
		member, _ := m.Headers[dbus.FieldMember].Value().(string)
		headers := map[dbus.HeaderField]dbus.Variant{dbus.FieldReplySerial: dbus.MakeVariant(m.Serial())}
		reply := &dbus.Message{Type: dbus.TypeMethodReply, Headers: headers}
		isJob := member == "StartTransientUnit" || member == "StopUnit"
		if isJob {
			reply.Body = []any{job}
			headers[dbus.FieldSignature] = dbus.MakeVariant(dbus.SignatureOf(reply.Body...))
		}
		send(c, reply)
		if isJob {
			go onJob(f)
		}
	}
}

// authenticate plays the server side of the SASL exchange.
func authenticate(c net.Conn, r *bufio.Reader) bool {
	if _, err := r.ReadByte(); err != nil {
		return false
	}
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return false
		}
		answer := "ERROR"
		switch line = strings.TrimSpace(line); {
		case line == "BEGIN":
			return true
		case line == "AUTH":
			answer = "REJECTED EXTERNAL"
		case strings.HasPrefix(line, "AUTH EXTERNAL"):
			answer = "OK 0123456789abcdef0123456789abcdef"
		}
		if _, err := c.Write([]byte(answer + "\r\n")); err != nil {
			return false
		}
	}
}
