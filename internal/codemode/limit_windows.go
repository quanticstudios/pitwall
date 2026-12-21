package codemode

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var getProcessMemoryInfo = windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")

// limitMemory puts the process in a job that refuses to commit more than
// maxMapped bytes beyond what it holds now, so one large native allocation
// fails instead of reaching for the machine's memory.
func limitMemory() {
	var counters struct {
		cb, pageFaultCount uint32
		peakWorkingSet, workingSet,
		peakPagedPool, pagedPool,
		peakNonPagedPool, nonPagedPool,
		pagefileUsage, peakPagefileUsage uintptr
	}
	counters.cb = uint32(unsafe.Sizeof(counters))
	if r, _, _ := getProcessMemoryInfo.Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&counters)), uintptr(counters.cb)); r == 0 {
		return
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_PROCESS_MEMORY
	info.ProcessMemoryLimit = counters.pagefileUsage + maxMapped
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err == nil {
		// The job nests inside the proxy's own; the handle stays open for the process's life.
		windows.AssignProcessToJobObject(job, windows.CurrentProcess())
	}
}
