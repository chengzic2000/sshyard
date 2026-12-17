package remote

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"
)

func TestMarkerWriterMatchesOnlyThisRun(t *testing.T) {
	const banner = "\nSSHYARD_PID 789\nRUN SSHYARD_PID -5\nRUN SSHYARD_PID 1\nbanner"
	const token = "RUN SSHYARD_PGID 1234\r\n"
	const output = "RUN SSHYARD_PID 4321\ncommand output"
	for split := 0; split <= len(token); split++ {
		var out bytes.Buffer
		ids := make(chan mark, 2)
		w := &markerWriter{prefix: []byte("RUN "), rest: &out, id: ids}
		for _, part := range []string{banner + token[:split], token[split:] + output} {
			if n, err := w.Write([]byte(part)); err != nil || n != len(part) {
				t.Fatalf("split %d wrote %d/%d: %v", split, n, len(part), err)
			}
		}
		if err := w.finish(nil); err != nil || out.String() != banner+output {
			t.Fatalf("split %d output %q err %v", split, &out, err)
		}
		if len(ids) != 1 || <-ids != (mark{id: 1234, group: true}) {
			t.Fatalf("split %d: unexpected process marker", split)
		}
	}
}

func TestMarkerEarlyEOF(t *testing.T) {
	w := &markerWriter{prefix: []byte("RUN ")}
	err := w.finish(io.EOF)
	if !errors.Is(err, ErrStartUnconfirmed) || !errors.Is(err, io.EOF) {
		t.Fatalf("unconfirmed start with early stdin EOF: %v", err)
	}
}

func TestHaltKeepsAlreadyReceivedExit(t *testing.T) {
	errC := make(chan error, 1)
	errC <- nil
	if code, err := (&Runner{}).halt(context.Canceled, nil, mark{}, nil, errC, nil); code != 0 || err != nil {
		t.Fatalf("received success discarded: %d %v", code, err)
	}
}

func TestCommandTimeoutClamp(t *testing.T) {
	tests := []struct {
		name string
		in   time.Duration
		want time.Duration
	}{
		{name: "default", want: DefaultCommandTimeout},
		{name: "below min", in: time.Millisecond, want: MinCommandTimeout},
		{name: "min", in: MinCommandTimeout, want: MinCommandTimeout},
		{name: "inside", in: time.Minute, want: time.Minute},
		{name: "above max", in: 31 * time.Minute, want: MaxCommandTimeout},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := commandTimeout(tc.in); got != tc.want {
				t.Fatalf("%s -> %s, want %s", tc.in, got, tc.want)
			}
		})
	}
}

func TestRunNilClient(t *testing.T) {
	_, err := New(nil, Options{}).Run(context.Background(), "echo", "", nil, nil)
	if err == nil {
		t.Fatal("nil client")
	}
}

func TestPerCommandTimeoutPreservesTurnDeadline(t *testing.T) {
	r := New(nil, Options{TurnTimeout: 20 * time.Millisecond})
	r.BeginTurn()
	r.mu.Lock()
	end := r.turnEnd
	r.mu.Unlock()
	if got := r.deadline(t.Context(), MaxCommandTimeout); !got.Equal(end) {
		t.Fatalf("deadline %v want %v", got, end)
	}
	// Changing a call's timeout must not start a fresh turn.
	if got := r.deadline(t.Context(), MinCommandTimeout); !got.Equal(end) {
		t.Fatalf("deadline reset %v", got)
	}
}
