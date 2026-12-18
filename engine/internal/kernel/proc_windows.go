//go:build windows

package kernel

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows API 常量（x/sys v0.36 未完全定义）
// PROC_THREAD_ATTRIBUTE_JOB_LIST: ProcThreadAttributeValue(13, FALSE, TRUE, FALSE) = 0x0002000D
// PROC_THREAD_ATTRIBUTE_HANDLE_LIST: ProcThreadAttributeValue(2, FALSE, TRUE, FALSE) = 0x00020002
// 参考 Microsoft SDK WinBase.h: https://github.com/microsoft/win32metadata/blob/main/generation/WinSDK/RecompiledIdlHeaders/um/WinBase.h
const (
	PROC_THREAD_ATTRIBUTE_JOB_LIST    = procThreadAttributeJobList
	PROC_THREAD_ATTRIBUTE_HANDLE_LIST = 0x00020002
)

type platformJobOperations struct{}

func (platformJobOperations) GroupAlive(handle uintptr) (bool, error) {
	return groupAlive(handle)
}

func (platformJobOperations) KillGroup(handle uintptr, process childProcess) error {
	return killGroup(handle, process)
}

func (platformJobOperations) WaitExit(handle uintptr, timeout time.Duration) error {
	return waitJobExit(handle, timeout)
}

func (platformJobOperations) Close(handle uintptr) error {
	return cleanupJobHandle(handle)
}

// Kernel32 动态链接
var (
	kernel32                              = windows.NewLazyDLL("kernel32.dll")
	procInitializeProcThreadAttributeList = kernel32.NewProc("InitializeProcThreadAttributeList")
	procUpdateProcThreadAttribute         = kernel32.NewProc("UpdateProcThreadAttribute")
	procDeleteProcThreadAttributeList     = kernel32.NewProc("DeleteProcThreadAttributeList")
)

// JOBOBJECT_BASIC_ACCOUNTING_INFORMATION 包含 Job Object 的统计信息。
// 对应 Windows API 中的 JOBOBJECT_BASIC_ACCOUNTING_INFORMATION 结构。
type JOBOBJECT_BASIC_ACCOUNTING_INFORMATION struct {
	TotalUserTime             int64
	TotalKernelTime           int64
	ThisPeriodTotalUserTime   int64
	ThisPeriodTotalKernelTime int64
	TotalPageFaultCount       uint32
	TotalProcesses            uint32
	ActiveProcesses           uint32
	TotalTerminatedProcesses  uint32
}

// sysProcAttr 配置进程创建参数。
//
// Windows 实现返回 nil，因为原子 Job 分配通过自定义 createProcessInJob 实现，
// 而非标准 os/exec 路径。
func sysProcAttr() *syscall.SysProcAttr {
	return nil
}

