package terminal

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
)

const outputChunkBytes = 4096

type session struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	inMu   sync.Mutex
	outMu  sync.Mutex
	closed bool
}

func (s *session) terminate() {
	s.inMu.Lock()
	s.closed = true
	if s.stdin != nil {
		_ = s.stdin.Close()
	}
	s.inMu.Unlock()
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
}

type Manager struct {
	factory     func() (*exec.Cmd, error)
	onOutput    func(id, data string)
	onExit      func(id string, exitCode int, err string)
	maxSessions int
	mu          sync.Mutex
	sessions    map[string]*session
}

func NewManager(factory func() (*exec.Cmd, error), onOutput func(id, data string), onExit func(id string, exitCode int, err string), maxSessions int) *Manager {
	return &Manager{
		factory:     factory,
		onOutput:    onOutput,
		onExit:      onExit,
		maxSessions: maxSessions,
		sessions:    make(map[string]*session),
	}
}

func (m *Manager) Open(id string) error {
	return m.OpenWith(id, m.factory)
}

// OpenWith starts a session using a caller-supplied command factory so one
// manager can enforce maxSessions across multiple shell types.
func (m *Manager) OpenWith(id string, factory func() (*exec.Cmd, error)) error {
	if id == "" {
		return errors.New("session id is required")
	}
	if factory == nil {
		return errors.New("command factory is nil")
	}

	m.mu.Lock()
	if _, exists := m.sessions[id]; exists {
		m.mu.Unlock()
		return fmt.Errorf("session %q already exists", id)
	}
	if m.maxSessions > 0 && len(m.sessions) >= m.maxSessions {
		m.mu.Unlock()
		return fmt.Errorf("session limit (%d) reached", m.maxSessions)
	}
	cmd, err := factory()
	if err != nil {
		m.mu.Unlock()
		return err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		m.mu.Unlock()
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		m.mu.Unlock()
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		m.mu.Unlock()
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderr.Close()
		m.mu.Unlock()
		return err
	}
	s := &session{cmd: cmd, stdin: stdin}
	m.sessions[id] = s
	m.mu.Unlock()

	go m.watch(id, s, stdout, stderr)
	return nil
}

func (m *Manager) watch(id string, s *session, stdout, stderr io.ReadCloser) {
	var wg sync.WaitGroup
	readPipe := func(r io.Reader) {
		defer wg.Done()
		buf := make([]byte, outputChunkBytes)
		for {
			n, err := r.Read(buf)
			if n > 0 && m.onOutput != nil {
				chunk := string(buf[:n])
				s.outMu.Lock()
				m.onOutput(id, chunk)
				s.outMu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}
	wg.Add(2)
	go readPipe(stdout)
	go readPipe(stderr)
	wg.Wait()

	waitErr := s.cmd.Wait()

	s.inMu.Lock()
	s.closed = true
	_ = s.stdin.Close()
	s.inMu.Unlock()

	m.mu.Lock()
	if m.sessions[id] == s {
		delete(m.sessions, id)
	}
	m.mu.Unlock()

	exitCode := 0
	errMsg := ""
	if waitErr != nil {
		var ee *exec.ExitError
		if errors.As(waitErr, &ee) {
			exitCode = ee.ExitCode()
			if exitCode < 0 {
				errMsg = waitErr.Error()
			}
		} else {
			exitCode = -1
			errMsg = waitErr.Error()
		}
	}
	if m.onExit != nil {
		m.onExit(id, exitCode, errMsg)
	}
}

func (m *Manager) Input(id string, data []byte) error {
	m.mu.Lock()
	s := m.sessions[id]
	m.mu.Unlock()
	if s == nil {
		return fmt.Errorf("unknown session %q", id)
	}
	s.inMu.Lock()
	defer s.inMu.Unlock()
	if s.closed {
		return fmt.Errorf("session %q is closed", id)
	}
	_, err := s.stdin.Write(data)
	return err
}

func (m *Manager) Close(id string) {
	m.mu.Lock()
	s := m.sessions[id]
	delete(m.sessions, id)
	m.mu.Unlock()
	if s != nil {
		s.terminate()
	}
}

func (m *Manager) CloseAll() {
	m.mu.Lock()
	list := make([]*session, 0, len(m.sessions))
	for id, s := range m.sessions {
		list = append(list, s)
		delete(m.sessions, id)
	}
	m.mu.Unlock()
	for _, s := range list {
		s.terminate()
	}
}
