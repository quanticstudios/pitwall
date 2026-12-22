package childproc

import (
	"errors"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// shortcut: Bound alone stops only cmd itself, through its handle, and a
// descendant outlives it: taskkill /T by pid could reach another process
// once Windows reuses that pid. Start puts cmd in a job object instead;
// callers of Bound that need their descendants stopped use it.
func ownGroup(*exec.Cmd) {}

var ntResumeProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

const processSuspendResume = 0x0800 // PROCESS_SUSPEND_RESUME

func start(cmd *exec.Cmd) (func(), error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	if err := setKillOnClose(job, true); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	cmd.Cancel = func() error {
		// why: a cancel can come before the child joined the job.
		err := windows.TerminateJobObject(job, 1)
		return errors.Join(err, cmd.Process.Kill())
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	if err := cmd.Start(); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	// why: by pid, which stays the child's while it is suspended: it cannot exit.
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|processSuspendResume, false, uint32(cmd.Process.Pid))
	if err == nil {
		err = windows.AssignProcessToJobObject(job, h)
		if err == nil {
			if r, _, _ := ntResumeProcess.Call(uintptr(h)); r != 0 {
				err = windows.NTStatus(r)
			}
		}
		windows.CloseHandle(h)
	}
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		windows.CloseHandle(job)
		return nil, err
	}
	return func() {
		// why: a finished command's descendants keep running, as on Unix;
		// only a cancel, or the daemon dying first, stops them.
		setKillOnClose(job, false)
		windows.CloseHandle(job)
	}, nil
}

// stopRest terminates the job, which is what Start's Cancel does.
func stopRest(cmd *exec.Cmd) { _ = cmd.Cancel() }

func setKillOnClose(job windows.Handle, on bool) error {
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if on {
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	}
	_, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	return err
}