// createProcessInJob 使用 STARTUPINFOEX + PROC_THREAD_ATTRIBUTE_JOB_LIST 原子创建进程并分配到 Job。
//
// 【原子性保证】进程从创建第一刻就在 Job 中，不存在竞态窗口。
// 【实现路径】直接调用 CreateProcessW + STARTUPINFOEX，完全控制进程创建流程。
// 【句柄生命周期】保留 CreateProcessW 返回的稳定 PROCESS_INFORMATION.Process 句柄，
// 通过 handleProcess 直接对该句柄执行 Wait/Kill/Close，不按 PID 重开。
//
// 返回值：
//   - process: 由 handleProcess 拥有的创建时进程句柄
//   - jobHandle: Job Object 句柄
//   - err: 错误（任何步骤失败都会清理已分配资源）
func createProcessInJob(
	executable string,
	args []string,
	env []string,
	dir string,
	stdout, stderr *os.File,
) (child childProcess, ownedJob uintptr, retErr error) {
	// 1. 创建 Job Object
	jobHandle, err := createJobObjectForProcess()
	if err != nil {
		return nil, 0, err
	}

	// 失败路径：确保清理所有资源
	var processInfo windows.ProcessInformation
	closeExtraHandles := func() error { return nil }
	cleanupFailedStartup := func() error {
		var cleanupErr error
		if closeErr := closeExtraHandles(); closeErr != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("close duplicated standard handles: %w", closeErr))
		}

			rootExited := processInfo.Process == 0
			if processInfo.Process != 0 {
				if jobHandle != 0 {
					terminateJob := InjectTerminateJob(func(h windows.Handle, code uint32) error {
						return windows.TerminateJobObject(h, code)
					})
					if terminateErr := terminateJob(jobHandle, 1); terminateErr != nil {
						cleanupErr = errors.Join(cleanupErr, fmt.Errorf("TerminateJobObject after startup failure: %w", terminateErr))
					}
				} else if terminateErr := windows.TerminateProcess(processInfo.Process, 1); terminateErr != nil {
					cleanupErr = errors.Join(cleanupErr, fmt.Errorf("TerminateProcess after Job close: %w", terminateErr))
				}
				waitResult, waitErr := windows.WaitForSingleObject(processInfo.Process, 2000)
				if waitErr != nil {
					cleanupErr = errors.Join(cleanupErr, fmt.Errorf("WaitForSingleObject after startup failure: %w", waitErr))
				} else if waitResult != windows.WAIT_OBJECT_0 {
					cleanupErr = errors.Join(cleanupErr, fmt.Errorf("root process remained active after startup failure (wait result %d)", waitResult))
				} else {
					rootExited = true
				}
			}

			// If job exists, wait for ALL processes in job to exit (not just root)
			// This ensures no orphaned descendants before closing job handle
			jobEmpty := false
			if jobHandle != 0 {
				waitJob := InjectWaitJobExit(func(h windows.Handle, timeout time.Duration) error {
					return waitJobExit(uintptr(h), timeout)
				})
				if waitErr := waitJob(jobHandle, 5*time.Second); waitErr != nil {
					cleanupErr = errors.Join(cleanupErr, fmt.Errorf("wait for Job empty after startup failure: %w", waitErr))
				} else {
					jobEmpty = true
				}
			} else {
				jobEmpty = true // No job, consider it empty
			}

			if processInfo.Thread != 0 {
				closeThread := InjectCloseThreadHandle(func(h windows.Handle) error {
					return windows.CloseHandle(h)
				})
				if closeErr := closeThread(processInfo.Thread); closeErr != nil {
					cleanupErr = errors.Join(cleanupErr, fmt.Errorf("CloseHandle(thread) after startup failure: %w", closeErr))
				} else {
					processInfo.Thread = 0
				}
			}
			// Only close Job handle if root exited AND job is empty (all processes exited)
			// This prevents closing KILL_ON_JOB_CLOSE handle while descendants may still run
			if rootExited && jobEmpty && jobHandle != 0 {
				closeJob := InjectCloseJobHandle(func(h windows.Handle) error {
					return windows.CloseHandle(h)
				})
				if closeErr := closeJob(jobHandle); closeErr != nil {
					cleanupErr = errors.Join(cleanupErr, fmt.Errorf("CloseHandle(job) after startup failure: %w", closeErr))
				} else {
					jobHandle = 0
				}
			}
			if processInfo.Process != 0 && rootExited && jobHandle == 0 {
				closeProcess := InjectCloseProcessHandle(func(h windows.Handle) error {
					return windows.CloseHandle(h)
				})
				if closeErr := closeProcess(processInfo.Process); closeErr != nil {
					cleanupErr = errors.Join(cleanupErr, fmt.Errorf("CloseHandle(process) after startup failure: %w", closeErr))
				} else {
					processInfo.Process = 0
				}
			}
			return cleanupErr

	}
	defer func() {
		if retErr != nil {
			// Attempt cleanup synchronously (single attempt)
			cleanupErr := cleanupFailedStartup()
			
			if cleanupErr != nil {
				// Cleanup failed - create CleanupHandle for ongoing ownership
				// Resources (handles) will be retried indefinitely in background
				handle := newCleanupHandle(int(processInfo.ProcessId), cleanupFailedStartup)
				retErr = &StartError{
					Cause:   retErr,
					Cleanup: handle,
				}
				return
			}
			
			// Cleanup succeeded immediately
			retErr = errors.Join(retErr, cleanupErr)
		}
	}()

	// 2. 准备 STARTUPINFOEX
	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))

	stdHandles, closeStdHandles, err := duplicateChildStdHandles(stdout, stderr)
	closeExtraHandles = func() error {
		return closeStdHandles()
	}
	if err != nil {
		return nil, 0, err
	}

	// 配置标准输入/输出/错误重定向，只写入显式复制的句柄。
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdInput = stdHandles[0]
	si.StdOutput = stdHandles[1]
	si.StdErr = stdHandles[2]

	// 3. 初始化 PROC_THREAD_ATTRIBUTE_LIST（需要 2 个属性：JOB_LIST + HANDLE_LIST）
	//
	// 【生命周期要求】以下变量必须在 CreateProcess 调用期间保持存活：
	//   - attrListBuf: attribute list 内存缓冲区
	//   - jobHandleList: Job Object 句柄数组
	//   - inheritHandles: 可继承句柄数组
	// defer DeleteProcThreadAttributeList 确保函数返回前清理 attribute list。
	var (
		attrListBuf         []byte
		jobHandleList       []windows.Handle
		inheritHandles      []windows.Handle
		envBlock            []uint16
		attrListPtr         unsafe.Pointer
		attrListInitialized bool
		attrListDeleted     bool
	)
	var attrListSize uintptr
	// 第一次调用获取所需大小
	r1, _, _ := procInitializeProcThreadAttributeList.Call(
		0,                                      // lpAttributeList (NULL)
		2,                                      // dwAttributeCount (JOB_LIST + HANDLE_LIST)
		0,                                      // dwFlags (reserved)
		uintptr(unsafe.Pointer(&attrListSize)), // lpSize
	)
	if r1 == 0 && attrListSize == 0 {
		err = fmt.Errorf("InitializeProcThreadAttributeList 获取大小失败")
		return nil, 0, err
	}

	// 分配 attribute list 内存（必须在 CreateProcess 调用期间保持存活）
	attrListBuf = make([]byte, attrListSize)
	attrListPtr = unsafe.Pointer(&attrListBuf[0])

	// 第二次调用实际初始化
	r1, _, err = procInitializeProcThreadAttributeList.Call(
		uintptr(attrListPtr),
		2, // dwAttributeCount (JOB_LIST + HANDLE_LIST)
		0,
		uintptr(unsafe.Pointer(&attrListSize)),
	)
	if r1 == 0 {
		err = fmt.Errorf("InitializeProcThreadAttributeList 初始化失败: %w", err)
		return nil, 0, err
	}
	attrListInitialized = true
	defer func() {
		if attrListInitialized && !attrListDeleted {
			procDeleteProcThreadAttributeList.Call(uintptr(attrListPtr))
		}
		runtime.KeepAlive(attrListBuf)
		runtime.KeepAlive(jobHandleList)
		runtime.KeepAlive(inheritHandles)
		runtime.KeepAlive(envBlock)
	}()
	// 设置 si.ProcThreadAttributeList（必须保持 attrListBuf 存活）
	// ProcThreadAttributeList 是不透明类型，使用 unsafe.Pointer
	si.ProcThreadAttributeList = (*windows.ProcThreadAttributeList)(attrListPtr)

	// 4. 设置 PROC_THREAD_ATTRIBUTE_JOB_LIST
	// jobHandleList 必须在 CreateProcess 调用期间保持存活
	jobHandleList = []windows.Handle{jobHandle}
	r1, _, err = procUpdateProcThreadAttribute.Call(
		uintptr(attrListPtr),
		0, // dwFlags
		uintptr(PROC_THREAD_ATTRIBUTE_JOB_LIST),
		uintptr(unsafe.Pointer(&jobHandleList[0])),
		unsafe.Sizeof(jobHandleList[0]),
		0, // lpPreviousValue
		0, // lpReturnSize
	)
	if r1 == 0 {
		err = fmt.Errorf("UpdateProcThreadAttribute 设置 JOB_LIST 失败: %w", err)
		return nil, 0, err
	}

	// 5. 设置 PROC_THREAD_ATTRIBUTE_HANDLE_LIST（标准句柄 allowlist）
	// 只继承显式列出的句柄（stdin/stdout/stderr），不继承调用进程的其他句柄
	inheritHandles = stdHandles[:]

	r1, _, err = procUpdateProcThreadAttribute.Call(
		uintptr(attrListPtr),
		0, // dwFlags
		PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
		uintptr(unsafe.Pointer(&inheritHandles[0])),
		uintptr(len(inheritHandles))*unsafe.Sizeof(inheritHandles[0]),
		0, // lpPreviousValue
		0, // lpReturnSize
	)
	if r1 == 0 {
		err = fmt.Errorf("UpdateProcThreadAttribute 设置 HANDLE_LIST 失败: %w", err)
		return nil, 0, err
	}

	// 5. 准备命令行（Windows 要求单个字符串，完整 CommandLineToArgvW 兼容转义）
	cmdLine := makeCmdLine(executable, args)
	cmdLinePtr, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		err = fmt.Errorf("命令行编码失败: %w", err)
		return nil, 0, err
	}

	// 6. 准备工作目录
	var dirPtr *uint16
	if dir != "" {
		dirPtr, err = windows.UTF16PtrFromString(dir)
		if err != nil {
			err = fmt.Errorf("工作目录编码失败: %w", err)
			return nil, 0, err
		}
	}

	// 7. 准备环境变量块
	var envPtr *uint16
	if len(env) > 0 {
		// Match the Unix start path: inherit the parent environment and let
		// the caller's entries override it, including case-insensitive keys.
		for _, entry := range env {
			if strings.ContainsRune(entry, '\x00') {
				return nil, 0, errors.New("环境变量包含 NUL 字符")
			}
		}
		cmd := exec.Command(executable)
		cmd.Env = append(os.Environ(), env...)
		envBlock, err = makeEnvBlock(cmd.Environ())
		if err != nil {
			return nil, 0, fmt.Errorf("环境变量编码失败: %w", err)
		}
		envPtr = &envBlock[0]
	}

	// 8. 调用 CreateProcessW（使用 EXTENDED_STARTUPINFO_PRESENT 标志）
	err = windows.CreateProcess(
		nil,        // lpApplicationName (embedded in cmdLine)
		cmdLinePtr, // lpCommandLine
		nil,        // lpProcessAttributes
		nil,        // lpThreadAttributes
		true,       // bInheritHandles
		windows.CREATE_UNICODE_ENVIRONMENT|windows.EXTENDED_STARTUPINFO_PRESENT,
		envPtr, // lpEnvironment
		dirPtr, // lpCurrentDirectory
		&si.StartupInfo,
		&processInfo,
	)
	runtime.KeepAlive(cmdLinePtr)
	runtime.KeepAlive(attrListBuf)
	runtime.KeepAlive(jobHandleList)
	runtime.KeepAlive(inheritHandles)
	runtime.KeepAlive(envBlock)
	procDeleteProcThreadAttributeList.Call(uintptr(attrListPtr))
	attrListDeleted = true
	runtime.KeepAlive(attrListBuf)
	if err != nil {
		err = fmt.Errorf("CreateProcess 失败: %w", err)
		return nil, 0, err
	}
	if closeErr := closeExtraHandles(); closeErr != nil {
		return nil, 0, fmt.Errorf("close duplicated standard handles after CreateProcess: %w", closeErr)
	}

	// 9. 关闭线程句柄（不需要）
	closeThread := InjectCloseThreadHandle(func(h windows.Handle) error {
		return windows.CloseHandle(h)
	})
	if err := closeThread(processInfo.Thread); err != nil {
		err = fmt.Errorf("CloseHandle(thread): %w", err)
		return nil, 0, err
	}
	processInfo.Thread = 0

	// 10. Keep the exact creation-time process handle. This wrapper never reopens by PID.
	process, wrapErr := newHandleProcess(int(processInfo.ProcessId), uintptr(processInfo.Process), windowsProcessHandleOps{})
	if wrapErr != nil {
		err = wrapErr
		return nil, 0, err
	}
	return process, uintptr(jobHandle), nil
}

