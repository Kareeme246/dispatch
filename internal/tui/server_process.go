package tui

import (
	"bytes"
	"io"
	"math"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	serverStopGrace    = 2 * time.Minute
	serverStepInterval = 100 * time.Millisecond
)

type serverEvent struct {
	step   string
	done   bool
	stdout []byte
	stderr []byte
	err    error
	killed bool
}

type serverJob interface {
	Next() serverEvent
	Interrupt()
}

type serverLauncher interface {
	Launch(args []string) (serverJob, error)
}

type execLauncher struct {
	executable func() (string, error)
	grace      time.Duration
}

type serverExit struct {
	err    error
	killed bool
}

type execJob struct {
	cmd    *exec.Cmd
	stdout *os.File
	stderr *os.File
	read   int64
	grace  time.Duration
	exited chan serverExit

	mu     sync.Mutex
	done   bool
	killed bool
	timer  *time.Timer
}

func (l execLauncher) Launch(args []string) (serverJob, error) {
	exe, err := l.executable()
	if err != nil {
		return nil, err
	}
	stdout, err := unlinkedFile()
	if err != nil {
		return nil, err
	}
	stderr, err := unlinkedFile()
	if err != nil {
		_ = stdout.Close()
		return nil, err
	}
	cmd := exec.Command(exe, args...)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, err
	}
	job := &execJob{cmd: cmd, stdout: stdout, stderr: stderr, grace: l.grace, exited: make(chan serverExit, 1)}
	go func() {
		err := cmd.Wait()
		job.mu.Lock()
		job.done = true
		killed := job.killed
		if job.timer != nil {
			job.timer.Stop()
			job.timer = nil
		}
		job.mu.Unlock()
		job.exited <- serverExit{err: err, killed: killed}
	}()
	return job, nil
}

func unlinkedFile() (*os.File, error) {
	f, err := os.CreateTemp("", "dispatch-server-action-*")
	if err != nil {
		return nil, err
	}
	if err := os.Remove(f.Name()); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func (j *execJob) Next() serverEvent {
	ticker := time.NewTicker(serverStepInterval)
	defer ticker.Stop()
	for {
		if step := j.newStep(); step != "" {
			return serverEvent{step: step}
		}
		select {
		case exit := <-j.exited:
			event := serverEvent{done: true, stdout: readFrom(j.stdout, 0), stderr: readFrom(j.stderr, 0), err: exit.err, killed: exit.killed}
			_ = j.stdout.Close()
			_ = j.stderr.Close()
			return event
		case <-ticker.C:
		}
	}
}

func readFrom(f *os.File, offset int64) []byte {
	data, _ := io.ReadAll(io.NewSectionReader(f, offset, math.MaxInt64-offset))
	return data
}

func (j *execJob) newStep() string {
	data := readFrom(j.stderr, j.read)
	end := bytes.LastIndexByte(data, '\n')
	if end < 0 {
		return ""
	}
	j.read += int64(end + 1)
	return lastLine(data[:end])
}

func lastLine(data []byte) string {
	text := strings.TrimSpace(string(data))
	return strings.TrimSpace(text[strings.LastIndexByte(text, '\n')+1:])
}

func (j *execJob) Interrupt() {
	j.mu.Lock()
	if j.done || j.timer != nil {
		j.mu.Unlock()
		return
	}
	if err := j.cmd.Process.Signal(os.Interrupt); err != nil {
		j.mu.Unlock()
		return
	}
	j.timer = time.AfterFunc(j.grace, j.kill)
	j.mu.Unlock()
}

func (j *execJob) kill() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.done {
		return
	}
	if j.cmd.Process.Kill() == nil {
		j.killed = true
	}
}
