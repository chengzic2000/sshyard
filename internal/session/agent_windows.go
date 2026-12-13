//go:build windows

package session

import (
	"errors"
	"io"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// AgentPipe is the named pipe of Windows' OpenSSH Authentication Agent
// service. Pageant is not supported.
const AgentPipe = `\\.\pipe\openssh-ssh-agent`

// dialAgent opens the agent's pipe for overlapped I/O, so the runtime
// poller owns it: its reads and writes take deadlines and Close stops
// them, where a pipe opened for blocking I/O could hang the login for
// good. While every instance of the pipe is busy it tries again, for up
// to agentTimeout.
func dialAgent() (io.ReadWriteCloser, error) {
	give := time.Now().Add(agentTimeout)
	for {
		f, err := os.OpenFile(AgentPipe, os.O_RDWR|syscall.FILE_FLAG_OVERLAPPED, 0)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) || time.Now().After(give) {
			return nil, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}