// makeCmdLine 将可执行文件和参数组合成 Windows 命令行字符串。
// 实现完整 CommandLineToArgvW 兼容转义规则：
// - 空格/制表符/引号触发引号包裹
// - 引号前的反斜杠按 2n+1 规则转义（\" 表示字面引号）
// - 参数末尾的反斜杠按 2n 规则转义（避免转义结束引号）
func makeCmdLine(executable string, args []string) string {
	var cmdLine string

	// 引用可执行文件路径（如果包含空格/引号）
	cmdLine = quoteArg(executable)

	// 添加参数
	for _, arg := range args {
		cmdLine += " " + quoteArg(arg)
	}

	return cmdLine
}

// quoteArg 对单个参数应用 CommandLineToArgvW 兼容转义。
func quoteArg(s string) string {
	if !needsQuote(s) {
		return s
	}

	var result strings.Builder
	result.WriteByte('"')

	slashes := 0
	for _, c := range s {
		switch c {
		case '\\':
			slashes++
			result.WriteByte('\\')
		case '"':
			// 引号前的反斜杠需要加倍（2n+1 规则）
			for i := 0; i < slashes; i++ {
				result.WriteByte('\\')
			}
			// 转义引号本身
			result.WriteByte('\\')
			result.WriteByte('"')
			slashes = 0
		default:
			slashes = 0
			result.WriteRune(c)
		}
	}

	// 参数末尾的反斜杠需要加倍（避免转义结束引号，2n 规则）
	for i := 0; i < slashes; i++ {
		result.WriteByte('\\')
	}

	result.WriteByte('"')
	return result.String()
}

