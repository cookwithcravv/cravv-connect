package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/cookwithcravv/cravv-connect/internal/detach"
	"golang.org/x/sys/windows"
)

const (
	envProcRole = "CRAVV_TEST_PROC_ROLE" // parent or child
	envProcDir  = "CRAVV_TEST_PROC_DIR"
)

// TestProcHelper is not a test: it is the parent and child process of the
// tests below. The parent waits for the file "go", starts the child detached
// and exits. The child writes its pid and runs until the file "stop" exists.
func TestProcHelper(t *testing.T) {
	dir := os.Getenv(envProcDir)
	switch os.Getenv(envProcRole) {
	case "parent":
		waitForFile(t, filepath.Join(dir, "go"))
		cmd := helperCmd(dir, "child")
		if _, err := detach.Start(cmd); err != nil {
			t.Fatal(err)
		}
		waitForFile(t, filepath.Join(dir, "pid"))
	case "child":
		tmp := filepath.Join(dir, "pid.tmp")
		if err := os.WriteFile(tmp, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, filepath.Join(dir, "pid")); err != nil {
			t.Fatal(err)
		}
		waitForFile(t, filepath.Join(dir, "stop"))
	}
}

func helperCmd(dir, role string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestProcHelper$")
	cmd.Env = append(os.Environ(), envProcRole+"="+role, envProcDir+"="+dir)
	return cmd
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %s", path)
		}
	}
}

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func waitProcessGone(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !processGone(pid); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d still runs", pid)
		}
	}
}

// newJob makes a job that ends its processes when it is closed, as an agent
// may use for a command. limits are added to that.
func newJob(t *testing.T, limits uint32) windows.Handle {
	t.Helper()
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | limits
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		t.Fatal(err)
	}
	return job
}

func TestDetachedProcessOutlivesParent(t *testing.T) {
	for _, c := range []struct {
		name     string
		job      bool
		limits   uint32
		survives bool
	}{
		{"no job", false, 0, true},
		{"job that lets processes leave", true, windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK, true},
		// The start must still work; the job then takes the process with it.
		{"job that keeps processes", true, 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			parent := helperCmd(dir, "parent")
			var out strings.Builder
			parent.Stdout, parent.Stderr = &out, &out
			// The parent ends on its own after 30 seconds at most. This bounds
			// the wait for its output after that.
			parent.WaitDelay = 5 * time.Second
			if err := parent.Start(); err != nil {
				t.Fatal(err)
			}
			var job windows.Handle
			if c.job {
				job = newJob(t, c.limits)
				h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(parent.Process.Pid))
				if err != nil {
					t.Fatal(err)
				}
				err = windows.AssignProcessToJobObject(job, h)
				windows.CloseHandle(h)
				if err != nil {
					t.Fatal(err)
				}
			}
			touch(t, filepath.Join(dir, "go"))
			err := parent.Wait()
			if errors.Is(err, exec.ErrWaitDelay) {
				t.Fatal("the detached process holds the parent's output open: it inherited a pipe")
			}
			if err != nil {
				t.Fatalf("parent: %v\n%s", err, out.String())
			}
			// The other cases may run in a job of the test runner's.
			if !c.survives && !strings.Contains(out.String(), detach.JobNotice) {
				t.Errorf("no notice that the job may end the process: %q", out.String())
			}
			b, err := os.ReadFile(filepath.Join(dir, "pid"))
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(string(b))
			if err != nil {
				t.Fatal(err)
			}
			if c.job {
				windows.CloseHandle(job)
			}
			if c.survives {
				time.Sleep(500 * time.Millisecond)
				if processGone(pid) {
					t.Fatal("the detached process ended with its parent")
				}
				touch(t, filepath.Join(dir, "stop"))
			}
			waitProcessGone(t, pid)
		})
	}
}

func TestProcessGone(t *testing.T) {
	if processGone(os.Getpid()) {
		t.Fatal("this process counts as gone")
	}
	dir := t.TempDir()
	cmd := helperCmd(dir, "child")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	waitForFile(t, filepath.Join(dir, "pid"))
	if processGone(pid) {
		t.Fatal("a running process counts as gone")
	}
	touch(t, filepath.Join(dir, "stop"))
	// cmd still holds a handle, so Windows still knows the process.
	waitProcessGone(t, pid)
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if !processGone(pid) {
		t.Fatal("a finished process counts as running")
	}
}

// A recorded pid may belong to any program by now, so it is never ended.
func TestTerminatePIDNeverKills(t *testing.T) {
	dir := t.TempDir()
	cmd := helperCmd(dir, "child")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitForFile(t, filepath.Join(dir, "pid"))
	if err := terminatePID(cmd.Process.Pid); err == nil || !strings.Contains(err.Error(), "Task Manager") {
		t.Fatalf("terminatePID = %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	if processGone(cmd.Process.Pid) {
		t.Fatal("the process was ended")
	}
	touch(t, filepath.Join(dir, "stop"))
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}
