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
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	input     chan []byte
	done      chan struct{}
	closeOnce sync.Once
	outMu     sync.Mutex
}

func newSession(cmd *exec.Cmd, stdin io.WriteCloser) *session {
	s := &session{cmd: cmd, stdin: stdin, input: make(chan []byte, 64), done: make(chan struct{})}
	go s.writeInput()
	return s
}

func (s *session) closeInput() {
	s.closeOnce.Do(func() {
		close(s.done)
		if s.stdin != nil {
			_ = s.stdin.Close()
		}
	})
}

func (s *session) terminate() {
	s.closeInput()
	if s.cmd != nil && s.cmd.Process != nil {
		killProcess(s.cmd)
	}
}

// writeInput moves stdin writes off the WS read loop so a child that stops reading cannot stall it.
func (s *session) writeInput() {
	for {
		select {
		case <-s.done:
			return
		case data := <-s.input:
			if len(data) == 0 {
				continue
			}
			if _, err := s.stdin.Write(data); err != nil {
				return
			}
		}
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
	s := newSession(cmd, stdin)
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

	s.closeInput()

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
	select {
	case <-s.done:
		return fmt.Errorf("session %q is closed", id)
	default:
	}
	buf := append([]byte(nil), data...)
	select {
	case s.input <- buf:
		return nil
	default:
		return fmt.Errorf("session %q input buffer is full", id)
	}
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
