package remote

import (
	"bytes"
	"errors"
	"io"
	"strconv"
	"strings"
)

// markerWriter removes only the first valid process marker for this run.
// Login banners may precede it, even without a newline. After the marker,
// all bytes belong to the command and cannot change the target of a stop.
type markerWriter struct {
	prefix []byte
	rest   io.Writer
	id     chan<- mark
	buf    []byte
	done   bool
}

func (m *markerWriter) Write(p []byte) (int, error) {
	if m.done {
		return m.writeRest(p)
	}
	m.buf = append(m.buf, p...)
	for {
		start := bytes.Index(m.buf, m.prefix)
		if start < 0 {
			// A prefix may span two SSH packets.
			return len(p), m.flush(max(0, len(m.buf)-len(m.prefix)+1))
		}
		if err := m.flush(start); err != nil {
			return len(p), err
		}
		tail := m.buf[len(m.prefix):]
		end := bytes.IndexByte(tail, '\n')
		if end < 0 && len(tail) < 128 {
			return len(p), nil
		}
		if end >= 0 {
			if id, ok := parseMarker(string(tail[:end])); ok {
				m.done = true
				m.id <- id
				m.buf = tail[end+1:]
				return len(p), m.flush(len(m.buf))
			}
		}
		// Malformed marker. Preserve it and keep looking for the real one.
		if err := m.flush(len(m.prefix)); err != nil {
			return len(p), err
		}
	}
}

func (m *markerWriter) finish(err error) error {
	if !m.done {
		switch err {
		case nil:
			err = ErrStartUnconfirmed
		case io.EOF:
			// A server exiting 0 without reading stdin can close the
			// channel while SSH is still copying the script.
			err = errors.Join(ErrStartUnconfirmed, err)
		}
	}
	if flushErr := m.flush(len(m.buf)); flushErr != nil {
		return errors.Join(err, flushErr)
	}
	return err
}

func (m *markerWriter) flush(n int) error {
	if n == 0 {
		return nil
	}
	b := m.buf[:n]
	m.buf = m.buf[n:]
	written, err := m.writeRest(b)
	if err == nil && written != n {
		return io.ErrShortWrite
	}
	return err
}

func (m *markerWriter) writeRest(p []byte) (int, error) {
	if m.rest == nil {
		return len(p), nil
	}
	return m.rest.Write(p)
}

func parseMarker(line string) (mark, bool) {
	kind, value, ok := strings.Cut(strings.TrimSuffix(line, "\r"), " ")
	if !ok || kind != "SSHYARD_PGID" && kind != "SSHYARD_PID" {
		return mark{}, false
	}
	id, err := strconv.ParseUint(value, 10, 31)
	if err != nil || id <= 1 {
		return mark{}, false
	}
	return mark{id: int(id), group: kind == "SSHYARD_PGID"}, true
}