func duplicateChildStdHandles(stdout, stderr *os.File) ([3]windows.Handle, func() error, error) {
	var duplicated [3]windows.Handle
	var ownedFiles []*os.File
	closeAll := func() error {
		var closeErr error
		for i, handle := range duplicated {
			if handle != 0 && handle != windows.InvalidHandle {
				if err := windows.CloseHandle(handle); err != nil {
					closeErr = errors.Join(closeErr, fmt.Errorf("CloseHandle(stdio duplicate %d): %w", i, err))
				} else {
					duplicated[i] = 0
				}
			}
		}
		for i, file := range ownedFiles {
			if file != nil {
				if err := file.Close(); err != nil {
					if errors.Is(err, os.ErrClosed) {
						ownedFiles[i] = nil
					} else {
						closeErr = errors.Join(closeErr, fmt.Errorf("close owned stdio source %d: %w", i, err))
					}
				} else {
					ownedFiles[i] = nil
				}
			}
		}
		return closeErr
	}
	fail := func(err error) ([3]windows.Handle, func() error, error) {
		retry, cleanupErr := closeOwnedResourcesAfterSetupFailure(err, closeAll)
		return [3]windows.Handle{}, retry, cleanupErr
	}

	stdin, err := windows.GetStdHandle(windows.STD_INPUT_HANDLE)
	if err != nil || stdin == 0 || stdin == windows.InvalidHandle {
		file, openErr := os.Open("NUL")
		if openErr != nil {
			return fail(errors.Join(fmt.Errorf("GetStdHandle(stdin): %w", err), openErr))
		}
		ownedFiles = append(ownedFiles, file)
		stdin = windows.Handle(file.Fd())
	}

	stdoutSource := windows.Handle(0)
	if stdout != nil {
		stdoutSource = windows.Handle(stdout.Fd())
	} else {
		file, openErr := os.OpenFile("NUL", os.O_WRONLY, 0)
		if openErr != nil {
			return fail(fmt.Errorf("open NUL stdout: %w", openErr))
		}
		ownedFiles = append(ownedFiles, file)
		stdoutSource = windows.Handle(file.Fd())
	}

	stderrSource := windows.Handle(0)
	if stderr != nil {
		stderrSource = windows.Handle(stderr.Fd())
	} else {
		file, openErr := os.OpenFile("NUL", os.O_WRONLY, 0)
		if openErr != nil {
			return fail(fmt.Errorf("open NUL stderr: %w", openErr))
		}
		ownedFiles = append(ownedFiles, file)
		stderrSource = windows.Handle(file.Fd())
	}

	sources := [3]windows.Handle{stdin, stdoutSource, stderrSource}
	current, err := windows.GetCurrentProcess()
	if err != nil {
		return fail(fmt.Errorf("GetCurrentProcess: %w", err))
	}
	for i, source := range sources {
		if source == 0 || source == windows.InvalidHandle {
			return fail(fmt.Errorf("stdio handle %d is invalid", i))
		}
		if err := windows.DuplicateHandle(current, source, current, &duplicated[i], 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return fail(fmt.Errorf("DuplicateHandle(stdio %d): %w", i, err))
		}
	}
	return duplicated, closeAll, nil
}

