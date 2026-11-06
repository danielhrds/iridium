package ffmpeg

import (
	"fmt"
	"sync"
	"syscall"
	"unsafe"
)

const (
	jobObjectExtendedLimitInformation = 9
	jobObjectLimitKillOnJobClose      = 0x2000
)

type jobBasicLimits struct {
	perProcessUserTimeLimit int64
	perJobUserTimeLimit     int64
	limitFlags              uint32
	minimumWorkingSetSize   uintptr
	maximumWorkingSetSize   uintptr
	activeProcessLimit      uint32
	affinity                uintptr
	priorityClass           uint32
	schedulingClass         uint32
}

type jobExtendedLimits struct {
	basic jobBasicLimits
	// Win32 aligns the I/O counters to eight bytes on both architectures.
	_                  [8 - unsafe.Sizeof(uintptr(0))]byte
	ioCounters         [6]uint64
	processMemoryLimit uintptr
	jobMemoryLimit     uintptr
	peakProcessMemory  uintptr
	peakJobMemory      uintptr
}

var (
	jobKernel          = syscall.NewLazyDLL("kernel32.dll")
	createJobObject    = jobKernel.NewProc("CreateJobObjectW")
	setJobInformation  = jobKernel.NewProc("SetInformationJobObject")
	assignProcessToJob = jobKernel.NewProc("AssignProcessToJobObject")
	exportJob          struct {
		sync.Mutex
		handle syscall.Handle
	}
)

func ensureExportJob() error {
	exportJob.Lock()
	defer exportJob.Unlock()
	if exportJob.handle != 0 {
		return nil
	}
	raw, _, err := createJobObject.Call(0, 0)
	if raw == 0 {
		return fmt.Errorf("create Windows export job: %w", err)
	}
	handle := syscall.Handle(raw)
	defer func() {
		if exportJob.handle == 0 {
			_ = syscall.CloseHandle(handle)
		}
	}()

	limits := jobExtendedLimits{basic: jobBasicLimits{limitFlags: jobObjectLimitKillOnJobClose}}
	if ok, _, err := setJobInformation.Call(raw, jobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits)); ok == 0 {
		return fmt.Errorf("configure Windows export job lifetime: %w", err)
	}
	process, err := syscall.GetCurrentProcess()
	if err != nil {
		return err
	}
	// Children inherit the job at creation. The non-inheritable handle belongs to
	// the editor until exit, when Windows closes it and ends any remaining work.
	if ok, _, err := assignProcessToJob.Call(raw, uintptr(process)); ok == 0 {
		return fmt.Errorf("join Windows export job: %w", err)
	}
	exportJob.handle = handle
	return nil
}
