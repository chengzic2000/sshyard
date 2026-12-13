package adb

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// setupTimeout bounds connecting, asking the device and opening its
// shell.
const setupTimeout = 20 * time.Second

// The packets of the shell protocol (shell_v2): one byte naming the
// packet, its length as four bytes little-endian, then the data.
const (
	idStdin      = 0
	idStdout     = 1
	idStderr     = 2
	idExit       = 3
	idWindowSize = 5
)

// maxPacket bounds a packet read; maxStdin is the most typed sent in
// one, which a daemon's smallest buffer holds.
const (
	maxPacket = 1 << 20
	maxStdin  = 4096 - 5
)

// errLost is a shell whose connection ended before its exit.
var errLost = errors.New("adb: the shell's connection was lost")

// Shell is an interactive shell on a device, in a pseudo-terminal: what
// it prints is read, what is typed written. Reading reaches io.EOF once
// it exits.
type Shell struct {
	c  net.Conn
	r  *bufio.Reader
	v2 bool
	// wmu orders the packets written: typed input and sizes.
	wmu     sync.Mutex
	pending []byte
	exited  bool
}

// Open opens a shell on device (a serial number, or host:port over the
// network) through the server, with the terminal type term, sized cols
// by rows. A device without the shell protocol gets the plain shell,
// which keeps no size.
func Open(ctx context.Context, device, term string, cols, rows int) (*Shell, error) {
	ctx, cancel := context.WithTimeout(ctx, setupTimeout)
	defer cancel()
	serial, network := Target(device)
	if serial == "" {
		return nil, ErrNoDevice
	}
	if network {
		if err := connect(ctx, serial); err != nil {
			return nil, err
		}
	}
	feats, err := features(ctx, serial, network)
	if err != nil {
		return nil, err
	}
	v2 := slices.Contains(feats, "shell_v2")
	c, done, err := call(ctx)
	if err != nil {
		return nil, err
	}
	err = send(c, "host:transport:"+serial)
	if err == nil {
		err = readStatus(c)
	}
	if err == nil {
		err = send(c, shellService(v2, term))
	}
	if err == nil {
		err = readStatus(c)
	}
	if !done() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		c.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	s := &Shell{c: c, r: bufio.NewReader(c), v2: v2}
	if err := s.Resize(cols, rows); err != nil {
		c.Close()
		return nil, err
	}
	return s, nil
}

// shellService is the request opening an interactive shell: with the
// shell protocol, in a pseudo-terminal of type term.
func shellService(v2 bool, term string) string {
	if !v2 {
		return "shell:"
	}
	svc := "shell,v2,"
	if term != "" && !strings.ContainsAny(term, ",: \t") {
		svc += "TERM=" + term + ","
	}
	return svc + "pty:"
}

// Read reads what the shell prints, its output and errors alike.
func (s *Shell) Read(p []byte) (int, error) {
	if !s.v2 {
		return s.r.Read(p)
	}
	for len(s.pending) == 0 {
		if s.exited {
			return 0, io.EOF
		}
		var h [5]byte
		if _, err := io.ReadFull(s.r, h[:]); err != nil {
			return 0, lost(err)
		}
		n := binary.LittleEndian.Uint32(h[1:])
		if n > maxPacket {
			return 0, errors.New("adb: shell packet too large")
		}
		data := make([]byte, n)
		if _, err := io.ReadFull(s.r, data); err != nil {
			return 0, lost(err)
		}
		switch h[0] {
		case idStdout, idStderr:
			s.pending = data
		case idExit:
			s.exited = true
		}
	}
	n := copy(p, s.pending)
	s.pending = s.pending[n:]
	return n, nil
}

// lost is the error of a shell whose connection ended before its exit:
// the device went away.
func lost(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errLost
	}
	return err
}

// Write types p into the shell.
func (s *Shell) Write(p []byte) (int, error) {
	if !s.v2 {
		s.wmu.Lock()
		defer s.wmu.Unlock()
		return s.c.Write(p)
	}
	n := 0
	for len(p) > 0 {
		chunk := p[:min(len(p), maxStdin)]
		if err := s.packet(idStdin, chunk); err != nil {
			return n, err
		}
		n += len(chunk)
		p = p[len(chunk):]
	}
	return n, nil
}

// Resize tells the shell's pseudo-terminal its size, as rows by
// columns, where the shell protocol carries it.
func (s *Shell) Resize(cols, rows int) error {
	if !s.v2 || cols <= 0 || rows <= 0 {
		return nil
	}
	return s.packet(idWindowSize, []byte(strconv.Itoa(rows)+"x"+strconv.Itoa(cols)+",0x0\x00"))
}

// packet writes one packet of the shell protocol.
func (s *Shell) packet(id byte, data []byte) error {
	buf := make([]byte, 5+len(data))
	buf[0] = id
	binary.LittleEndian.PutUint32(buf[1:], uint32(len(data)))
	copy(buf[5:], data)
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.c.Write(buf)
	return err
}

// Close ends the shell.
func (s *Shell) Close() error { return s.c.Close() }