func needsQuote(s string) bool {
	if s == "" {
		return true
	}
	for _, c := range s {
		if c == ' ' || c == '\t' || c == '"' {
			return true
		}
	}
	return false
}

// makeEnvBlock 将环境变量切片转换为 Windows 环境块（UTF-16 编码，null 分隔）。
func makeEnvBlock(env []string) ([]uint16, error) {
	if len(env) == 0 {
		return []uint16{0, 0}, nil
	}

	// 计算总长度
	var totalLen int
	for _, e := range env {
		totalLen += len(e) + 1 // +1 for null terminator
	}
	totalLen++ // Final null terminator

	// 编码环境块
	block := make([]uint16, 0, totalLen*2) // UTF-16 可能需要更多空间
	for _, e := range env {
		utf16, err := windows.UTF16FromString(e)
		if err != nil {
			return nil, err
		}
		block = append(block, utf16...)
	}
	block = append(block, 0) // Final null terminator

	return block, nil
}

// createJobObjectForProcess 为单个内核进程创建独立的 Job Object。
// 配置 KILL_ON_JOB_CLOSE：关闭句柄时自动终止 Job 中的所有进程（含子进程树）。
func createJobObjectForProcess() (windows.Handle, error) {
	handle, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("创建 Job Object 失败: %w", err)
	}

	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}

	_, err = windows.SetInformationJobObject(
		handle,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		setupErr := fmt.Errorf("配置 Job Object 失败: %w", err)
		return 0, joinCleanupCloseError(
			setupErr,
			"CloseHandle(job) after configuration failure",
			windows.CloseHandle(handle),
		)
	}

	return handle, nil
}

// postSpawnSetup 在 Windows 上不再需要（原子 Job 分配已在 createProcessInJob 中完成）。
// 保留此函数以保持跨平台接口一致，直接返回传入的 jobHandle。
func postSpawnSetup(process *os.Process, jobHandle uintptr) (uintptr, error) {
	// createProcessInJob 已完成所有设置，直接返回 jobHandle
	return jobHandle, nil
}

type windowsProcessHandleOps struct{}

func (windowsProcessHandleOps) Wait(handle uintptr) error {
	result, err := windows.WaitForSingleObject(windows.Handle(handle), windows.INFINITE)
	if err != nil {
		return fmt.Errorf("WaitForSingleObject(process): %w", err)
	}
	if result != windows.WAIT_OBJECT_0 {
		return fmt.Errorf("WaitForSingleObject(process) returned %d", result)
	}
	return nil
}

func (windowsProcessHandleOps) Terminate(handle uintptr) error {
	processHandle := windows.Handle(handle)
	result, err := windows.WaitForSingleObject(processHandle, 0)
	if err != nil {
		return fmt.Errorf("WaitForSingleObject(process): %w", err)
	}
	if result == windows.WAIT_OBJECT_0 {
		return nil
	}
	if result != 0x00000102 {
		return fmt.Errorf("WaitForSingleObject(process) returned %d", result)
	}
	if err := windows.TerminateProcess(processHandle, 1); err != nil {
		return fmt.Errorf("TerminateProcess: %w", err)
	}
	return nil
}

func (windowsProcessHandleOps) Close(handle uintptr) error {
	if err := windows.CloseHandle(windows.Handle(handle)); err != nil {
		return fmt.Errorf("CloseHandle(process): %w", err)
	}
	return nil
}

// signalGroup 在 Windows 上不支持；使用 Job Object 机制。
func signalGroup(_ int, _ syscall.Signal) error { return nil }

// groupAlive 检查该进程的 Job Object 中是否还有活动进程。
// 返回 (alive, error)：查询失败返回错误，不应假定进程已清理。
func groupAlive(jobHandle uintptr) (bool, error) {
	if jobHandle == 0 {
		return false, nil
	}

	var info JOBOBJECT_BASIC_ACCOUNTING_INFORMATION
	err := windows.QueryInformationJobObject(
		windows.Handle(jobHandle),
		windows.JobObjectBasicAccountingInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
		nil,
	)
	if err != nil {
		// 句柄无效：不能假定 Job 已清空，返回错误让调用方决策
		return false, fmt.Errorf("查询 Job 状态失败: %w", err)
	}

	return info.ActiveProcesses > 0, nil
}

// terminate 优雅终止（Windows 上直接 Kill，没有 SIGTERM 语义）。
func terminate(process childProcess) error {
	if process == nil {
		return errors.New("kernel: nil process")
	}
	return process.Kill()
}

// killGroup 强制终止 Job Object 中的所有进程。
// process 参数在 Windows 上未使用（保持跨平台签名一致）。
func killGroup(jobHandle uintptr, process childProcess) error {
	if jobHandle == 0 {
		return nil
	}
	// TerminateJobObject 参数：exitCode 设为 1（非正常退出）
	terminateJob := InjectTerminateJob(func(h windows.Handle, code uint32) error {
		return windows.TerminateJobObject(h, code)
	})
	err := terminateJob(windows.Handle(jobHandle), 1)
	if err != nil {
		// 终止失败：不能假定进程已清理，返回错误让调用方决策
		return fmt.Errorf("终止 Job Object 失败: %w", err)
	}
	return nil
}

// waitJobExit 轮询等待 Job Object 中所有进程退出。
// WaitForSingleObject 不可用（Job 未配置 end-of-job notification），改为轮询 ActiveProcesses。
func waitJobExit(jobHandle uintptr, timeout time.Duration) error {
	if jobHandle == 0 {
		return nil
	}

	deadline := time.Now().Add(timeout)
	for {
		alive, err := groupAlive(jobHandle)
		if err != nil {
			return fmt.Errorf("轮询 Job 状态失败: %w", err)
		}
		if !alive {
			return nil
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("Job Object 在 %v 内未完成清理", timeout)
		}

		time.Sleep(20 * time.Millisecond)
	}
}

// cleanupJobHandle 关闭 Job Object 句柄（触发 KILL_ON_JOB_CLOSE，自动终止剩余进程）。
func cleanupJobHandle(jobHandle uintptr) error {
	if jobHandle != 0 {
		closeJob := InjectCloseJobHandle(func(h windows.Handle) error {
			return windows.CloseHandle(h)
		})
		if err := closeJob(windows.Handle(jobHandle)); err != nil {
			return fmt.Errorf("CloseHandle(job): %w", err)
		}
	}
	return nil
}

func retryStartupCleanup(cleanup func() error) {
	failures := 0
	retainCleanupOwner(cleanup, func(attempt int, err error) {
		failures++
		if failures == 1 || failures%10 == 0 {
			_, _ = fmt.Fprintf(os.Stderr, "kernel: startup cleanup retry %d failed: %v\n", attempt, err)
		}
	})
}
